// Command gui generates a graphical multi-stage bootloader with an embedded
// image, a PS/2 mouse cursor and four clickable buttons.
//
// Run it from the repository root, then build and boot the generated image:
//
//	go run ./examples/gui
//	sh gui_build.sh
//	qemu-system-i386 -vga std -fda gui.img
//
// Output files (gui_stage1.asm, gui_stage2.asm, gui_img0.bin, gui_build.sh
// and gui.img) are written to the current directory.
// These generated files are disposable; rerun this command and the build
// script to recreate them. See README.md for the cleanup command.
package main

import (
	"fmt"
	"log"

	gootloader "github.com/mohammadhb/gootloader"
)

func main() {
	bl := gootloader.Bootloader{Name: "gui"}
	bl.Graphics(gootloader.Mode640x480x256)

	logo, err := bl.Image("logo.png", 16, 16)
	if err != nil {
		log.Fatal(err)
	}

	bl.Button(gootloader.Button{
		Label: "Blue screen", X: 400, Y: 30, W: 200, H: 40,
		OnClick: gootloader.FillScreen(gootloader.RGB(30, 60, 160)),
	})
	bl.Button(gootloader.Button{
		Label: "Show logo", X: 400, Y: 90, W: 200, H: 40,
		OnClick: gootloader.ShowImage(logo),
	})
	bl.Button(gootloader.Button{
		Label: "Say hello", X: 400, Y: 150, W: 200, H: 40,
		OnClick: gootloader.PrintAction("Hello from a clickable bootloader!"),
	})
	bl.Button(gootloader.Button{
		Label: "Reboot", X: 400, Y: 210, W: 200, H: 40,
		OnClick: gootloader.Reboot(),
	})

	if err := bl.Create(); err != nil {
		log.Fatal(err)
	}
	fmt.Println("Run: sh gui_build.sh")
	fmt.Println("Boot: qemu-system-i386 -vga std -fda gui.img")
}
