# Gootloader: trace-by-trace walkthrough

This guide follows a bootloader from a Go program to a running BIOS GUI,
then follows a mouse click back through the generated assembly. Diagrams use
Mermaid, which GitHub renders directly. Symbol names refer to the current
implementation; generated file names use `Name: "gui"`.

## 1. The three execution environments

The most important boundary is **when the Go code runs**:

| Environment | Runs | Produces or changes |
| --- | --- | --- |
| Build host: Go | your example and the gootloader library | NASM sources, image bytes, build script |
| Build host: NASM and shell | the generated build script | machine code and a floppy image |
| BIOS machine or QEMU guest | generated x86 assembly | graphics, mouse state and click actions |

No Go runtime, PNG decoder, filesystem or Go callback is embedded in the
guest. The host converts those inputs into bytes and assembly beforehand.

```mermaid
flowchart LR
    subgraph Host[Build host]
        Config[Go configuration] --> Create[Create and Validate]
        Picture[PNG / JPEG / GIF] --> Convert[Resize and quantize]
        Convert --> Pixels[Palette-indexed bytes]
        Pixels --> Create
        Create --> Sources[NASM sources and image blobs]
        Create --> Script[Build script]
        Sources --> NASM[NASM]
        Script --> NASM
        NASM --> Disk[Bootable floppy image]
    end
    subgraph Guest[BIOS guest]
        Disk --> BIOS[BIOS loads stage 1]
        BIOS --> Loader[Stage 1 loads stage 2]
        Loader --> GUI[Graphics and event loop]
        Mouse[PS/2 mouse] --> GUI
    end
```

## 2. Trace A: declaring a graphical bootloader

Start with [examples/gui/main.go](../examples/gui/main.go). Its API calls
build a description; they do not immediately execute guest instructions.

| Step | Call | Host-side effect |
| --- | --- | --- |
| A1 | `Bootloader{Name: "gui"}` | sets the output filename prefix |
| A2 | `Graphics(Mode640x480x256)` | records the requested video mode |
| A3 | `Image("logo.png", 16, 16)` | immediately decodes/converts the image; returns its index |
| A4 | `Button(Button{..., OnClick: ShowImage(logo)})` | stores geometry and an action; enables the mouse |
| A5 | `Create()` | validates the configuration and writes generated files |

In [gootloader.go](../gootloader.go), `Graphics`, `Mouse`, `Button` and
`Print` update the `Bootloader` state. `Image` performs its work immediately
in [image.go](../image.go), so check its returned error separately from
`Create`'s error.

`ShowImage`, `PrintAction`, `FillScreen`, `Halt` and `Reboot` construct
`Action` values in [actions.go](../actions.go). For example,
`FillScreen(RGB(255, 0, 0))` records a palette index, not a Go function to call.

### Image conversion, pixel by pixel

1. `Image` requires a graphics mode and opens the input file.
2. `image.Decode` uses the registered PNG, JPEG or GIF decoder.
   GIF input becomes a static image, not an animation player.
3. The origin must lie inside the selected screen.
4. `scaleToFit` shrinks the image to the available width/height using nearest
   neighbors. It preserves aspect ratio subject to integer rounding and
   keeps both dimensions at least one pixel.
5. `quantize` composites transparency over opaque black.
6. `draw.FloydSteinberg.Draw` converts RGB pixels to the shared palette:
   216 RGB-cube colors plus 40 gray levels.
7. The stored `Pixels` array has one byte per pixel, in row-major order:
   `Pixels[y*Width+x]`.
8. `Create` writes those bytes to `gui_img0.bin`. NASM later embeds them using
   `incbin`; the guest never opens the original image file.

All images share the palette defined by [palette.go](../palette.go).
`RGB` selects the nearest palette index for UI colors. At boot,
`paletteData` from [asm.go](../asm.go) supplies six-bit RGB values to the
VGA DAC, so scanout colors can differ slightly from the original RGB values.

## 3. Trace B: validation and code generation

