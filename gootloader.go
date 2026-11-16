// Package gootloader generates bootable x86 bootloader assembly from Go code.
//
// A Bootloader collects messages and optional raw NASM instructions, and
// Create renders them into boot sector source files. Assemble the result with
// NASM and boot it with QEMU.
//
// Two output shapes exist:
//
//   - Text mode (only Print used): a single 512-byte boot sector,
//     <Name>.asm, using BIOS teletype output.
//   - Graphics mode (Graphics, Image, Mouse or Button used): a multi-stage
//     bootloader with 256-color graphics, embedded images, PS/2 mouse input
//     and clickable buttons. Create emits <Name>_stage1.asm (the 512-byte
//     loader), <Name>_stage2.asm (graphics/GUI code), <Name>_imgN.bin (image
//     data) and <Name>_build.sh, which assembles everything into <Name>.img
//     ready for qemu-system-i386 -fda.
//
// Button clicks run pre-generated actions (see PrintAction, ShowImage,
// FillScreen, Halt, Reboot): Go code itself cannot execute at boot time.
package gootloader

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Bootloader describes the bootloader to generate.
type Bootloader struct {
	Name         string   // base name of the generated <Name>.asm file (required)
	Arch         int      // reserved for future use; currently ignored
	ModeBit      int      // CPU mode in bits, 16 or 32 (default 16)
	Loaddest     int      // address the BIOS loads the sector at (default 0x7C00)
	Instructions []string // optional raw NASM lines, emitted right after startup

	messages     []string
	videoMode    VideoMode
	mouseEnabled bool
	images       []imageResource
	buttons      []Button
}

const (
	defaultModeBit  = 16
	defaultLoaddest = 0x7C00
	bootSectorSize  = 512
	maxPayloadBytes = bootSectorSize - 2 // the last two bytes hold the 0xAA55 signature
)

// Print appends code that displays message on screen using the BIOS teletype
// service (int 0x10, ah=0x0E) in text mode. Print may be called multiple
// times; each message gets its own labels and is printed in order.
// For graphics mode, use button actions (PrintAction) instead.
func (b *Bootloader) Print(message string) {
	b.messages = append(b.messages, message)
}

// Graphics switches the generated bootloader to a 256-color graphical mode
// (see Mode320x200x256 and Mode640x480x256). This makes the output
// multi-stage because graphics code and data do not fit in one boot sector.
func (b *Bootloader) Graphics(mode VideoMode) {
	b.videoMode = mode
}

// Mouse enables the PS/2 mouse driver and an on-screen arrow cursor.
// Registering a Button also enables the mouse automatically.
func (b *Bootloader) Mouse() {
	b.mouseEnabled = true
}

// Button adds a clickable button to the graphics screen. Geometry is in
// pixels. Buttons enable the mouse driver automatically.
func (b *Bootloader) Button(btn Button) {
	b.buttons = append(b.buttons, btn)
	b.mouseEnabled = true
}

// Create renders the bootloader and writes the generated files in the current
// directory. It does not mutate b, so repeated calls produce the same files.
func (b *Bootloader) Create() error {
	if err := b.Validate(); err != nil {
		return err
	}
	if b.videoMode != 0 {
		return b.createMultiStage()
	}
	return os.WriteFile(b.Name+".asm", []byte(b.source()), 0o644)
}

