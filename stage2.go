package gootloader

import (
	"fmt"
	"os"
	"strings"
)

// Stage 2 memory model
// --------------------
// Stage 2 is assembled with org 0x8000 and entered via a far jump to 0:0x8000,
// so CS=DS=ES=SS=0 and every label is a physical address. Code and small data
// (font, palette, tables) stay below physical 64KB. Image blobs can extend
// beyond that: copyPixels converts physical pointers to segment:offset pairs
// without exceeding the real-mode segment limit. No A20 or unreal mode.
//
// The framebuffer window sits at ES=0xA000. All drawing goes through two
// primitives that take a *linear* framebuffer offset, switch VBE banks as
// needed and split copies at the 64KB window boundary:
//
//   blitRow: ESI = source physical address, EBP = linear dst, ECX = pixels
//   fillRow: EBP = linear dst, ECX = pixels, color in [fillColor]
//   readRow: ESI = destination buffer, EBP = linear src, ECX = pixels
//
// Rectangles, images, glyph scanlines and the mouse cursor are all expressed
// with those primitives, so bank handling exists exactly once.

// stage2Header is the entry point and mode setup. Draw calls are emitted
// unconditionally; drawImages/drawButtons/gfxPrint dispatch to generated code.
const stage2Header = `bits 16
org 0x8000

entry:
	xor ax, ax
	mov ds, ax
	mov es, ax
	mov ss, ax
	mov sp, 0x7C00
	cld
	mov al, 'B'
	call dbg
	call videoInit
	mov al, 'G'
	call dbg
	call drawImages
	mov al, 'I'
	call dbg
	call drawButtons
	call mouseInit
	mov al, 'M'
	call dbg
%if MOUSE
	; Start with the pointer in the center of the screen.
	mov ax, [screenW]
	shr ax, 1
	mov [mouseX], ax
	mov ax, [screenH]
	shr ax, 1
	mov [mouseY], ax
	call cursorShow
%endif
	sti
mainLoop:
	hlt
%if MOUSE
	call mousePoll
%endif
	jmp mainLoop

; dbg: emit progress marker AL on QEMU's debugcon port (0xE9).
; Harmless on hardware without the debug device.
dbg:
	push dx
	mov dx, 0xE9
	out dx, al
	pop dx
	ret

videoInit:
%if VIDEO_MODE = 13
	mov ax, 0x0013
	int 0x10
	mov word [modePitch], 320
	mov word [screenW], 320
	mov word [screenH], 200
	mov byte [isVBE], 0
%else
	; Query VBE mode 0x101 (640x480x256) before selecting it.
	mov ax, 0x4F01
	mov cx, 0x0101
	mov di, vbeInfo
	int 0x10
	cmp ax, 0x004F
	jne videoFail
	movzx eax, word [vbeInfo+4] ; window granularity, KB
	shl eax, 10
	mov [bankSize], eax
	mov ax, [vbeInfo+16]	    ; bytes per scanline
	mov [modePitch], ax
	mov ax, [vbeInfo+18]
	mov [screenW], ax
	mov ax, [vbeInfo+20]
	mov [screenH], ax
	mov byte [isVBE], 1
	mov ax, 0x4F02
	mov bx, 0x0101
	int 0x10
	cmp ax, 0x004F
	jne videoFail
%endif
	; Load the shared 256-color palette into the VGA DAC (6-bit triplets).
	xor al, al
	mov dx, 0x3C8
	out dx, al
	mov si, palette
	mov cx, 256*3
	mov dx, 0x3C9
.palLoop:
	lodsb
	out dx, al
	loop .palLoop
	xor al, al
	call fillScreen
	ret

videoFail:
	mov al, 'E'
	call dbg
.stop:
	jmp .stop
`

