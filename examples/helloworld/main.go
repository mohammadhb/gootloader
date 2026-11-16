// Command helloworld generates a bootloader that prints "Hello World!".
//
// Run it from the repository root, then assemble and boot the result:
//
//	go run ./examples/helloworld
//	nasm MyFirstBootloader.asm -f bin -o boot.bin
//	qemu-system-i386 -fda boot.bin
//
// MyFirstBootloader.asm and boot.bin are generated output, not source files;
// they can be removed after testing and regenerated with the commands above.
package main

import (
	"log"

	gootloader "github.com/mohammadhb/gootloader"
)

func main() {
	bl := gootloader.Bootloader{
		Name: "MyFirstBootloader",
	}

	bl.Print("Hello World!")
	if err := bl.Create(); err != nil {
		log.Fatal(err)
	}
}
