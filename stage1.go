package gootloader

// stage1Source renders the 512-byte multi-stage boot sector.
//
// Stage 1 loads PAYLOAD_SECTORS sectors after the boot sector to physical
// address 0x8000 using BIOS int 0x13 (CHS), then far-jumps there with CS=0.
// Stage 2 is assembled with org 0x8000 and runs with all segments zero, so
// its code labels are physical addresses. Stage 2 converts image pointers
// beyond 64KB to segment:offset pairs when copying pixels.
//
// PAYLOAD_SECTORS is normally passed by the build script, which knows the
// assembled stage 2 size; the default keeps the file assemblable on its own.
//
// CHS reads are chunked to respect three limits at once: sectors left on the
// current track (18 for a 1.44MB floppy), sectors still to load, and the
// 64KB DMA boundary that floppy transfers must not cross. Each read retries
// three times with a controller reset, as real BIOSes expect.
const stage1Source = `bits 16
org 0x7C00

%ifndef PAYLOAD_SECTORS
%define PAYLOAD_SECTORS 1
%endif

%define STAGE2_PHYS 0x8000
%define SECTORS_PER_TRACK 18

start:
	cli
	xor ax, ax
	mov ds, ax
	mov es, ax
	mov ss, ax
	mov sp, 0x7C00
	cld
	sti
	mov [drive], dl

	mov dword [bufPtr], STAGE2_PHYS
	mov word [remaining], PAYLOAD_SECTORS
	mov byte [cyl], 0
	mov byte [head], 0
	mov byte [sector], 2 ; the boot sector itself is sector 1

readLoop:
	cmp word [remaining], 0
	je loaded

	; ES:BX = linear buffer address (always 512-byte aligned).
	mov eax, [bufPtr]
	mov edx, eax
	shr edx, 4
	mov es, dx
	xor bx, bx

	; chunk = remaining, clamped to sectors left on this track ...
	mov cx, [remaining]
	mov ax, SECTORS_PER_TRACK + 1
	movzx dx, byte [sector]
	sub ax, dx
	cmp cx, ax
	jbe .trackOK
	mov cx, ax
.trackOK:
	; ... and to whole sectors before the next 64KB DMA boundary.
	mov eax, [bufPtr]
	and eax, 0xFFFF
	mov edx, 0x10000
	sub edx, eax
	shr edx, 9
	cmp cx, dx
	jbe .dmaOK
	mov cx, dx
.dmaOK:
	mov [chunk], cx
	mov byte [retries], 3

.attempt:
	mov eax, [bufPtr]
	mov edx, eax
	shr edx, 4
	mov es, dx
	xor bx, bx
	mov ax, cx
	mov ah, 0x02
	mov cl, [sector]
	mov ch, [cyl]
	mov dh, [head]
	mov dl, [drive]
	int 0x13
	jnc .readOK
	xor ah, ah ; reset the disk controller before retrying
	mov dl, [drive]
	int 0x13
	mov cx, [chunk]
	dec byte [retries]
	jnz .attempt
	jmp diskError
.readOK:

	mov ax, [chunk]
	sub [remaining], ax
	movzx eax, word [chunk]
	shl eax, 9
	add [bufPtr], eax

	; Advance CHS: past the track end, flip head, then bump the cylinder.
	mov ax, [chunk]
	add [sector], al
	cmp byte [sector], SECTORS_PER_TRACK + 1
	jb readLoop
	mov byte [sector], 1
	xor byte [head], 1
	cmp byte [head], 0
	jne readLoop
	inc byte [cyl]
	jmp readLoop

loaded:
	mov al, 'L'
	out 0xE9, al
	mov dl, [drive]
	jmp 0:STAGE2_PHYS

diskError:
	mov al, 'D'
	out 0xE9, al
	mov si, errorMsg
	mov ah, 0x0E
.print:
	lodsb
	or al, al
	jz .halt
	int 0x10
	jmp .print
.halt:
	jmp .halt

drive:	 db 0
retries: db 0
cyl:	 db 0
head:	 db 0
sector:  db 0
chunk:	 dw 0
remaining: dw 0
bufPtr:  dd 0
errorMsg: db "Stage2 load error", 0

times 510 - ($ - $$) db 0
dw 0xAA55
`