// stage2Framebuffer is the banked core: setBank plus row copy/fill/read and
// the rectangle helpers built on top of them.
const stage2Framebuffer = `
; setBank: EAX = linear framebuffer offset.
; Returns EDI = offset within the 64KB window; selects the VBE bank.
; Clobbers EAX, EDX, EDI. Preserves EBX, ECX, ESI, EBP, ES.
setBank:
	cmp byte [isVBE], 0
	jne .vbe
	mov edi, eax
	ret
.vbe:
	push ebx
	push ecx
	xor edx, edx
	div dword [bankSize]
	mov edi, edx
	cmp ax, [curBank]
	je .done
	push eax
	mov [curBank], ax
	mov dx, ax
	xor bx, bx		; window A, set bank
	mov ax, 0x4F05
	push esi
	push edi
	push ebp
	push es
	int 0x10
	pop es
	pop ebp
	pop edi
	pop esi
	pop eax
.done:
	pop ecx
	pop ebx
	ret

; fillRow: EBP = linear dst, ECX = pixel count, color = [fillColor].
; Clobbers EAX, ECX, EDX, EDI, EBP. Preserves EBX, ESI. Restores ES.
fillRow:
	push es
	mov dx, 0xA000
	mov es, dx
.next:
	mov eax, ebp
	call setBank
	mov edx, 0x10000
	sub edx, edi
	cmp ecx, edx
	jbe .last
	push ecx
	mov ecx, edx
	mov al, [fillColor]
	a32 rep stosb
	add ebp, edx
	pop ecx
	sub ecx, edx
	jmp .next
.last:
	mov al, [fillColor]
	a32 rep stosb
	pop es
	ret

; blitRow: ESI = source physical, EBP = linear dst, ECX = pixels.
; Advances ESI past the copied pixels. Same clobbers as fillRow.
blitRow:
	push es
	mov dx, 0xA000
	mov es, dx
.next:
	mov eax, ebp
	call setBank
	mov edx, 0x10000
	sub edx, edi
	cmp ecx, edx
	jbe .last
	push ecx
	mov ecx, edx
	call copyPixels
	add ebp, edx
	pop ecx
	sub ecx, edx
	jmp .next
.last:
	call copyPixels
	pop es
	ret

; copyPixels: convert the physical image pointer to canonical DS:ESI.
; Each source row is at most 640 pixels, so the 0..15 source offset and
; the copy stay within the real-mode segment limit. Restore DS before
; accessing engine variables; return ESI as an advanced physical pointer.
copyPixels:
	push ds
	push eax
	push esi
	push ecx
	mov eax, esi
	shr eax, 4
	mov ds, ax
	and esi, 15
	a32 rep movsb
	pop ecx
	pop esi
	add esi, ecx
	xor ecx, ecx
	pop eax
	pop ds
	ret

; readRow: ESI = destination buffer, EBP = linear source, ECX = pixels.
; Advances ESI. Same clobbers as fillRow. Used to save cursor background.
readRow:
	push es
	mov dx, 0xA000
	mov es, dx
.next:
	mov eax, ebp
	call setBank
	mov edx, 0x10000
	sub edx, edi
	cmp ecx, edx
	jbe .last
	push ecx
	mov ecx, edx
.copy:
	mov al, [es:edi]
	mov [esi], al
	inc esi
	inc edi
	dec ecx
	jnz .copy
	add ebp, edx
	pop ecx
	sub ecx, edx
	jmp .next
.last:
	mov al, [es:edi]
	mov [esi], al
	inc esi
	inc edi
	dec ecx
	jnz .last
	pop es
	ret

; rectGeometry: EBP = rectY*pitch + rectX (first row's linear offset).
; Clobbers EAX, EBP.
rectGeometry:
	movzx ebp, word [rectY]
	movzx eax, word [modePitch]
	imul ebp, eax
	movzx eax, word [rectX]
	add ebp, eax
	ret

; fillRect: fills rectX/rectY/rectW/rectH with [fillColor]. Preserves all.
fillRect:
	pushad
	call rectGeometry
	mov cx, [rectH]
.row:
	push cx
	push ebp
	movzx ecx, word [rectW]
	call fillRow
	pop ebp
	movzx eax, word [modePitch]
	add ebp, eax
	pop cx
	loop .row
	popad
	ret

; blitBlock: blits rectW x rectH rows from ESI (physical) to rectX/rectY.
blitBlock:
	pushad
	call rectGeometry
	mov cx, [rectH]
.row:
	push cx
	push ebp
	movzx ecx, word [rectW]
	call blitRow
	pop ebp
	movzx eax, word [modePitch]
	add ebp, eax
	pop cx
	loop .row
	popad
	ret

; readBlock: reads rectW x rectH pixels at rectX/rectY into ESI (physical).
readBlock:
	pushad
	call rectGeometry
	mov cx, [rectH]
.row:
	push cx
	push ebp
	movzx ecx, word [rectW]
	call readRow
	pop ebp
	movzx eax, word [modePitch]
	add ebp, eax
	pop cx
	loop .row
	popad
	ret

; fillScreen: AL = new background color; also resets the text line cursor.
fillScreen:
	mov [fillColor], al
	mov [screenBG], al
	mov word [textY], 8
	mov word [rectX], 0
	mov word [rectY], 0
	mov ax, [screenW]
	mov [rectW], ax
	mov ax, [screenH]
	mov [rectH], ax
	call fillRect
	ret
`

