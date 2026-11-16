# What can a bootloader do?

A bootloader runs before any operating system, drivers, standard library or
processes exist. Every capability must be implemented directly against
firmware interfaces or hardware registers. This document maps the space from
the classic 512-byte experiments to the most advanced modern designs.

Legend for the **gootloader** column:

- **yes** — implemented and covered by tests
- **partial** — a basic form is implemented
- **no** — out of scope today, listed for reference

## 1. The 512-byte class: one boot sector, BIOS real mode

The BIOS loads exactly 512 bytes at `0x7C00`. With hand-written assembly,
a surprising amount fits:

| Capability | How it works | gootloader |
| --- | --- | --- |
| Print text | BIOS teletype, `int 0x10 AH=0x0E` | yes |
| Colored text and attributes | BIOS text modes and character attributes | no |
| Read keys | BIOS keyboard services, `int 0x16` | no |
| Read sectors from disk | BIOS disk services, `int 0x13` | yes (stage loader) |
| Pads/signs the sector | `times 510-($-$$) db 0`, `dw 0xAA55` | yes |
| CPU controls | `cli`, `sti`, `hlt`, reset vector jump | yes |
| Reboot | far jump to `F000:FFF0`, or keyboard-controller pulse | yes (action) |
| Beep | Programmable Interval Timer channel 2 + port `0x61` | no |
| Read the clock | RTC via `int 0x1A`, or CMOS ports `0x70/0x71` | no |
| Tiny games | Pong/Snake/Tron with mode 13h pixels and int 0x16 | no |
| Basic pixel graphics | VGA mode 13h, framebuffer at `0xA0000` | yes |
| Load more code | CHS/LBA reads of subsequent sectors | yes (automatic) |

## 2. The stage-2 class: beyond 512 bytes

Every serious bootloader becomes multi-stage. A small stage 1 loads a larger
stage 2, freeing the design from the sector budget. Gootloader switches to
this shape automatically when graphics features are used.

### Display and input

| Capability | Mechanism | gootloader |
| --- | --- | --- |
| 256-color graphics | VGA `0x13` or VESA VBE modes, DAC palette | yes |
| Higher resolutions | VBE mode queries (`0x4F00`/`0x4F01`) and mode set (`0x4F02`) | two modes |
| Banked framebuffers | VBE window switching (`0x4F05`) at `0xA0000` | yes |
| True-color linear framebuffer | VBE LFB bit + protected mode for >1MB access | no |
| PS/2 mouse | i8042 ports `0x60/0x64`, IRQ12, packet decoding | yes |
| USB mouse/keyboard | UHCI/OHCI/EHCI/XHCI host-controller drivers | no |
| Buttons and simple GUI | hit testing, repainting, bitmap font | yes |
| Double buffering / page flipping | off-screen RAM buffer + VBE display start | no |

Some BIOS implementations also expose PS/2 pointing-device services through
`int 0x15 AH=0xC2`. Gootloader uses its own i8042 driver instead; neither
approach supplies a general USB driver stack.

### Storage and files

| Capability | Mechanism | gootloader |
| --- | --- | --- |
| Load a raw payload | BIOS CHS/LBA reads with DMA-boundary handling | yes |
| Parse partitions | MBR partition table, GPT headers | no |
| Read filesystems | FAT12/16/32, ext2, ISO9660 drivers | no |
| Load a structured kernel | Multiboot, ELF32/ELF64 parsing and relocation | no |
| Initramfs/modules | file loading + kernel boot protocol handoff | no |
| Write to disk | BIOS writes; dangerous without a filesystem | no |

### Machine discovery and control

| Capability | Mechanism | gootloader |
| --- | --- | --- |
| Detect usable RAM | BIOS `int 0x15 E820` memory map | no |
| Enable >1MB addressing | A20 gate via port `0x92` or the i8042 | no |
| PCI device discovery | PCI config space ports `0xCF8/0xCFC` | no |
| ACPI tables | Root System Description Pointer scan + table parsing | no |
| SMBIOS inventory | SMBIOS entry-point scan and structure decode | no |
| Serial console | UART 16550 setup at `0x3F8`, polled output | partial* |
| CPU identification | `cpuid`, feature bits, vendor/model strings | no |
| Hardware shutdown | ACPI PM registers (usually needs AML/OSPM later) | no |

\* Gootloader emits QEMU debugcon markers on port `0xE9` for its headless
runtime tests, but it does not provide a general serial API.

### Memory models and kernels

| Capability | Mechanism | gootloader |
| --- | --- | --- |
| Unreal/"flat real" mode | protected-mode segment limits kept while back in real mode | no |
| 32-bit protected mode | GDT, descriptor setup, `cr0.PE`, far jump | no |
| Paging | page tables, `cr3`, `cr0.PG` | no |
| 64-bit long mode | PAE paging, EFER.LME, 64-bit code segment | no |
| Kernel handoff | documented register/memory protocol then jump | no |
| SMP bring-up | APIC, INIT/SIPI sequences to application processors | no |

## 3. Advanced interaction models

Desktop-like behavior is possible without an OS, but it is engineering, not
magic:

- **Event-driven GUI**: interrupt-driven mouse/keyboard queues, dirty-rectangle
  repainting, widgets and focus handling.
- **Menus for kernel selection**: parse configuration and boot entries from a
  filesystem, timeout countdowns, editable command lines (GRUB-style).
- **Network boot**: PXE UNDI API offered by firmware, or native NIC drivers;
  TFTP/HTTP downloads before kernel handoff.
- **Recovery logic**: checksum/fallback images, watchdogs, safe-mode entries,
  battery-aware update handling.
- **Persistence**: configuration sectors/files with atomic update rules.

None of these are currently implemented by gootloader; images, mouse input,
buttons and assembled actions are its interaction layer.

## 4. Security in advanced bootloaders

- **Trusted boot measurements**: a TPM records hashes of each boot component.
- **Verified/secure boot**: cryptographic signatures on kernels, configs and
  ramdisks; key handling and revocation.
- **Full-disk encryption handoff**: passphrase UI plus crypto in the loader.
- **Hardening**: no writable/executable mixed regions when paging is enabled,
  careful parsing of untrusted filesystem data.

These features dominate modern production bootloaders but are far beyond a
teaching-oriented generator.

## 5. UEFI: the modern alternative universe

UEFI replaces most BIOS-era work with firmware protocols. The output is a
PE/COFF `.efi` application, not a raw NASM boot sector.

| BIOS task | UEFI equivalent |
| --- | --- |
| VGA/VBE graphics | Graphics Output Protocol (GOP), linear framebuffer |
| PS/2 mouse driver | Simple Pointer Protocol / Absolute Pointer Protocol (when provided by firmware) |
| Raw sector loading | Simple File System Protocol and file I/O |
| `int 0x15 E820` | `GetMemoryMap()` boot service |
| Manual PCI probing | UEFI device handles and protocol negotiation |
| Text teletype | Console `OutputString()` |

UEFI applications can use C with a real toolchain, structured protocols and
much larger binaries; the tradeoff is a completely different build and boot
model. Gootloader currently targets BIOS + NASM only.

## 6. What "most advanced" looks like in practice

Production bootloaders such as GRUB2 combine nearly everything above:
multi-stage loading, scripted menus, filesystem and partition drivers,
disk decryption, network boot, graphics/themes, mouse support, secure-boot
verification, architecture-specific entry protocols and recovery logic.
They are effectively small single-purpose operating systems. A bootloader
generator is best understood as choosing a useful, verifiable slice of that
space—not reproducing all of GRUB in one Go package.
