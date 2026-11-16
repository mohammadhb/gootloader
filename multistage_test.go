package gootloader

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// buildMultiStage generates a graphical bootloader in a temp dir and runs its
// build script, returning the directory and resulting files.
func buildMultiStage(t *testing.T, b *Bootloader) string {
	t.Helper()
	if _, err := exec.LookPath("nasm"); err != nil {
		t.Skip("nasm not installed; skipping multi-stage build test")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	if err := b.Create(); err != nil {
		t.Fatalf("Create() failed: %v", err)
	}
	cmd := exec.Command("sh", b.Name+"_build.sh")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build script failed: %v\n%s", err, out)
	}
	return dir
}

func TestMultiStageEmitsFiles(t *testing.T) {
	b := &Bootloader{Name: "files"}
	b.Graphics(Mode320x200x256)
	b.Button(Button{Label: "Go", X: 10, Y: 10, W: 80, H: 24, OnClick: Halt()})
	dir := t.TempDir()
	t.Chdir(dir)
	if err := b.Create(); err != nil {
		t.Fatalf("Create() failed: %v", err)
	}
	for _, name := range []string{"files_stage1.asm", "files_stage2.asm", "files_build.sh"} {
		if _, err := os.Stat(name); err != nil {
			t.Errorf("expected generated file %s: %v", name, err)
		}
	}
	stage1, _ := os.ReadFile("files_stage1.asm")
	if !strings.Contains(string(stage1), "times 510 - ($ - $$) db 0") {
		t.Error("stage 1 is not padded into a boot sector")
	}
	stage2, _ := os.ReadFile("files_stage2.asm")
	if !strings.Contains(string(stage2), "org 0x8000") {
		t.Error("stage 2 does not use the documented load address")
	}
}

func TestMultiStageBuilds(t *testing.T) {
	for _, mode := range []VideoMode{Mode320x200x256, Mode640x480x256} {
		t.Run(fmt.Sprintf("mode_%d", mode), func(t *testing.T) {
			b := &Bootloader{Name: "multi"}
			b.Graphics(mode)
			b.Button(Button{Label: "Red", X: 20, Y: 20, W: 100, H: 30,
				OnClick: FillScreen(RGB(255, 0, 0))})
			b.Button(Button{Label: "Talk", X: 140, Y: 20, W: 100, H: 30,
				OnClick: PrintAction("Ready")})
			b.Button(Button{Label: "Off", X: 20, Y: 70, W: 80, H: 24, OnClick: Halt()})
			dir := buildMultiStage(t, b)
			sector := assemble(t, filepath.Join(dir, "multi_stage1.asm"), dir)
			checkBootSector(t, sector)
		})
	}
}

func TestGraphicsValidation(t *testing.T) {
	b := &Bootloader{Name: "bad"}
	b.Graphics(Mode320x200x256)
	b.Button(Button{Label: "X", X: 300, Y: 180, W: 40, H: 30, OnClick: Halt()})
	if err := b.Create(); err == nil {
		t.Error("off-screen button was accepted")
	}

	b = &Bootloader{Name: "bad"}
	b.Graphics(Mode320x200x256)
	b.Button(Button{Label: "X", X: 10, Y: 10, W: 4, H: 4, OnClick: Halt()})
	if err := b.Create(); err == nil {
		t.Error("tiny button was accepted")
	}

	b = &Bootloader{Name: "bad"}
	b.Graphics(Mode320x200x256)
	b.Button(Button{Label: "X", X: 10, Y: 10, W: 40, H: 20})
	if err := b.Create(); err == nil {
		t.Error("button without an action was accepted")
	}

	b = &Bootloader{Name: "bad"}
	b.Graphics(Mode320x200x256)
	b.Button(Button{Label: "X", X: 10, Y: 10, W: 40, H: 20, OnClick: ShowImage(3)})
	if err := b.Create(); err == nil {
		t.Error("ShowImage with no registered image was accepted")
	}

	b = &Bootloader{Name: "bad"}
	b.Print("text")
	b.Graphics(Mode320x200x256)
	if err := b.Create(); err == nil {
		t.Error("mixing text-mode Print with Graphics was accepted")
	}
}