// stage2Text draws strings by expanding glyphs into scanline buffers and
// reusing blitRow, so text needs no per-pixel bank logic.
const stage2Text = `
; drawText: ESI = zero-terminated string (physical), drawn at rectX/rectY
; with textColor on textBG. At most 64 characters are drawn. Preserves all.
drawText:
	pushad
	mov [strPtr], esi

	; Measure the string, capped at 64 characters.
	xor ecx, ecx
.len:
	cmp ecx, 64
	jae .lenDone
	mov eax, ecx
	add eax, [strPtr]
	mov al, [eax]
	cmp al, 0
	je .lenDone
	inc ecx
	jmp .len
.lenDone:
	mov [textLen], cx
	test cx, cx
	jz .done

	call rectGeometry
	mov [rowLinear], ebp
	mov byte [rowNum], 0

.rowLoop:
	; Expand one 8-pixel-high glyph row of every character into textBuf.
	mov edi, textBuf
	mov word [charIdx], 0
.charLoop:
	movzx ebx, word [charIdx]
	cmp bx, [textLen]
	jae .built
	mov esi, [strPtr]
	movzx eax, byte [esi+ebx]
	and eax, 0x7F
	shl eax, 3
	movzx edx, byte [rowNum]
	add eax, edx
	add eax, font8x8
	mov dl, [eax]
	mov cl, 8
.bit:
	mov al, [textBG]
	test dl, 0x80
	jz .store
	mov al, [textColor]
.store:
	mov [edi], al
	inc edi
	shl dl, 1
	dec cl
	jnz .bit
	inc word [charIdx]
	jmp .charLoop
.built:
	mov ebp, [rowLinear]
	movzx ecx, word [textLen]
	shl ecx, 3
	mov esi, textBuf
	call blitRow
	movzx eax, word [modePitch]
	add [rowLinear], eax
	inc byte [rowNum]
	cmp byte [rowNum], 8
	jb .rowLoop
.done:
	popad
	ret

; gfxPrint: draw ESI (zero-terminated) at the next text line, white on the
; current background, then advance the line cursor with wrapping.
gfxPrint:
	mov word [rectX], 8
	mov ax, [textY]
	mov [rectY], ax
	mov byte [textColor], 255
	mov al, [screenBG]
	mov [textBG], al
	call drawText
	add word [textY], 8
	mov ax, [screenH]
	sub ax, 8
	cmp [textY], ax
	jbe .ok
	mov word [textY], 8
.ok:
	ret
`

