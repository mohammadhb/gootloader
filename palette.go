package gootloader

// The bootloader graphics use one fixed 256-color palette shared by every
// image and drawing operation: a 6x6x6 color cube (indices 0-215) followed by
// 40 gray levels (216-255). A fixed palette means images never conflict over
// hardware palette state and one palette load at startup covers everything.
const (
	paletteGrays = 40
	paletteSize  = 216 + paletteGrays
)

// paletteEntry returns the 8-bit RGB value of a palette index.
func paletteEntry(index uint8) (r, g, b uint8) {
	if i := int(index); i < 216 {
		level := [6]uint8{0, 51, 102, 153, 204, 255}
		return level[i/36], level[i/6%6], level[i%6]
	}
	gray := uint8((int(index) - 216) * 255 / (paletteGrays - 1))
	return gray, gray, gray
}

// colorDistance is the squared RGB distance between two colors.
func colorDistance(r1, g1, b1, r2, g2, b2 int) int {
	dr, dg, db := r1-r2, g1-g2, b1-b2
	return dr*dr + dg*dg + db*db
}

// nearestColor returns the palette index closest to an RGB color.
func nearestColor(r, g, b int) uint8 {
	best, bestDist := 0, int(^uint(0)>>1)
	for i := 0; i < paletteSize; i++ {
		pr, pg, pb := paletteEntry(uint8(i))
		if d := colorDistance(int(pr), int(pg), int(pb), r, g, b); d < bestDist {
			best, bestDist = i, d
		}
	}
	return uint8(best)
}

// RGB maps an RGB color to the nearest palette index for use with
// FillScreen, Button colors and other drawing APIs.
func RGB(r, g, b uint8) uint8 {
	return nearestColor(int(r), int(g), int(b))
}
