package photo

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
)

// halves is a w by h picture, red on the left and blue on the right.
func halves(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.RGBA{R: 255, A: 255}
			if x >= w/2 {
				c = color.RGBA{B: 255, A: 255}
			}
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

// jpegWithEXIF inserts an EXIF block holding an orientation and a marker string
// standing in for a GPS position.
func jpegWithEXIF(t *testing.T, img image.Image, order binary.AppendByteOrder, orientation uint16) []byte {
	t.Helper()
	var plain bytes.Buffer
	require.NoError(t, jpeg.Encode(&plain, img, nil))

	mark := "MM"
	if order.String() == binary.LittleEndian.String() {
		mark = "II"
	}
	exif := []byte("Exif\x00\x00" + mark)
	exif = order.AppendUint16(exif, 42)
	exif = order.AppendUint32(exif, 8)
	exif = order.AppendUint16(exif, 1)
	exif = order.AppendUint16(exif, 0x0112)
	exif = order.AppendUint16(exif, 3)
	exif = order.AppendUint32(exif, 1)
	exif = order.AppendUint16(exif, orientation)
	exif = append(exif, 0, 0, 0, 0, 0, 0)
	exif = append(exif, "SECRET-GPS"...)

	out := []byte{0xFF, 0xD8, 0xFF, 0xE1}
	out = binary.BigEndian.AppendUint16(out, uint16(len(exif)+2))
	out = append(out, exif...)
	return append(out, plain.Bytes()[2:]...)
}

func decode(t *testing.T, data []byte) image.Image {
	t.Helper()
	img, format, err := image.Decode(bytes.NewReader(data))
	require.NoError(t, err)
	assert.Equal(t, "jpeg", format)
	return img
}

func isRed(c color.Color) bool {
	r, _, b, _ := c.RGBA()
	return r > 0xC000 && b < 0x4000
}

func TestNormalize_TurnsUprightAndDropsMetadata(t *testing.T) {
	// Where the red half of the stored picture ends up once turned upright.
	red := map[uint16]string{
		1: "left", 2: "right", 3: "right", 4: "left",
		5: "top", 6: "top", 7: "bottom", 8: "bottom",
	}
	for _, order := range []binary.AppendByteOrder{binary.BigEndian, binary.LittleEndian} {
		for o, side := range red {
			in := jpegWithEXIF(t, halves(64, 32), order, o)
			require.Contains(t, string(in), "SECRET-GPS")

			out, err := Normalize(in)
			require.NoError(t, err)
			assert.NotContains(t, string(out), "SECRET-GPS")
			assert.NotContains(t, string(out), "Exif")

			img := decode(t, out)
			w, h := img.Bounds().Dx(), img.Bounds().Dy()
			at := map[string]image.Point{
				"left": {X: 4, Y: h / 2}, "right": {X: w - 5, Y: h / 2},
				"top": {X: w / 2, Y: 4}, "bottom": {X: w / 2, Y: h - 5},
			}
			if o >= 5 {
				assert.Equal(t, []int{32, 64}, []int{w, h}, "orientation %d", o)
			} else {
				assert.Equal(t, []int{64, 32}, []int{w, h}, "orientation %d", o)
			}
			for name, p := range at {
				if name == side {
					assert.True(t, isRed(img.At(p.X, p.Y)), "%s orientation %d: %s should be red", order, o, name)
				}
			}
			opposite := map[string]string{"left": "right", "right": "left", "top": "bottom", "bottom": "top"}[side]
			p := at[opposite]
			assert.False(t, isRed(img.At(p.X, p.Y)), "%s orientation %d: %s should be blue", order, o, opposite)
		}
	}
}

func TestNormalize_FlattensTransparentPNGOnWhite(t *testing.T) {
	var in bytes.Buffer
	require.NoError(t, png.Encode(&in, image.NewNRGBA(image.Rect(0, 0, 16, 16))))

	out, err := Normalize(in.Bytes())
	require.NoError(t, err)
	r, g, b, _ := decode(t, out).At(8, 8).RGBA()
	assert.Greater(t, min(r, g, b), uint32(0xF000))
}

func TestNormalize_Refuses(t *testing.T) {
	var huge bytes.Buffer
	require.NoError(t, png.Encode(&huge, image.NewGray(image.Rect(0, 0, maxSide+1, 1))))
	var good bytes.Buffer
	require.NoError(t, jpeg.Encode(&good, halves(64, 64), nil))

	for name, in := range map[string][]byte{
		"nothing":     nil,
		"not a photo": []byte("<svg onload=alert(1)>"),
		"too large":   huge.Bytes(),
		"cut short":   good.Bytes()[:good.Len()/2],
	} {
		_, err := Normalize(in)
		assert.ErrorIs(t, err, model.ErrBadRequest, name)
	}
}

func FuzzOrientation(f *testing.F) {
	f.Add([]byte("\xff\xd8\xff\xe1\x00\x10Exif\x00\x00MM\x00\x2a\xff\xff\xff\xff"))
	f.Fuzz(func(t *testing.T, data []byte) {
		if o := orientation(data); o < 1 || o > 8 {
			t.Fatalf("orientation %d", o)
		}
	})
}