// Validate checks the bootloader configuration.
func (b *Bootloader) Validate() error {
	if b.Name == "" {
		return fmt.Errorf("gootloader: Bootloader.Name is required")
	}
	if strings.ContainsAny(b.Name, `/\`) {
		return fmt.Errorf("gootloader: Bootloader.Name must not contain path separators: %q", b.Name)
	}
	if strings.HasPrefix(b.Name, "-") {
		return fmt.Errorf("gootloader: Name must not start with a hyphen")
	}
	for _, ch := range b.Name {
		if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '_' || ch == '-') {
			return fmt.Errorf("gootloader: Name must contain only letters, digits, underscores or hyphens")
		}
	}
	if b.ModeBit != 0 && b.ModeBit != 16 && b.ModeBit != 32 {
		return fmt.Errorf("gootloader: ModeBit must be 16 or 32, got %d", b.ModeBit)
	}
	if b.videoMode != 0 {
		return b.validateGraphics()
	}
	if b.mouseEnabled || len(b.images) > 0 || len(b.buttons) > 0 {
		return fmt.Errorf("gootloader: mouse, images and buttons require Graphics")
	}
	if size := b.worstCaseBytes(); size > maxPayloadBytes {
		return fmt.Errorf("gootloader: generated bootloader needs up to %d bytes, but a boot sector holds %d", size, maxPayloadBytes)
	}
	return nil
}

// validateGraphics checks constraints specific to graphical bootloaders.
func (b *Bootloader) validateGraphics() error {
	if b.ModeBit != 0 && b.ModeBit != 16 {
		return fmt.Errorf("gootloader: graphics bootloaders require 16-bit real mode")
	}
	if b.Loaddest != 0 && b.Loaddest != defaultLoaddest {
		return fmt.Errorf("gootloader: graphics bootloaders must load at 0x7C00")
	}
	if len(b.Instructions) != 0 {
		return fmt.Errorf("gootloader: raw Instructions are only supported in text mode")
	}
	if b.videoMode != Mode320x200x256 && b.videoMode != Mode640x480x256 {
		return fmt.Errorf("gootloader: unknown video mode %d", b.videoMode)
	}
	if b.messages != nil {
		return fmt.Errorf("gootloader: Print is text-mode only; use PrintAction in a button for graphics-mode text")
	}
	width, height := b.videoMode.Dimensions()
	total := 16 * 1024 // allowance for code, font, palette and variables
	for i, img := range b.images {
		if img.X < 0 || img.Y < 0 || img.X+img.Width > width || img.Y+img.Height > height {
			return fmt.Errorf("gootloader: image %d does not fit the %dx%d screen", i, width, height)
		}
		total += img.Width*img.Height + imageBlobOverhead
	}
	if total > maxStage2Bytes {
		return fmt.Errorf("gootloader: image payload (~%d bytes) exceeds the %d byte stage 2 limit", total, maxStage2Bytes)
	}
	for i, btn := range b.buttons {
		if btn.W <= 0 || btn.H <= 0 || btn.X < 0 || btn.Y < 0 || btn.W > width || btn.H > height || btn.X > width-btn.W || btn.Y > height-btn.H {
			return fmt.Errorf("gootloader: button %d (%q) has invalid geometry for a %dx%d screen", i, btn.Label, width, height)
		}
		if len(btn.Label) > maxTextLength {
			return fmt.Errorf("gootloader: button %d label exceeds %d characters", i, maxTextLength)
		}
		if btn.W < 8 || btn.H < 8 {
			return fmt.Errorf("gootloader: button %d (%q) must be at least 8x8 pixels", i, btn.Label)
		}
		if len(btn.Label)*8 > btn.W-2 || btn.H < 10 {
			return fmt.Errorf("gootloader: button %d must fit its label and border", i)
		}
		if !printableASCII(btn.Label) {
			return fmt.Errorf("gootloader: button %d label must be printable ASCII", i)
		}
		if err := b.validateAction(btn.OnClick); err != nil {
			return fmt.Errorf("gootloader: button %d (%q): %w", i, btn.Label, err)
		}
	}
	return nil
}

func (b *Bootloader) validateAction(a Action) error {
	switch a.Kind {
	case actionNone:
		return fmt.Errorf("OnClick is required (e.g. FillScreen, PrintAction, Halt)")
	case ActionPrint:
		if len(a.Message) > maxTextLength {
			return fmt.Errorf("action message exceeds %d characters", maxTextLength)
		}
		width, _ := b.videoMode.Dimensions()
		if len(a.Message)*8 > width-8 || !printableASCII(a.Message) {
			return fmt.Errorf("action message must be printable ASCII and fit the screen")
		}
	case ActionShowImage:
		if a.ImageID < 0 || a.ImageID >= len(b.images) {
			return fmt.Errorf("ShowImage(%d) does not match a registered image", a.ImageID)
		}
	case ActionFillScreen, ActionHalt, ActionReboot:
		return nil
	default:
		return fmt.Errorf("unknown action kind %d", a.Kind)
	}
	return nil
}

func printableASCII(s string) bool {
	for _, ch := range s {
		if ch < 32 || ch > 126 {
			return false
		}
	}
	return true
}

const (
	// maxTextLength bounds strings rendered by the graphics text routine
	// (its scanline buffer holds 64 characters x 8 pixels).
	maxTextLength = 64
	// maxStage2Bytes keeps stage 2 below the BIOS Extended Data Area:
	// load base 0x8000 plus this limit stays under 0x9C000.
	maxStage2Bytes = 0x94000
	// imageBlobOverhead is a rough allowance per image for descriptors/code.
	imageBlobOverhead = 64
)

// source renders the complete text-mode assembly listing.
// The configuration must already be validated (see Validate).
func (b *Bootloader) source() string {
	mode := b.ModeBit
	if mode == 0 {
		mode = defaultModeBit
	}
	dest := b.Loaddest
	if dest == 0 {
		dest = defaultLoaddest
	}

	var out strings.Builder
	fmt.Fprintf(&out, "bits %d\n", mode)
	fmt.Fprintf(&out, "org 0x%X\n\n", dest)
	out.WriteString("start:\ncli\nxor ax, ax\nmov ds, ax\nmov ss, ax\nmov sp, 0x7C00\ncld\nsti\n")
	for _, line := range b.Instructions {
		out.WriteString(line)
		if !strings.HasSuffix(line, "\n") {
			out.WriteByte('\n')
		}
	}
	for i := range b.messages {
		fmt.Fprintf(&out, "mov si, msg%d\n", i)
		out.WriteString("mov ah, 0x0E\nxor bx, bx\n")
		fmt.Fprintf(&out, ".loop%d:\n", i)
		fmt.Fprintf(&out, "lodsb\nor al, al\njz .done%d\nint 0x10\n", i)
		fmt.Fprintf(&out, "jmp .loop%d\n", i)
		fmt.Fprintf(&out, ".done%d:\n", i)
	}
	// Spin forever so execution never falls through into the message data.
	out.WriteString("halt:\njmp halt\n")
	for i, message := range b.messages {
		fmt.Fprintf(&out, "msg%d: db %s\n", i, asmString(message))
	}
	out.WriteString("times 510 - ($ - $$) db 0\n")
	out.WriteString("dw 0xAA55\n")
	return out.String()
}

// worstCaseBytes bounds the assembled size of the text-mode code and message
// data. Jumps are budgeted as near (worst-case) encodings so the bound holds
// whatever NASM picks. Raw Instructions are not counted: their size is unknown.
func (b *Bootloader) worstCaseBytes() int {
	size := 32 // startup and halt loop, with room for either encoding mode
	for _, message := range b.messages {
		size += 32               // print loop, budgeted for either encoding mode
		size += len(message) + 1 // string bytes plus the terminating zero
	}
	return size
}

// asmString renders message as NASM db operands. NASM quoted strings have no
// escape sequences, so embedded double quotes are emitted as byte value 34.
func asmString(message string) string {
	var operands []string
	start := 0
	for i := 0; i < len(message); i++ {
		ch := message[i]
		if ch >= 32 && ch <= 126 && ch != '"' {
			continue
		}
		if start < i {
			operands = append(operands, `"`+message[start:i]+`"`)
		}
		operands = append(operands, strconv.Itoa(int(ch)))
		start = i + 1
	}
	if start < len(message) {
		operands = append(operands, `"`+message[start:]+`"`)
	}
	operands = append(operands, "0")
	return strings.Join(operands, ", ")
}
