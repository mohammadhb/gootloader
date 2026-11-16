package gootloader

// VideoMode selects the screen resolution used by Bootloader.Graphics.
// All modes have 256 colors using the shared palette documented in palette.go.
type VideoMode int

const (
	// Mode320x200x256 is VGA mode 13h: a linear framebuffer, no bank switching.
	// Supported by every VGA card and emulator.
	Mode320x200x256 VideoMode = 1
	// Mode640x480x256 is VBE mode 0x101: banked framebuffer, requires a VBE
	// BIOS (present in QEMU, Bochs and most real hardware).
	Mode640x480x256 VideoMode = 2
)

// Dimensions returns the mode's resolution in pixels.
func (m VideoMode) Dimensions() (width, height int) {
	if m == Mode640x480x256 {
		return 640, 480
	}
	return 320, 200
}

// ActionKind identifies what a button click does at boot time. Go code cannot
// run inside the bootloader, so clicks dispatch to these pre-generated actions
// instead of Go callbacks.
type ActionKind int

const (
	actionNone ActionKind = iota
	ActionPrint
	ActionShowImage
	ActionFillScreen
	ActionHalt
	ActionReboot
)

// Action is an operation the bootloader performs on a button click.
// Build one with PrintAction, ShowImage, FillScreen, Halt or Reboot.
type Action struct {
	Kind    ActionKind
	Message string // ActionPrint: text drawn on the next text line
	ImageID int    // ActionShowImage: index returned by Bootloader.Image
	Color   uint8  // ActionFillScreen: palette index (see RGB)
}

// PrintAction draws text at the next text line of the graphics screen.
// It is the graphics-mode counterpart of Bootloader.Print.
func PrintAction(message string) Action {
	return Action{Kind: ActionPrint, Message: message}
}

// ShowImage redraws an image previously registered with Bootloader.Image.
func ShowImage(imageID int) Action {
	return Action{Kind: ActionShowImage, ImageID: imageID}
}

// FillScreen fills the whole screen with a palette color and resets the
// text line cursor to the top.
func FillScreen(color uint8) Action {
	return Action{Kind: ActionFillScreen, Color: color}
}

// Halt stops the CPU in an infinite loop.
func Halt() Action {
	return Action{Kind: ActionHalt}
}

// Reboot restarts the machine by jumping to the BIOS reset vector.
func Reboot() Action {
	return Action{Kind: ActionReboot}
}

// Button is a clickable rectangle with a centered text label. Clicks are
// reported on release inside the rectangle, like desktop buttons.
type Button struct {
	Label       string
	X, Y, W, H  int
	FaceColor   uint8 // palette index of the button body (default: light gray)
	TextColor   uint8 // palette index of the label (default: black)
	PressColor  uint8 // palette index while pressed (default: dark gray)
	BorderColor uint8 // palette index of the 1px border (default: white)
	OnClick     Action
}

func (b Button) faceColor() uint8 {
	if b.FaceColor == 0 {
		return RGB(200, 200, 200)
	}
	return b.FaceColor
}

func (b Button) textColor() uint8 {
	if b.TextColor == 0 {
		return 0 // palette index 0 is black
	}
	return b.TextColor
}

func (b Button) pressColor() uint8 {
	if b.PressColor == 0 {
		return RGB(110, 110, 110)
	}
	return b.PressColor
}

func (b Button) borderColor() uint8 {
	if b.BorderColor == 0 {
		return RGB(255, 255, 255)
	}
	return b.BorderColor
}