`Create` first calls `Validate` in [gootloader.go](../gootloader.go).

- Names must be safe filename prefixes: ASCII letters, digits, underscores
  and hyphens, without a leading hyphen or path separators.
- Graphics requires 16-bit real mode and the normal `0x7C00` boot address.
- Images, button rectangles, labels and action references must fit their
  screen/resource constraints.
- Graphics labels/action text must be printable ASCII and fit their drawing
  area. Text-mode `Print` and raw `Instructions` cannot be mixed with graphics.

Without `Graphics`, `Create` uses the single-sector path described in
[Trace H](#10-trace-h-the-single-sector-text-path). With `Graphics`, it calls
`createMultiStage` in [stage2.go](../stage2.go):

| Generated file | Origin |
| --- | --- |
| `gui_stage1.asm` | `stage1Source` in [stage1.go](../stage1.go) |
| `gui_stage2.asm` | `stage2Source`, combining engine code and generated routines/data |
| `gui_imgN.bin` | each converted image's palette-indexed pixels |
| `gui_build.sh` | `buildScript`, the two-pass NASM build |

`generatedRoutines` emits initial image/button drawing calls and one `actN`
assembly routine per button. `generatedData` emits descriptors, strings, the
palette, bitmap font and embedded images. NASM resolves labels to addresses.

### How a button becomes bytes

Each button descriptor occupies 16 bytes:

```text
Offset   Size   Value
  +0      2     x
  +2      2     y
  +4      2     width
  +6      2     height
  +8      2     label address (btnLabelN)
 +10      2     action address (actN)
 +12      1     face color
 +13      1     pressed color
 +14      1     border color
 +15      1     text color
```

This layout explains two later operations: `drawButton` reads the label
pointer at `+8`, while click dispatch reads the action pointer at `+10`.
Button index `N` locates its descriptor at `buttonTable + N*16`.

## 4. Trace C: assembly and disk layout

Run from the repository root:

```bash
go run ./examples/gui
sh gui_build.sh
qemu-system-i386 -vga std -fda gui.img
```

The shell script runs these steps in order:

1. Assemble `gui_stage2.asm` first. Its `incbin` directives include the image
   payloads in `gui_stage2.bin`.
2. Check that the assembled stage 2 is at most `606208` bytes (592 KiB).
3. Compute `SECTORS = (SIZE + 511) / 512`, rounding up to whole sectors.
4. Assemble stage 1 with `-DPAYLOAD_SECTORS="$SECTORS"`.
5. Concatenate the 512-byte stage 1 and stage 2.
6. Extend the image to `1474560` bytes: standard 1.44 MB floppy geometry.

```text
gui.img
byte offset 0             512                            1474560
            +--------------+--------------------+-----------+
            | stage 1      | stage 2 + images   | zero pad  |
            +--------------+--------------------+-----------+
CHS         0/0/1          0/0/2 ...

stage 1 bytes 510..511 = 55 AA (little-endian word 0xAA55)
```

The sector count must come from the assembled payload, not the text length
of an `.asm` file. Stage 1's default of one sector only makes the source
independently assemblable; use the generated script to build a complete GUI.

### Generated artifacts versus project sources

The `gui_stage1.asm`, `gui_stage2.asm`, `gui_img0.bin` and `gui_build.sh`
files come from running the GUI example. Its build adds `gui_stage1.bin`,
`gui_stage2.bin` and `gui.img`. All seven are disposable outputs, ignored by
Git; their absence from a clean checkout is expected. Rerun Trace C to
regenerate them. The README includes an explicit cleanup command.

Likewise, the hello-world example generates `MyFirstBootloader.asm` and
`boot.bin`. In contrast, the root `myBootloader.asm` is a deliberately
checked-in regression sample used by `TestSampleAssembles`. The `legacy/`
files are preserved historical prototypes, not generated outputs. Neither
the sample nor the legacy sources are removed by the cleanup command.

## 5. Trace D: BIOS to stage 2

The BIOS loads the first sector at physical `0x7C00` and transfers control.
`org` tells NASM which addresses to encode; it does not load or relocate code.

The `start` and `readLoop` labels in [stage1.go](../stage1.go) implement:

1. Disable interrupts while initializing the stack and zero-based data
   segments; set `SP=0x7C00`, clear the direction flag, then enable interrupts.
2. Save the BIOS boot-drive number from `DL`.
3. Set destination `bufPtr=0x8000`, sector count `remaining=PAYLOAD_SECTORS`
   and initial CHS position cylinder 0, head 0, sector 2.
4. Choose the next read size:

   ```text
   min(remaining sectors,
       19 - current sector,
       (65536 - (bufPtr mod 65536)) / 512)
   ```

5. Convert the destination to `ES:BX`, then issue BIOS `int 0x13`, `AH=0x02`.
   This loader assumes the generated floppy's 18 sectors/track and two heads.
6. On failure, reset the controller and retry, up to three attempts per chunk.
7. On success, advance the buffer by `chunk*512`, subtract the sector count
   and advance sector/head/cylinder. Repeat until all payload sectors are read.
8. Emit `L` to port `0xE9`, restore `DL`, and far-jump to `0:0x8000`.

For example, the first read loads up to 17 sectors: CHS sectors 2 through 18.
It advances the destination from `0x8000` to `0xA200`, then continues on head 1.
When a read would cross a physical 64 KiB boundary, the chunk is shortened.

### Physical memory layout

```text
0x00000   BIOS interrupt vector table and firmware data
   ...
0x07C00   boot sector; stack starts here and grows downward
0x07E00   end of the 512-byte boot sector
0x08000   stage 2 entry, code, descriptors, palette, font
0x10000   code/tables must not extend beyond this boundary;
          embedded image data can extend beyond it
   ...
0x9C000   conservative upper bound for the loaded stage-2 payload
   ...
0xA0000   VGA/VBE framebuffer window, not payload storage
```

NASM checks the code/table boundary before image blobs. The shell script
checks total payload size. These are separate from Go's preliminary size
estimate; raw assembly size is only known after assembly.

## 6. Trace E: graphics initialization and drawing

At `entry` in [stage2.go](../stage2.go):

```mermaid
flowchart TD
    Entry[entry: initialize segments and stack] --> B[Emit B]
    B --> Video[videoInit: select mode and load palette]
    Video --> G[Emit G]
    G --> Images[drawImages]
    Images --> I[Emit I]
    I --> Buttons[drawButtons]
    Buttons --> Mouse[mouseInit]
    Mouse --> M[Emit M]
    M --> Cursor[If enabled: center and draw cursor]
    Cursor --> Loop[Enable interrupts; enter hlt / mousePoll loop]
```

- **320×200**: `int 0x10`, mode `0x13`; pitch is 320 bytes.
- **640×480**: query VBE mode `0x101` with `0x4F01`, read pitch, dimensions
  and bank granularity, then select it with `0x4F02`.
- Both paths load 256 RGB triplets through ports `0x3C8`/`0x3C9`, then clear
  the screen to black.

`drawImages` calls `drawImage` for each image descriptor. `drawImage` sets
`rectX/Y/W/H` and the source pointer; `blitBlock` handles rows. The row's
logical framebuffer address is `y*pitch+x`.

All drawing shares the same primitives:

| Operation | Implementation |
| --- | --- |
| Solid rectangles | `fillRect` → `fillRow` |
| Images or cursor pixels | `blitBlock` → `blitRow` → `copyPixels` |
| Cursor background capture | `readBlock` → `readRow` |
| Bitmap text | `drawText` expands glyph rows → `blitRow` |

`setBank` maps a logical framebuffer offset into the VGA window. In VBE mode,
it selects window A through `int 0x10 AX=0x4F05` as needed. Row primitives
split operations at the 64 KiB window boundary.

Large image pointers also need valid **source** addressing. `copyPixels`
converts a physical pointer `p` into `DS=p>>4`, offset `p&15`, copies the row,
then restores `DS`. For example, `0x12345` becomes `0x1234:0x0005`.
A row is at most 640 bytes, keeping the source access inside a real-mode
segment. Merely using a 32-bit register would not remove segment limits.

The public-domain font in [font.go](../font.go) stores eight bytes per glyph.
`fontData` reverses the bit order for the renderer. `drawText` expands each
glyph row into foreground/background pixels; no BIOS text service is needed
for graphical labels.

## 7. Trace F: a mouse packet reaches the event loop

`mouseInit` hooks interrupt vector `0x74` for IRQ12, enables the i8042
auxiliary port and mouse clock, requests data reporting with command `0xF4`,
and unmasks IRQ12 plus the master PIC cascade.

```mermaid
sequenceDiagram
    participant Mouse as PS/2 mouse
    participant ISR as mouseISR / IRQ12
    participant State as Shared mouse state
    participant Main as Main loop
    Mouse->>ISR: Byte available at port 0x60
    ISR->>ISR: Filter late ACK; synchronize packet header
    ISR->>ISR: Collect three bytes
    ISR->>State: Update position, buttons, evtPending
    ISR->>Mouse: PIC end-of-interrupt; return
    Main->>State: mousePoll checks pending state
    Main->>Main: Hide cursor; process button transition
    Main->>Main: Draw updated cursor
```

The first packet byte carries button bits and the X/Y signs. The handler
ignores a late `0xFA` acknowledgment at a packet boundary and uses header
bit 3 to synchronize. X/Y movement bytes are decoded using the header's sign
bits, not by treating each byte as a signed eight-bit integer. PS/2 positive
Y points upward, so Y is negated for screen coordinates.

The handler clamps the pointer to the screen, sets `evtPending`, acknowledges
both PICs, and returns with `iret`. It does not draw or execute actions.
`mousePoll` performs that work outside the interrupt handler.

This is a small latest-state event mechanism, **not an unbounded event queue**.
Hardware timing and very rapid transitions remain considerations; QEMU tests
exercise ordinary movement, press/release and outside-release behavior.

### Why the cursor does not leave trails

`cursorHide` restores the saved 8×8 background at the old draw position.
`cursorShow` saves the new background, composites the black/white arrow over
it, and blits the result. Near screen edges, its draw position is clamped so
the full 8×8 block remains inside the framebuffer.

## 8. Trace G: clicking a button invokes assembly

Consider the demo's **Blue screen** button:

1. A left-button press reaches `mousePoll`.
2. `findButton` scans rectangles using the current pointer position.
3. The matching index becomes `activeBtn`; `drawButton` paints its pressed
   face. Holding the button does not repeatedly invoke the action.
4. On a left-button release, `findButton` runs again.
5. The action fires only if the released-over index equals `activeBtn` and
   is not `-1`. Releasing elsewhere cancels it.
6. Dispatch emits `C`, obtains the action pointer from descriptor offset
   `+10`, and executes `call bx`.
7. The generated `actN` loads the chosen palette color, calls `fillScreen`
   and repaints the buttons.
8. After the action returns, dispatch emits `A`, clears `activeBtn`, restores
   normal button faces and draws the cursor again.

```mermaid
flowchart TD
    Press[Left press] --> Hit[Find button under pointer]
    Hit --> Active[Remember activeBtn and paint pressed face]
    Active --> Release[Left release]
    Release --> Same{Same button under pointer?}
    Same -->|No| Cancel[Clear pressed state without action]
    Same -->|Yes| Call[Emit C; call generated actN]
    Call --> Return{Does action return?}
    Return -->|Yes| Done[Emit A; repaint buttons and cursor]
    Return -->|No| Stop[Halt or jump to BIOS reset vector]
```

Other generated action traces:

| Action | Assembly route |
| --- | --- |
| `PrintAction(text)` | `actN` → `gfxPrint` → `drawText`; advance/wrap the text line |
| `ShowImage(id)` | `actN` → `drawImage` → `blitBlock` |
| `FillScreen(color)` | `actN` → `fillScreen` → `fillRect`; repaint buttons |
| `Halt()` | disable interrupts, then remain in a `hlt` loop |
| `Reboot()` | far-jump to `0xFFFF:0x0000`, the BIOS reset vector |

`Halt` and `Reboot` do not return normally, so they do not emit the post-action
`A` marker. This API is not a retained scene graph: clearing the screen removes
images until redrawn, and buttons are repainted after returning click actions.

## 9. Observing and testing the trace

Capture debug-port output while booting headlessly:

```bash
qemu-system-i386 -vga std -display none -fda gui.img \
  -debugcon file:boot.log -global isa-debugcon.iobase=0xe9
```

Stop QEMU from another terminal or use the automated tests below.

| Marker | Checkpoint |
| --- | --- |
| `L` | stage 1 finished reading stage 2 |
| `B` | stage 2 entered |
| `G` | video initialization returned |
| `I` | initial image drawing returned |
| `M` | mouse initialization routine returned, including when mouse is disabled |
| `C` | a click matched its pressed button |
| `A` | the click action returned |
| `D` | disk loading exhausted retries |
| `E` | VBE query or mode selection failed |

A normal graphical boot emits `LBGIM`; a returning click adds `CA`.
These markers show control-flow checkpoints, not a physical-hardware
certification. For example, `M` is not an independent mouse-device health test.

Run the test layers:

```bash
go test ./... -count=1
go test -run TestQEMU -v -count=1
go test -race ./... -count=3
```

- [gootloader_test.go](../gootloader_test.go): text generation, defaults,
  validation, escaping, repeatability, assembly size/signature checks.
- [multistage_test.go](../multistage_test.go): image conversion, transparency,
  scaling, safe names, graphics validation and two-stage NASM builds.
- [qemu_test.go](../qemu_test.go): boot actual images, assert pixels across
  banks, check text glyphs, inject clicks, cancel outside releases, restore
  images and verify both text-mode messages execute.

The QEMU harness uses a short Unix socket path and QMP JSON messages.
`human-monitor-command` carries `screendump`, `mouse_move` and `mouse_button`
commands without relying on terminal prompt/echo parsing. Screenshots are
decoded from PPM; VGA mode 13h's doubled 640×400 scanout is normalized to its
320×200 logical coordinates. Color checks allow the VGA DAC's six-bit precision.

Pure Go tests do not need NASM or QEMU. Assembly-dependent tests skip when
NASM is absent, and guest runtime tests also skip when QEMU is absent.
Physical hardware has not been verified.

## 10. Trace H: the single-sector text path

[examples/helloworld/main.go](../examples/helloworld/main.go) omits `Graphics`:

```text
Print("FIRST ") → append message
Print("SECOND") → append message
Create() → Validate() → source() → write <Name>.asm
NASM → one 512-byte boot sector
BIOS → startup → print loop 0 → print loop 1 → final spin loop
```

`source` initializes the stack and data segment and clears the direction
flag. For each message, it loads `SI` with a unique string address, selects
BIOS teletype output (`AH=0x0E`, page 0), and prints bytes through `int 0x10`.
The zero terminator jumps to that message's `.doneN`, allowing the next
message to execute instead of stopping after the first.

Strings follow the final spin loop, then padding and the `55 AA` signature.
`asmString` emits quotes/control bytes as numeric operands where necessary,
preventing a message newline or quote from becoming assembly syntax.
Repeated `Create` calls do not append more headers or mutate the instruction
list. Raw instructions are allowed on this text path, but NASM remains the
final authority on their assembled size.

BIOS starts in 16-bit real mode. `ModeBit: 32` only changes the NASM encoding;
it is not a protected-mode transition and is not a standalone 32-bit boot path.

For capabilities beyond this implementation—filesystems, kernel loading,
protected/long mode and UEFI—see [CAPABILITIES.md](CAPABILITIES.md).
