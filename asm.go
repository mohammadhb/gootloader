package gootloader

import (
	"fmt"
	"math/bits"
	"strconv"
	"strings"
)

// dbLines renders bytes as NASM db directive lines, 16 values per line.
// hex selects hexadecimal output (true) or decimal (false).
func dbLines(data []byte, hex bool) []string {
	lines := make([]string, 0, (len(data)+15)/16)
	for start := 0; start < len(data); start += 16 {
		end := min(start+16, len(data))
		var line strings.Builder
		line.WriteString("db ")
		for i, v := range data[start:end] {
			if i > 0 {
				line.WriteByte(',')
			}
			if hex {
				fmt.Fprintf(&line, "0x%02X", v)
			} else {
				line.WriteString(strconv.Itoa(int(v)))
			}
		}
		lines = append(lines, line.String())
	}
	return lines
}

// paletteData is the palette as 6-bit VGA DAC triplets (r, g, b per index).
func paletteData() []byte {
	data := make([]byte, 0, paletteSize*3)
	for i := 0; i < paletteSize; i++ {
		r, g, b := paletteEntry(uint8(i))
		data = append(data, r>>2, g>>2, b>>2)
	}
	return data
}

// fontData flattens the 8x8 font into one byte stream: glyph N's rows are at
// offset N*8, bit 7 of each row is the leftmost pixel.
func fontData() []byte {
	data := make([]byte, 0, len(font8x8)*8)
	for _, glyph := range font8x8 {
		for _, row := range glyph {
			// font8x8 stores the leftmost pixel in bit 0; the renderer
			// consumes it from bit 7.
			data = append(data, bits.Reverse8(row))
		}
	}
	return data
}