// stage2GUI draws buttons, manages the composited arrow cursor and performs
// hit-testing. Descriptors are generated in the data section:
//
//	image: dd srcPhysical, dw width, height, x, y        (12 bytes)
//	button: dw x, y, w, h, label, action                 (12 bytes)
//	        db face, pressed, border, text               (+4 = 16 bytes)
const stage2GUI = `
; drawButton: BX = button descriptor; btnPressedState selects the face.
drawButton:
	mov al, [bx+12]
	cmp byte [btnPressedState], 0
	je .face
	mov al, [bx+13]
.face:
	mov [fillColor], al
	mov [textBG], al
	mov ax, [bx]
	mov [rectX], ax
	mov ax, [bx+2]
	mov [rectY], ax
	mov ax, [bx+4]
	mov [rectW], ax
	mov ax, [bx+6]
	mov [rectH], ax
	call fillRect

	; One-pixel border: top, bottom, left, right. fillRect preserves BX.
	mov al, [bx+14]
	mov [fillColor], al
	mov word [rectH], 1
	call fillRect		    ; top, at rectX/rectY = x/y from the face
	mov ax, [bx+2]
	add ax, [bx+6]
	dec ax
	mov [rectY], ax
	call fillRect		    ; bottom
	mov ax, [bx]
	mov [rectX], ax
	mov ax, [bx+2]
	mov [rectY], ax
	mov word [rectW], 1
	mov ax, [bx+6]
	mov [rectH], ax
	call fillRect		    ; left
	mov ax, [bx]
	add ax, [bx+4]
	dec ax
	mov [rectX], ax
	call fillRect		    ; right

	; Center the label; long labels are left-aligned inside the button.
	movzx esi, word [bx+8]
	mov [strPtr], esi
	xor ecx, ecx
.len:
	mov eax, ecx
	add eax, [strPtr]
	mov al, [eax]
	cmp al, 0
	je .lenDone
	inc ecx
	cmp ecx, 64
	jb .len
.lenDone:
	shl ecx, 3		    ; label width in pixels
	mov ax, [bx+4]
	cmp ax, cx
	jae .fits
	mov cx, ax
.fits:
	sub ax, cx
	shr ax, 1
	add ax, [bx]
	mov [rectX], ax
	mov ax, [bx+6]
	sub ax, 8
	shr ax, 1
	add ax, [bx+2]
	mov [rectY], ax
	mov al, [bx+15]
	mov [textColor], al
	mov esi, [strPtr]
	call drawText
	ret

; drawImage: BX = image descriptor.
drawImage:
	mov ax, [bx+8]
	mov [rectX], ax
	mov ax, [bx+10]
	mov [rectY], ax
	mov ax, [bx+4]
	mov [rectW], ax
	mov ax, [bx+6]
	mov [rectH], ax
	mov esi, [bx]
	call blitBlock
	ret

; cursorPos: clamp the mouse position so the 8x8 cursor always fits on
; screen, storing the draw position in oldCurX/oldCurY and rectX/rectY.
cursorPos:
	mov ax, [mouseX]
	mov dx, [screenW]
	sub dx, 8
	cmp ax, dx
	jbe .x
	mov ax, dx
.x:
	mov [oldCurX], ax
	mov [rectX], ax
	mov ax, [mouseY]
	mov dx, [screenH]
	sub dx, 8
	cmp ax, dx
	jbe .y
	mov ax, dx
.y:
	mov [oldCurY], ax
	mov [rectY], ax
	mov word [rectW], 8
	mov word [rectH], 8
	ret

cursorHide:
	cmp byte [cursorDrawn], 0
	je .done
	pushad
	call cursorPosRestore
	mov esi, cursorBG
	call blitBlock
	mov byte [cursorDrawn], 0
	popad
.done:
	ret

; cursorPosRestore uses the position the cursor was last drawn at.
cursorPosRestore:
	mov ax, [oldCurX]
	mov [rectX], ax
	mov ax, [oldCurY]
	mov [rectY], ax
	mov word [rectW], 8
	mov word [rectH], 8
	ret

cursorShow:
	cmp byte [cursorDrawn], 0
	jne .done
	pushad
	call cursorPos
	; Save the pixels the cursor is about to cover.
	mov esi, cursorBG
	call readBlock
	; Composite the arrow over the saved background.
	xor edi, edi
.pix:
	mov ecx, edi
	and ecx, 7
	mov eax, 0x80
	shr eax, cl
	mov edx, edi
	shr edx, 3
	mov bl, [arrowFill+edx]
	mov bh, [arrowBorder+edx]
	test bh, al
	jnz .border
	test bl, al
	jnz .fill
	mov al, [cursorBG+edi]
	jmp .store
.border:
	xor al, al
	jmp .store
.fill:
	mov al, 255
.store:
	mov [cursorImg+edi], al
	inc edi
	cmp edi, 64
	jb .pix
	call cursorPosRestore
	mov esi, cursorImg
	call blitBlock
	mov byte [cursorDrawn], 1
	popad
.done:
	ret

; findButton: returns AX = index of the button under the mouse, or -1.
findButton:
	xor bx, bx
.next:
	cmp bx, [buttonCount]
	jae .none
	push bx
	shl bx, 4
	add bx, buttonTable
	mov ax, [mouseX]
	cmp ax, [bx]
	jl .no
	mov dx, [bx]
	add dx, [bx+4]
	cmp ax, dx
	jge .no
	mov ax, [mouseY]
	cmp ax, [bx+2]
	jl .no
	mov dx, [bx+2]
	add dx, [bx+6]
	cmp ax, dx
	jge .no
	pop bx
	mov ax, bx
	ret
.no:
	pop bx
	inc bx
	jmp .next
.none:
	mov ax, -1
	ret
`