// writePNG writes a solid-color RGBA PNG for image pipeline tests.
func writePNG(t *testing.T, path string, width, height int, c color.RGBA) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	writeTestImage(t, path, img)
}

func writeTestImage(t *testing.T, path string, img image.Image) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := png.Encode(file, img); err != nil {
		t.Fatal(err)
	}
}

func TestExtremeImageAspectRatio(t *testing.T) {
	for _, bounds := range []image.Rectangle{image.Rect(0, 0, 1000, 1), image.Rect(0, 0, 1, 1000)} {
		got := scaleToFit(image.NewRGBA(bounds), 10, 10).Bounds()
		if got.Dx() < 1 || got.Dy() < 1 || got.Dx() > 10 || got.Dy() > 10 {
			t.Fatalf("invalid scaled bounds %v for %v", got, bounds)
		}
	}
}

func TestTransparentImageCompositing(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	src.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 128})
	src.SetNRGBA(1, 0, color.NRGBA{G: 255, A: 0})
	pixels := quantize(src)
	r, g, b := paletteEntry(pixels[0])
	if r < 100 || r > 160 || g > 20 || b > 20 {
		t.Fatalf("half-transparent red composited incorrectly: %d,%d,%d", r, g, b)
	}
	r, g, b = paletteEntry(pixels[1])
	if r != 0 || g != 0 || b != 0 {
		t.Fatalf("transparent pixel is not black: %d,%d,%d", r, g, b)
	}
}

func TestUnsafeOutputNames(t *testing.T) {
	for _, name := range []string{`bad"name`, "bad\nname", "$(touch bad)", "../bad", "-bad"} {
		b := Bootloader{Name: name}
		if err := b.Validate(); err == nil {
			t.Errorf("unsafe name %q accepted", name)
		}
	}
}

func TestImagePipeline(t *testing.T) {
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "green.png")
	writePNG(t, pngPath, 32, 24, color.RGBA{G: 255, A: 255})

	b := &Bootloader{Name: "img"}
	b.Graphics(Mode320x200x256)
	id, err := b.Image(pngPath, 4, 6)
	if err != nil {
		t.Fatalf("Image() failed: %v", err)
	}
	if id != 0 {
		t.Errorf("first image index = %d, want 0", id)
	}
	img := b.images[0]
	if img.Width != 32 || img.Height != 24 || img.X != 4 || img.Y != 6 {
		t.Errorf("image geometry = %+v, want 32x24 at (4,6)", img)
	}
	green := RGB(0, 255, 0)
	for i, pixel := range img.Pixels {
		if pixel != green {
			t.Fatalf("solid-color image pixel %d = %d, want %d", i, pixel, green)
		}
	}
}

func TestImageDownscales(t *testing.T) {
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "big.png")
	writePNG(t, pngPath, 100, 100, color.RGBA{R: 255, A: 255})
	b := &Bootloader{Name: "scale"}
	b.Graphics(Mode320x200x256)
	if _, err := b.Image(pngPath, 290, 180); err != nil {
		t.Fatalf("Image() failed: %v", err)
	}
	img := b.images[0]
	if img.X+img.Width > 320 || img.Y+img.Height > 200 {
		t.Errorf("scaled image %dx%d at (%d,%d) overflows the screen", img.Width, img.Height, img.X, img.Y)
	}
}

func TestImageRequiresGraphics(t *testing.T) {
	b := &Bootloader{Name: "noGraphics"}
	if _, err := b.Image("anything.png", 0, 0); err == nil {
		t.Error("Image without Graphics was accepted")
	}
}

func TestPaletteConventions(t *testing.T) {
	for name, c := range map[string][3]uint8{"white": {255, 255, 255}, "black": {0, 0, 0}} {
		r, g, b := paletteEntry(RGB(c[0], c[1], c[2]))
		if r != c[0] || g != c[1] || b != c[2] {
			t.Errorf("%s maps to RGB(%d,%d,%d), want exact %v", name, r, g, b, c)
		}
	}
	if data := paletteData(); len(data) != 256*3 {
		t.Errorf("palette data = %d bytes, want 768", len(data))
	}
	if data := fontData(); len(data) != 128*8 {
		t.Errorf("font data = %d bytes, want 1024", len(data))
	}
}
