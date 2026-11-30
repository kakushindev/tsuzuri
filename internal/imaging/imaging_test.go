package imaging

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
)

// halves is a w×h image, red on the left half and blue on the right.
func halves(w, h int, enc string) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.RGBA{220, 30, 30, 255}
			if x >= w/2 {
				c = color.RGBA{30, 30, 220, 255}
			}
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	if enc == "png" {
		_ = png.Encode(&b, img)
	} else {
		_ = jpeg.Encode(&b, img, &jpeg.Options{Quality: 90})
	}
	return b.Bytes()
}

func decode(t *testing.T, b []byte) image.Image {
	t.Helper()
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("decode output: %v", err)
	}
	return img
}

func TestProbe(t *testing.T) {
	m, err := Probe(halves(640, 480, "jpg"))
	if err != nil || m.Width != 640 || m.Height != 480 || m.Type != "image/jpeg" {
		t.Fatalf("%+v %v", m, err)
	}
	if _, err := Probe([]byte("not an image")); err != ErrUnsupported {
		t.Errorf("garbage: %v", err)
	}
}

func TestFits(t *testing.T) {
	src := halves(800, 400, "png")
	for _, c := range []struct {
		p    Params
		w, h int
	}{
		{Params{Width: 200, Height: 200, Fit: "cover"}, 200, 200},
		{Params{Width: 200, Height: 200, Fit: "inside"}, 200, 100},
		{Params{Width: 200, Height: 200, Fit: "contain"}, 200, 200},
		{Params{Width: 200, Height: 200, Fit: "outside"}, 400, 200},
		{Params{Width: 100}, 100, 50},
		{Params{Height: 100}, 200, 100},
		{Params{Width: 1600, Height: 800, Fit: "cover"}, 800, 400},                 // no enlargement by default
		{Params{Width: 1600, Height: 800, Fit: "cover", Enlarge: true}, 1600, 800}, // unless asked
	} {
		out, mime, err := Transform(src, c.p)
		if err != nil {
			t.Fatalf("%+v: %v", c.p, err)
		}
		b := decode(t, out).Bounds()
		if b.Dx() != c.w || b.Dy() != c.h || mime != "image/png" {
			t.Errorf("%+v: got %dx%d %s, want %dx%d", c.p, b.Dx(), b.Dy(), mime, c.w, c.h)
		}
	}
}

func TestFocalPointAndFormats(t *testing.T) {
	src := halves(800, 400, "jpg")
	x, y := 700, 200 // in the blue half
	out, mime, err := Transform(src, Params{Width: 100, Height: 100, FocalX: &x, FocalY: &y, Format: "jpg"})
	if err != nil || mime != "image/jpeg" {
		t.Fatal(err)
	}
	r, _, b, _ := decode(t, out).At(50, 50).RGBA()
	if b <= r {
		t.Errorf("focal crop should be blue: r=%d b=%d", r>>8, b>>8)
	}
	for f, want := range map[string]string{"webp": "image/webp", "png": "image/png", "avif": "image/avif", "tiff": "image/tiff"} {
		if _, mime, err := Transform(src, Params{Width: 50, Format: f}); err != nil || mime != want {
			t.Errorf("%s: %s %v", f, mime, err)
		}
	}
}

func TestRefusals(t *testing.T) {
	for _, p := range []Params{{Width: -1}, {Width: MaxDimension + 1}, {Fit: "stretch"}, {Quality: 101}, {Format: "bmp"}} {
		if _, _, err := Transform(halves(10, 10, "png"), p); err == nil {
			t.Errorf("%+v accepted", p)
		}
	}
	// A PNG whose header claims 30000×30000: refused before decoding.
	if _, err := Probe(bomb(30000, 30000)); err == nil {
		t.Error("decompression bomb accepted")
	}
}

func bomb(w, h uint32) []byte {
	var b bytes.Buffer
	b.Write([]byte("\x89PNG\r\n\x1a\n"))
	chunk := func(kind string, data []byte) {
		_ = binary.Write(&b, binary.BigEndian, uint32(len(data)))
		b.WriteString(kind)
		b.Write(data)
		_ = binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(append([]byte(kind), data...)))
	}
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], w)
	binary.BigEndian.PutUint32(ihdr[4:], h)
	ihdr[8], ihdr[9] = 8, 2 // 8-bit RGB
	chunk("IHDR", ihdr)
	chunk("IDAT", []byte{0x78, 0x9c, 0x03, 0x00, 0x00, 0x00, 0x00, 0x01})
	chunk("IEND", nil)
	return b.Bytes()
}