// stage2Mouse is the PS/2 driver: i8042 init, IRQ12 handler and the event
// pump that turns packets into cursor movement and button clicks.
const stage2Mouse = `
mouseInit:
%if MOUSE
	cli
	mov word [0x74*4], mouseISR
	mov word [0x74*4+2], 0

	call waitWrite
	mov al, 0xA8		; enable the auxiliary (mouse) port
	out 0x64, al

	call waitWrite		; read controller configuration
	mov al, 0x20
	out 0x64, al
	call waitRead
	in al, 0x60
	or al, 0x02		; enable IRQ12
	and al, 0xDF		; enable the mouse clock
	mov bl, al
	call waitWrite
	mov al, 0x60
	out 0x64, al
	call waitWrite
	mov al, bl
	out 0x60, al

	mov al, 0xF4		; enable mouse data reporting
	call mouseWrite

	in al, 0xA1		; unmask IRQ12 on the slave PIC
	and al, 0xEF
	out 0xA1, al
	in al, 0x21		; unmask the cascade on the master PIC
	and al, 0xFB
	out 0x21, al
%endif
	ret

%if MOUSE
waitWrite:
	mov cx, 0xFFFF
.w:
	in al, 0x64
	test al, 0x02
	jz .done
	loop .w
.done:
	ret

waitRead:
	mov cx, 0xFFFF
.r:
	in al, 0x64
	test al, 0x01
	jnz .done
	loop .r
.done:
	ret

mouseWrite:		    ; AL = command byte for the mouse
	mov bl, al
	call waitWrite
	mov al, 0xD4
	out 0x64, al
	call waitWrite
	mov al, bl
	out 0x60, al
	call waitRead
	in al, 0x60		    ; ACK
	ret

mouseISR:
	pusha
	push ds
	xor ax, ax
	mov ds, ax
	in al, 0x60
	mov bh, 0
	mov bl, [pktIndex]
	cmp bl, 0
	jne .store
	cmp al, 0xFA                    ; a late command ACK is not movement
	je .eoi
	test al, 0x08		; resync: first packet byte has bit 3 set
	jz .eoi
.store:
	mov [pktBuf+bx], al
	inc bl
	mov [pktIndex], bl
	cmp bl, 3
	jb .eoi
	mov byte [pktIndex], 0

	mov bl, [pktBuf]
	and bl, 7
	mov [mouseBtns], bl

	; PS/2 deltas are signed NINE-bit values: the sign comes from the
	; packet header, not bit 7 of the movement byte.
	movzx ax, byte [pktBuf+1]
	test byte [pktBuf], 0x10
	jz .xDelta
	sub ax, 256
.xDelta:
	add [mouseX], ax
	jl .xZero
	mov dx, [screenW]
	dec dx
	cmp [mouseX], dx
	jle .doY
	mov [mouseX], dx
	jmp .doY
.xZero:
	mov word [mouseX], 0
.doY:
	movzx ax, byte [pktBuf+2]
	test byte [pktBuf], 0x20
	jz .yDelta
	sub ax, 256
.yDelta:
	neg ax                          ; PS/2 positive Y points upward
	add [mouseY], ax
	jl .yZero
	mov dx, [screenH]
	dec dx
	cmp [mouseY], dx
	jle .moved
	mov [mouseY], dx
	jmp .moved
.yZero:
	mov word [mouseY], 0
.moved:
	mov byte [evtPending], 1
.eoi:
	mov al, 0x20
	out 0xA0, al
	out 0x20, al
	pop ds
	popa
	iret

; mousePoll drains one pending event: move the cursor, then apply button
; press/release logic. A click is a release inside the pressed button.
mousePoll:
	cmp byte [evtPending], 0
	jne .event
	ret
.event:
	mov byte [evtPending], 0
	call cursorHide

	mov al, [mouseBtns]
	and al, 1
	mov bl, al		    ; current left state
	mov dl, [prevLeft]
	mov [prevLeft], bl
	test bl, bl
	jnz .pressed

	test dl, dl
	jz .done		    ; no release edge
	call findButton		    ; released: fire only inside the pressed button
	cmp ax, [activeBtn]
	jne .release
	cmp ax, -1
	je .release
	mov al, 'C'
	call dbg
	mov bx, [activeBtn]
	shl bx, 4
	add bx, buttonTable
		mov bx, [bx+10]		    ; action entry point
	call bx
	mov al, 'A'
	call dbg
.release:
	mov word [activeBtn], -1
	call drawButtons	    ; restore any pressed faces
	jmp .done
.pressed:
	test dl, dl
	jnz .done		    ; still held
	call findButton
	mov [activeBtn], ax
	cmp ax, -1
	je .done
	mov bx, ax
	shl bx, 4
	add bx, buttonTable
	mov byte [btnPressedState], 1
	call drawButton
	mov byte [btnPressedState], 0
.done:
	call cursorShow
	ret

prevLeft: db 0
%endif
`

