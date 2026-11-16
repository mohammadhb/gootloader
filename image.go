package gootloader

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif" // decoders registered for Bootloader.Image
	_ "image/jpeg"
	_ "image/png"
	"os"
)

// imageResource is one image registered with Bootloader.Image: its on-screen
// position and the pixel data (one palette index per pixel) that stage 2 blits.
type imageResource struct {
	X, Y          int
	Width, Height int
	Pixels        []uint8
}

// Image registers a PNG, JPEG or GIF picture to be drawn at (x, y) once the
// graphics mode starts. The file is read and converted at build time: it is
// scaled down to fit the video mode and quantized (Floyd-Steinberg dithered)
// onto the shared 256-color palette. It returns the image index, which can be
// passed to ShowImage to redraw the picture from a button action.
func (b *Bootloader) Image(path string, x, y int) (int, error) {
	if b.videoMode == 0 {
		return 0, fmt.Errorf("gootloader: Image requires Graphics() to be set first")
	}
	width, height := b.videoMode.Dimensions()
	file, err := os.Open(path)
	if err != nil {
		return 0, fmt.Errorf("gootloader: %w", err)
	}
	defer file.Close()

	src, _, err := image.Decode(file)
	if err != nil {
		return 0, fmt.Errorf("gootloader: decoding %s: %w", path, err)
	}
	if x < 0 || y < 0 || x >= width || y >= height {
		return 0, fmt.Errorf("gootloader: image origin (%d, %d) is outside the %dx%d screen", x, y, width, height)
	}
	src = scaleToFit(src, width-x, height-y)

	res := imageResource{
		X: x, Y: y,
		Width:  src.Bounds().Dx(),
		Height: src.Bounds().Dy(),
	}
	res.Pixels = quantize(src)
	b.images = append(b.images, res)
	return len(b.images) - 1, nil
}

// scaleToFit shrinks src (nearest neighbor) until it fits inside maxW x maxH,
// preserving aspect ratio. Images that already fit are returned untouched.
func scaleToFit(src image.Image, maxW, maxH int) image.Image {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if w <= maxW && h <= maxH {
		return src
	}
	// newW/maxW == newH/maxH, computed in integer arithmetic. Clamp to at
	// least one pixel: a zero dimension would make the assembly row loop
	// (which decrements before testing) wrap around to 65536 iterations.
	newW, newH := maxW, h*maxW/w
	if newH > maxH {
		newH, newW = maxH, w*maxH/h
	}
	newW, newH = max(1, newW), max(1, newH)
	dst := image.NewRGBA(image.Rect(0, 0, newW, newH))
	for y := 0; y < newH; y++ {
		for x := 0; x < newW; x++ {
			dst.Set(x, y, src.At(src.Bounds().Min.X+x*w/newW, src.Bounds().Min.Y+y*h/newH))
		}
	}
	return dst
}

// quantize converts src to palette indices using Floyd-Steinberg dithering.
// Transparent pixels are composited over black (the startup screen color).
func quantize(src image.Image) []uint8 {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	bounds := image.Rect(0, 0, w, h)
	opaque := image.NewRGBA(bounds)
	draw.Draw(opaque, bounds, image.Black, image.Point{}, draw.Src)
	draw.Draw(opaque, bounds, src, src.Bounds().Min, draw.Over)
	palette := make(color.Palette, paletteSize)
	for i := range palette {
		r, g, b := paletteEntry(uint8(i))
		palette[i] = color.RGBA{R: r, G: g, B: b, A: 255}
	}
	indexed := image.NewPaletted(bounds, palette)
	draw.FloydSteinberg.Draw(indexed, bounds, opaque, image.Point{})
	return indexed.Pix
}
