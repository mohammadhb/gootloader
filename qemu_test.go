package gootloader

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// qemuVM drives a headless virtual machine through its QMP socket. Commands
// are sent as JSON (one response per command, no readline echo), which makes
// screendump and mouse injection reliable. HMP commands such as screendump and
// mouse_move are run through the human-monitor-command QMP command.
type qemuVM struct {
	t        *testing.T
	cmd      *exec.Cmd
	mon      net.Conn
	dec      *json.Decoder
	dir      string
	debugLog string
}

// startQEMU boots a floppy image headlessly. Tests skip when QEMU is absent.
func startQEMU(t *testing.T, dir, imageName string) *qemuVM {
	t.Helper()
	qemu, err := exec.LookPath("qemu-system-i386")
	if err != nil {
		t.Skip("qemu-system-i386 not installed; skipping runtime test")
	}

	vm := &qemuVM{t: t, dir: dir, debugLog: filepath.Join(dir, "debug.log")}
	// macOS limits unix socket paths to 104 bytes; t.TempDir() embeds the
	// (long) test name, so the monitor socket lives in a short-named dir.
	sockDir, err := os.MkdirTemp("", "gq")
	if err != nil {
		t.Fatalf("creating socket dir: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(sockDir) })
	socket := filepath.Join(sockDir, "m.sock")
	vm.cmd = exec.Command(qemu,
		"-vga", "std",
		"-display", "none",
		"-snapshot",
		"-fda", filepath.Join(dir, imageName),
		"-debugcon", "file:"+vm.debugLog,
		"-global", "isa-debugcon.iobase=0xe9",
		"-qmp", "unix:"+socket+",server=on,wait=off",
	)
	if err := vm.cmd.Start(); err != nil {
		t.Fatalf("starting qemu: %v", err)
	}
	t.Cleanup(func() {
		if vm.mon != nil {
			vm.mon.Close()
		}
		vm.cmd.Process.Kill()
		vm.cmd.Wait()
	})

	// The monitor socket appears once QEMU finishes its early setup.
	deadline := time.Now().Add(10 * time.Second)
	for {
		vm.mon, err = net.DialTimeout("unix", socket, 200*time.Millisecond)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("connecting to the qemu monitor: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	vm.dec = json.NewDecoder(vm.mon)
	vm.qmpHandshake()
	return vm
}

// qmpHandshake consumes the QMP greeting and enables command mode.
func (vm *qemuVM) qmpHandshake() {
	vm.t.Helper()
	vm.mon.SetDeadline(time.Now().Add(15 * time.Second))
	var greeting map[string]any
	if err := vm.dec.Decode(&greeting); err != nil {
		vm.t.Fatalf("reading QMP greeting: %v", err)
	}
	vm.qmpCommand("qmp_capabilities", nil)
}

// qmpCommand sends one QMP command and returns its "return" value, skipping
// asynchronous events. Each command has exactly one response, so there is no
// prompt/echo ambiguity.
func (vm *qemuVM) qmpCommand(execute string, arguments map[string]any) any {
	vm.t.Helper()
	vm.mon.SetDeadline(time.Now().Add(15 * time.Second))
	request := map[string]any{"execute": execute}
	if arguments != nil {
		request["arguments"] = arguments
	}
	if err := json.NewEncoder(vm.mon).Encode(request); err != nil {
		vm.t.Fatalf("sending QMP command %q: %v", execute, err)
	}
	for {
		var response map[string]any
		if err := vm.dec.Decode(&response); err != nil {
			vm.t.Fatalf("QMP command %q failed: %v", execute, err)
		}
		if _, isEvent := response["event"]; isEvent {
			continue
		}
		if errValue, isError := response["error"]; isError {
			vm.t.Fatalf("QMP command %q returned error: %v", execute, errValue)
		}
		if ret, ok := response["return"]; ok {
			return ret
		}
	}
}

// monitor runs a human monitor command (screendump, mouse_move, ...) through
// QMP and returns its textual output.
func (vm *qemuVM) monitor(command string) string {
	vm.t.Helper()
	ret := vm.qmpCommand("human-monitor-command", map[string]any{"command-line": command})
	if text, ok := ret.(string); ok {
		return text
	}
	return fmt.Sprintf("%v", ret)
}

// waitMarkers waits until the debugcon log contains the expected byte
// sequence (progress markers emitted by the bootloader on port 0xE9).
func (vm *qemuVM) waitMarkers(markers string, timeout time.Duration) {
	vm.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		data, _ := os.ReadFile(vm.debugLog)
		if strings.Contains(string(data), markers) {
			return
		}
		if time.Now().After(deadline) {
			vm.t.Fatalf("markers %q not seen within %v; debug log: %q", markers, timeout, data)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (vm *qemuVM) markers() string {
	data, _ := os.ReadFile(vm.debugLog)
	return string(data)
}

// screenshot captures the current framebuffer.
func (vm *qemuVM) screenshot(width, height int) *image.RGBA {
	vm.t.Helper()
	path := filepath.Join(vm.dir, "screen.ppm")
	response := vm.monitor("screendump " + path)
	img, err := readPPM(path)
	if err != nil {
		vm.t.Fatalf("reading screendump: %v\nmonitor response: %q", err, response)
	}
	if img.Bounds().Dx() != width || img.Bounds().Dy() != height {
		// VGA mode 13h scans each logical pixel twice in both dimensions.
		if width == 320 && height == 200 && img.Bounds().Dx() == 640 && img.Bounds().Dy() == 400 {
			logical := image.NewRGBA(image.Rect(0, 0, width, height))
			for y := 0; y < height; y++ {
				for x := 0; x < width; x++ {
					logical.SetRGBA(x, y, img.RGBAAt(x*2, y*2))
				}
			}
			return logical
		}
		vm.t.Fatalf("screendump is %v, want %dx%d", img.Bounds(), width, height)
	}
	return img
}

// clickAt injects relative motion from the current tracked position followed
// by a left press/release. The returned position is the new tracked pointer.
func (vm *qemuVM) clickAt(fromX, fromY, toX, toY int) (int, int) {
	vm.t.Helper()
	vm.monitor(fmt.Sprintf("mouse_move %d %d", toX-fromX, toY-fromY))
	time.Sleep(150 * time.Millisecond)
	vm.monitor("mouse_button 1")
	time.Sleep(100 * time.Millisecond)
	vm.monitor("mouse_button 0")
	time.Sleep(100 * time.Millisecond)
	return toX, toY
}

// readPPM decodes the binary P6 screendumps QEMU produces.
func readPPM(path string) (*image.RGBA, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	pos := 0
	next := func() (string, error) {
		for pos < len(data) && (data[pos] == ' ' || data[pos] == '\n' || data[pos] == '\r' || data[pos] == '\t') {
			pos++
		}
		start := pos
		for pos < len(data) && data[pos] > ' ' {
			pos++
		}
		if start == pos {
			return "", fmt.Errorf("unexpected end of PPM header")
		}
		return string(data[start:pos]), nil
	}
	magic, err := next()
	if err != nil || magic != "P6" {
		return nil, fmt.Errorf("not a binary PPM (magic %q)", magic)
	}
	tokens := make([]int, 3)
	for i := range tokens {
		token, err := next()
		if err != nil {
			return nil, err
		}
		tokens[i], err = strconv.Atoi(token)
		if err != nil {
			return nil, fmt.Errorf("invalid PPM header: %w", err)
		}
	}
	width, height, maxval := tokens[0], tokens[1], tokens[2]
	if maxval != 255 {
		return nil, fmt.Errorf("unsupported PPM maxval %d", maxval)
	}
	pos++ // single whitespace byte separating header and pixels
	if len(data)-pos < width*height*3 {
		return nil, fmt.Errorf("truncated PPM pixel data")
	}
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for i := 0; i < width*height; i++ {
		img.Pix[i*4+0] = data[pos+i*3+0]
		img.Pix[i*4+1] = data[pos+i*3+1]
		img.Pix[i*4+2] = data[pos+i*3+2]
		img.Pix[i*4+3] = 255
	}
	return img, nil
}

func requirePixel(t *testing.T, img *image.RGBA, x, y int, c color.RGBA, context string) {
	t.Helper()
	got := img.RGBAAt(x, y)
	// VGA's DAC stores six bits per component; scanout expansion can differ
	// from the source RGB by up to three levels after dropping the low bits.
	closeComponent := func(a, b uint8) bool { return abs(int(a)-int(b)) <= 3 }
	if !closeComponent(got.R, c.R) || !closeComponent(got.G, c.G) || !closeComponent(got.B, c.B) || got.A != c.A {
		t.Errorf("%s: pixel (%d,%d) = %v, want %v", context, x, y, got, c)
	}
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// bootedMarkers waits for the standard entry-point progress sequence:
// B(oot) G(raphics) I(mages) M(ouse ready).
func (vm *qemuVM) bootedMarkers() {
	vm.t.Helper()
	vm.waitMarkers("BGIM", 20*time.Second)
}

func TestQEMUGUIClick(t *testing.T) {
	for _, mode := range []VideoMode{Mode320x200x256, Mode640x480x256} {
		t.Run(fmt.Sprintf("mode_%d", mode), func(t *testing.T) {
			width, height := mode.Dimensions()
			b := &Bootloader{Name: "gui"}
			b.Graphics(mode)
			b.Button(Button{Label: "Red", X: 20, Y: 30, W: 100, H: 30,
				OnClick: FillScreen(RGB(255, 0, 0))})
			b.Button(Button{Label: "Text", X: 140, Y: 30, W: 100, H: 30,
				OnClick: PrintAction("Clicked!")})
			dir := buildMultiStage(t, b)
			vm := startQEMU(t, dir, "gui.img")
			vm.bootedMarkers()

			screen := vm.screenshot(width, height)
			fr, fg, fb := paletteEntry(RGB(200, 200, 200))
			face := color.RGBA{fr, fg, fb, 255}
			requirePixel(t, screen, 50, 40, face, "unpressed button face")

			// The cursor starts at the screen center. Click "Red".
			vm.clickAt(width/2, height/2, 70, 45)
			vm.waitMarkers("C", 5*time.Second)
			screen = vm.screenshot(width, height)
			red := color.RGBA{255, 0, 0, 255}
			requirePixel(t, screen, 5, 5, red, "FillScreen after Red click")

			vm.clickAt(70, 45, 190, 45)
			vm.waitMarkers("CACA", 5*time.Second)
			screen = vm.screenshot(width, height)
			// Verify the first printed glyph, including its orientation.
			for y, row := range font8x8['C'] {
				for x := 0; x < 8; x++ {
					want := red
					if row&(1<<x) != 0 {
						want = color.RGBA{255, 255, 255, 255}
					}
					requirePixel(t, screen, 8+x, 8+y, want, "PrintAction glyph")
				}
			}
		})
	}
}

func TestQEMUMouseDoesNotFireOnOutsideRelease(t *testing.T) {
	b := &Bootloader{Name: "outside"}
	b.Graphics(Mode320x200x256)
	b.Button(Button{Label: "Red", X: 20, Y: 30, W: 100, H: 30,
		OnClick: FillScreen(RGB(255, 0, 0))})
	dir := buildMultiStage(t, b)
	vm := startQEMU(t, dir, "outside.img")
	vm.bootedMarkers()

	// Press inside the button, drag far away, release: no click action.
	vm.monitor("mouse_move -90 -55")
	time.Sleep(100 * time.Millisecond)
	vm.monitor("mouse_button 1")
	time.Sleep(100 * time.Millisecond)
	vm.monitor("mouse_move 200 150")
	time.Sleep(100 * time.Millisecond)
	vm.monitor("mouse_button 0")
	time.Sleep(200 * time.Millisecond)
	if markers := vm.markers(); strings.Contains(markers, "C") {
		t.Errorf("release outside the button triggered a click; markers %q", markers)
	}
	screen := vm.screenshot(320, 200)
	requirePixel(t, screen, 5, 5, color.RGBA{A: 255}, "background must stay black")
}

func TestQEMUImageDisplay(t *testing.T) {
	for _, mode := range []VideoMode{Mode320x200x256, Mode640x480x256} {
		t.Run(fmt.Sprintf("mode_%d", mode), func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			pngPath := filepath.Join(dir, "green.png")
			width, height := mode.Dimensions()
			// The VBE case intentionally spans multiple 64KB banks.
			pattern := image.NewRGBA(image.Rect(0, 0, width, height))
			for y := 0; y < height; y++ {
				for x := 0; x < width; x++ {
					pattern.SetRGBA(x, y, color.RGBA{uint8(x/37%6) * 51, uint8(y/29%6) * 51, uint8((x+y)/41%6) * 51, 255})
				}
			}
			writeTestImage(t, pngPath, pattern)

			b := &Bootloader{Name: "picture"}
			b.Graphics(mode)
			if _, err := b.Image(pngPath, 0, 0); err != nil {
				t.Fatal(err)
			}
			b.Mouse()
			buildDir := buildMultiStage(t, b)
			vm := startQEMU(t, buildDir, "picture.img")
			vm.bootedMarkers()
			screen := vm.screenshot(width, height)
			for y := 10; y < height; y += 23 {
				for x := 10; x < width; x += 31 {
					if x >= width/2 && x < width/2+8 && y >= height/2 && y < height/2+8 {
						continue
					}
					r, g, bv := paletteEntry(b.images[0].Pixels[y*width+x])
					requirePixel(t, screen, x, y, color.RGBA{r, g, bv, 255}, "image pattern across banks")
				}
			}
		})
	}
}

func TestQEMUShowImageAction(t *testing.T) {
	fixture := filepath.Join(t.TempDir(), "picture.png")
	writePNG(t, fixture, 40, 40, color.RGBA{G: 255, A: 255})
	b := &Bootloader{Name: "restore"}
	b.Graphics(Mode320x200x256)
	id, err := b.Image(fixture, 5, 5)
	if err != nil {
		t.Fatal(err)
	}
	b.Button(Button{Label: "Clear", X: 20, Y: 70, W: 100, H: 30, OnClick: FillScreen(RGB(255, 0, 0))})
	b.Button(Button{Label: "Restore", X: 150, Y: 70, W: 100, H: 30, OnClick: ShowImage(id)})
	dir := buildMultiStage(t, b)
	vm := startQEMU(t, dir, "restore.img")
	vm.bootedMarkers()
	vm.clickAt(160, 100, 70, 85)
	vm.waitMarkers("CA", 5*time.Second)
	requirePixel(t, vm.screenshot(320, 200), 10, 10, color.RGBA{R: 255, A: 255}, "image cleared")
	vm.clickAt(70, 85, 200, 85)
	vm.waitMarkers("CACA", 5*time.Second)
	requirePixel(t, vm.screenshot(320, 200), 10, 10, color.RGBA{G: 255, A: 255}, "ShowImage restored pixels")
}

func TestQEMUTextMessages(t *testing.T) {
	b := &Bootloader{Name: "text"}
	b.Print("FIRST ")
	b.Print("SECOND")
	dir, _ := createInTemp(t, b)
	bin := assemble(t, filepath.Join(dir, "text.asm"), dir)
	if err := os.WriteFile(filepath.Join(dir, "text.img"), bin, 0o644); err != nil {
		t.Fatal(err)
	}
	vm := startQEMU(t, dir, "text.img")
	deadline := time.Now().Add(10 * time.Second)
	for {
		// Search the VGA text buffer; BIOS startup banners may precede it.
		output := vm.monitor("xp /4000bx 0xb8000")
		var cells []byte
		for _, line := range strings.Split(output, "\n") {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			for _, field := range fields[1:] {
				n, err := strconv.ParseUint(strings.TrimPrefix(field, "0x"), 16, 8)
				if err == nil {
					cells = append(cells, byte(n))
				}
			}
		}
		var chars []byte
		for i := 0; i < len(cells); i += 2 {
			chars = append(chars, cells[i])
		}
		if strings.Contains(string(chars), "FIRST SECOND") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("multiple text messages were not printed: %q", chars)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