// stage2Variables is the fixed data area; variable-size data follows it.
const stage2Variables = `
align 4
bankSize:	dd 0x10000
rowLinear:	dd 0
strPtr:		dd 0
modePitch:	dw 0
screenW:	dw 0
screenH:	dw 0
rectX:		dw 0
rectY:		dw 0
rectW:		dw 0
rectH:		dw 0
textLen:	dw 0
charIdx:	dw 0
mouseX:		dw 0
mouseY:		dw 0
activeBtn:	dw -1
textY:		dw 8
curBank:	dw -1
oldCurX:	dw 0
oldCurY:	dw 0
isVBE:		db 0
screenBG:	db 0
fillColor:	db 0
textColor:	db 0
textBG:		db 0
btnPressedState: db 0
cursorDrawn:	db 0
pktIndex:	db 0
pktBuf:		db 0, 0, 0
mouseBtns:	db 0
evtPending:	db 0
rowNum:		db 0
vbeInfo:	times 256 db 0
cursorBG:	times 64 db 0
cursorImg:	times 64 db 0
textBuf:	times 512 db 0

; Right-pointing arrow: black outline, white fill, transparent elsewhere.
arrowFill:	db 0x00, 0x00, 0x40, 0x60, 0x70, 0x78, 0x7C, 0x00
arrowBorder:	db 0x80, 0xC0, 0xA0, 0x90, 0x88, 0x84, 0x82, 0xFF
`

// buildMultiStage holds the per-bootloader generated code and data.
func (b *Bootloader) stage2Source() string {
	var out strings.Builder

	mode := 13
	if b.videoMode == Mode640x480x256 {
		mode = 0x101
	}
	mouse := 0
	if b.mouseEnabled {
		mouse = 1
	}
	defines := fmt.Sprintf("%%define VIDEO_MODE %d\n%%define MOUSE %d\n", mode, mouse)
	out.WriteString(defines)
	out.WriteString(stage2Header)
	out.WriteString(stage2Framebuffer)
	out.WriteString(stage2Text)
	out.WriteString(stage2GUI)
	out.WriteString(stage2Mouse)
	out.WriteString(b.generatedRoutines())
	out.WriteString(stage2Variables)
	out.WriteString(b.generatedData())
	return out.String()
}

// generatedRoutines emits the initial draw calls, button painting loop and
// one code block per button action.
func (b *Bootloader) generatedRoutines() string {
	var out strings.Builder

	out.WriteString("\ndrawImages:\n")
	for i := range b.images {
		fmt.Fprintf(&out, "\tmov bx, imgDesc%d\n\tcall drawImage\n", i)
	}
	out.WriteString("\tret\n")

	out.WriteString("\ndrawButtons:\n\tmov byte [btnPressedState], 0\n")
	for i := range b.buttons {
		fmt.Fprintf(&out, "\tmov bx, btnDesc%d\n\tcall drawButton\n", i)
	}
	out.WriteString("\tret\n")

	for i, btn := range b.buttons {
		fmt.Fprintf(&out, "\nact%d:\n", i)
		switch a := btn.OnClick; a.Kind {
		case ActionPrint:
			fmt.Fprintf(&out, "\tmov esi, actMsg%d\n\tcall gfxPrint\n\tret\n", i)
		case ActionShowImage:
			fmt.Fprintf(&out, "\tmov bx, imgDesc%d\n\tcall drawImage\n\tret\n", a.ImageID)
		case ActionFillScreen:
			// Background change: repaint the UI so buttons stay usable.
			fmt.Fprintf(&out, "\tmov al, %d\n\tcall fillScreen\n\tcall drawButtons\n\tret\n", a.Color)
		case ActionHalt:
			out.WriteString("\tcli\n.halt:\n\thlt\n\tjmp .halt\n")
		case ActionReboot:
			out.WriteString("\tjmp 0xFFFF:0x0000\n")
		}
	}
	return out.String()
}

