bits 16
org 0x7C00

start:
cli
xor ax, ax
mov ds, ax
mov ss, ax
mov sp, 0x7C00
cld
sti
mov si, msg0
mov ah, 0x0E
xor bx, bx
.loop0:
lodsb
or al, al
jz .done0
int 0x10
jmp .loop0
.done0:
mov si, msg1
mov ah, 0x0E
xor bx, bx
.loop1:
lodsb
or al, al
jz .done1
int 0x10
jmp .loop1
.done1:
halt:
jmp halt
msg0: db "Hello BIOS my name is Mohammad Hosein Balkhani create of Gootloader.", 0
msg1: db "Hello BIOS my name is Mohammad Hosein Balkhani create of Gootloader2.", 0
times 510 - ($ - $$) db 0
dw 0xAA55
