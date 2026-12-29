// Package photo turns an uploaded picture into the one form the service keeps.
package photo

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	_ "image/png" // registers the PNG decoder
	"io"

	"perseus/internal/model"
)

const (
	// maxSide bounds the decoded size. A small file can declare enormous
	// dimensions, and decoding costs four bytes a pixel. The app sends at most
	// 1024 a side.
	maxSide = 2048
	quality = 88
)

// Normalize decodes a JPEG or PNG and encodes it again as a plain JPEG.
//
// Encoding again is what makes the photo safe to hand to other drivers: a phone
// writes the GPS position of the shot into the file, and none of that metadata
// survives. The one piece that matters, which way up the picture is, is applied
// to the pixels first.
func Normalize(data []byte) ([]byte, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("photo must be a JPEG or PNG: %w", model.ErrBadRequest)
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxSide || cfg.Height > maxSide {
		return nil, fmt.Errorf("photo must be at most %d pixels a side: %w", maxSide, model.ErrBadRequest)
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("photo could not be read: %w", model.ErrBadRequest)
	}

	// JPEG has no transparency, so a see-through PNG goes on white.
	b := src.Bounds()
	flat := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(flat, flat.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.Draw(flat, flat.Bounds(), src, b.Min, draw.Over)

	if format == "jpeg" {
		flat = upright(flat, orientation(data))
	}

	var out bytes.Buffer
	if err := jpeg.Encode(&out, flat, &jpeg.Options{Quality: quality}); err != nil {
		return nil, fmt.Errorf("encode photo: %w", err)
	}
	return out.Bytes(), nil
}

// upright applies an EXIF orientation (1 to 8) to the pixels.
func upright(src *image.RGBA, orientation int) *image.RGBA {
	if orientation < 2 || orientation > 8 {
		return src
	}
	w, h := src.Rect.Dx(), src.Rect.Dy()
	dw, dh := w, h
	if orientation >= 5 { // 5 to 8 swap the axes
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var dx, dy int
			switch orientation {
			case 2: // mirrored
				dx, dy = w-1-x, y
			case 3: // upside down
				dx, dy = w-1-x, h-1-y
			case 4: // mirrored, upside down
				dx, dy = x, h-1-y
			case 5: // mirrored, on its side
				dx, dy = y, x
			case 6: // needs a quarter turn clockwise
				dx, dy = h-1-y, x
			case 7: // mirrored, on its other side
				dx, dy = h-1-y, w-1-x
			case 8: // needs a quarter turn anticlockwise
				dx, dy = y, w-1-x
			}
			dst.SetRGBA(dx, dy, src.RGBAAt(x, y))
		}
	}
	return dst
}

// orientation reads the EXIF orientation of a JPEG, or 1 (upright) when there
// is none or it cannot be read.
func orientation(data []byte) int {
	r := bytes.NewReader(data)
	if _, err := r.Seek(2, io.SeekStart); err != nil { // past the start marker
		return 1
	}
	for {
		var head [4]byte
		if _, err := io.ReadFull(r, head[:]); err != nil || head[0] != 0xFF {
			return 1
		}
		size := int(binary.BigEndian.Uint16(head[2:])) - 2
		if head[1] == 0xDA || size < 0 || size > r.Len() { // 0xDA: pixels follow
			return 1
		}
		segment := make([]byte, size)
		if _, err := io.ReadFull(r, segment); err != nil {
			return 1
		}
		if tiff, ok := bytes.CutPrefix(segment, []byte("Exif\x00\x00")); ok && head[1] == 0xE1 {
			return tiffOrientation(tiff)
		}
	}
}

// tiffOrientation finds tag 0x0112 in the first directory of an EXIF block.
func tiffOrientation(tiff []byte) int {
	if len(tiff) < 8 {
		return 1
	}
	var order binary.ByteOrder = binary.BigEndian
	if string(tiff[:2]) == "II" {
		order = binary.LittleEndian
	}
	dir := uint64(order.Uint32(tiff[4:]))
	if dir+2 > uint64(len(tiff)) {
		return 1
	}
	entries := tiff[dir+2:]
	for n := int(order.Uint16(tiff[dir:])); n > 0 && len(entries) >= 12; n-- {
		if order.Uint16(entries) == 0x0112 {
			if v := int(order.Uint16(entries[8:])); v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
		entries = entries[12:]
	}
	return 1
}