// generatedData emits lookup tables, strings, the palette/font and image
// payloads (incbin'd so NASM resolves their physical addresses itself).
func (b *Bootloader) generatedData() string {
	var out strings.Builder

	fmt.Fprintf(&out, "\nbuttonCount: dw %d\n", len(b.buttons))
	out.WriteString("buttonTable:\n")
	for i, btn := range b.buttons {
		fmt.Fprintf(&out, "btnDesc%d:\n", i)
		fmt.Fprintf(&out, "\tdw %d, %d, %d, %d, btnLabel%d, act%d\n",
			btn.X, btn.Y, btn.W, btn.H, i, i)
		fmt.Fprintf(&out, "\tdb %d, %d, %d, %d\n",
			btn.faceColor(), btn.pressColor(), btn.borderColor(), btn.textColor())
	}

	for i, btn := range b.buttons {
		fmt.Fprintf(&out, "btnLabel%d: db %s\n", i, asmString(btn.Label))
		if btn.OnClick.Kind == ActionPrint {
			fmt.Fprintf(&out, "actMsg%d: db %s\n", i, asmString(btn.OnClick.Message))
		}
	}

	for i, img := range b.images {
		fmt.Fprintf(&out, "align 4\nimgDesc%d: dd imgData%d\n\tdw %d, %d, %d, %d\n",
			i, i, img.Width, img.Height, img.X, img.Y)
	}

	out.WriteString("\npalette:\n")
	for _, line := range dbLines(paletteData(), false) {
		out.WriteString(line + "\n")
	}
	out.WriteString("font8x8:\n")
	for _, line := range dbLines(fontData(), true) {
		out.WriteString(line + "\n")
	}
	out.WriteString("\n%if ($-$$) > 0x8000\n%error Stage2 code and tables exceed the 64KB segment\n%endif\n")

	for i := range b.images {
		fmt.Fprintf(&out, "\nimgData%d:\n\tincbin \"%s_img%d.bin\"\n", i, b.Name, i)
	}
	return out.String()
}

// createMultiStage writes stage 1/2 sources, image blobs and the build script.
func (b *Bootloader) createMultiStage() error {
	files := map[string]string{
		b.Name + "_stage1.asm": stage1Source,
		b.Name + "_stage2.asm": b.stage2Source(),
		b.Name + "_build.sh":   b.buildScript(),
	}
	for name, content := range files {
		if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
			return fmt.Errorf("gootloader: writing %s: %w", name, err)
		}
	}
	for i, img := range b.images {
		name := fmt.Sprintf("%s_img%d.bin", b.Name, i)
		if err := os.WriteFile(name, img.Pixels, 0o644); err != nil {
			return fmt.Errorf("gootloader: writing %s: %w", name, err)
		}
	}
	return nil
}

// buildScript renders the two-pass build: stage 2 first so its size determines
// PAYLOAD_SECTORS for stage 1, then both concatenated into a floppy image.
func (b *Bootloader) buildScript() string {
	return fmt.Sprintf(`#!/bin/sh
# Generated by gootloader. Builds %[1]s.img, a 1.44MB bootable floppy image.
set -eu
cd "$(dirname "$0")"

nasm -f bin "%[1]s_stage2.asm" -o "%[1]s_stage2.bin"
SIZE=$(wc -c < "%[1]s_stage2.bin" | tr -d ' ')
if [ "$SIZE" -gt 606208 ]; then
    echo "Stage 2 exceeds the conventional-memory limit" >&2
    exit 1
fi
SECTORS=$(( (SIZE + 511) / 512 ))
nasm -f bin -DPAYLOAD_SECTORS="$SECTORS" "%[1]s_stage1.asm" -o "%[1]s_stage1.bin"

cat "%[1]s_stage1.bin" "%[1]s_stage2.bin" > "%[1]s.img"
# Pad to standard floppy geometry without truncating earlier content.
dd if=/dev/zero of="%[1]s.img" bs=1 seek=1474559 count=1 2>/dev/null

echo "Built %[1]s.img (payload: $SIZE bytes, $SECTORS sectors)"
echo "Boot: qemu-system-i386 -vga std -fda %[1]s.img"
`, b.Name)
}
