package main

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"

	"github.com/HugoSmits86/nativewebp"
	"github.com/gen2brain/avif"
	"github.com/gen2brain/webp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// goEngine: stdlib + x/image decode and resize; WebP and AVIF encoders are
// libwebp/libavif compiled to WASM (gen2brain, run by wazero, no cgo).
// goNativeEngine swaps WebP for a pure-Go encoder (lossless only).
type goEngine struct{ native bool }

func init() {
	engines["go"] = goEngine{}
	engines["go-nativewebp"] = goEngine{native: true}
}

func (e goEngine) name() string {
	if e.native {
		return "pure Go + nativewebp (lossless WebP)"
	}
	return "pure Go + WASM codecs (gen2brain)"
}

func (goEngine) guard(src []byte) error {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(src))
	if err != nil {
		return err
	}
	if cfg.Width*cfg.Height > maxPixels {
		return fmt.Errorf("%dx%d exceeds %d pixels", cfg.Width, cfg.Height, maxPixels)
	}
	return nil
}

func (e goEngine) transform(src []byte, format string) ([]byte, error) {
	if err := e.guard(src); err != nil {
		return nil, err
	}
	img, _, err := image.Decode(bytes.NewReader(src))
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	crop := focalCrop(b.Dx(), b.Dy()).Add(b.Min)
	dst := image.NewNRGBA(image.Rect(0, 0, outW, outH))
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, crop, draw.Src, nil)

	var out bytes.Buffer
	switch format {
	case "jpeg":
		err = jpeg.Encode(&out, dst, &jpeg.Options{Quality: 80})
	case "png":
		err = (&png.Encoder{CompressionLevel: png.DefaultCompression}).Encode(&out, dst)
	case "webp":
		if e.native {
			err = nativewebp.Encode(&out, dst, nil)
		} else {
			err = webp.Encode(&out, dst, webp.Options{Quality: 80, Method: 4})
		}
	case "avif":
		err = avif.Encode(&out, dst, avif.Options{Quality: 50, Speed: 8})
	default:
		err = fmt.Errorf("unknown format %s", format)
	}
	return out.Bytes(), err
}
