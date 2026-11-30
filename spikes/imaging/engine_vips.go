//go:build vips

package main

import (
	"fmt"
	"log"

	"github.com/davidbyttow/govips/v2/vips"
)

// vipsEngine: libvips through govips (cgo). Decoding is demand-driven, so
// only the region needed for the crop is materialised.
type vipsEngine struct{ shrink bool }

func init() {
	vips.LoggingSettings(func(string, vips.LogLevel, string) {}, vips.LogLevelError)
	vips.Startup(&vips.Config{ConcurrencyLevel: 1, MaxCacheMem: 0, MaxCacheSize: 0})
	engines["vips"] = vipsEngine{}
	engines["vips-shrink"] = vipsEngine{shrink: true}
	log.SetFlags(0)
}

func (e vipsEngine) name() string {
	if e.shrink {
		return "libvips " + vips.Version + " (govips, cgo, shrink-on-load)"
	}
	return "libvips " + vips.Version + " (govips, cgo)"
}

func (vipsEngine) guard(src []byte) error {
	// Header-only load: libvips reads dimensions without decoding pixels.
	p := vips.NewImportParams()
	p.FailOnError.Set(true)
	img, err := vips.LoadImageFromBuffer(src, p)
	if err != nil {
		return err
	}
	defer img.Close()
	if img.Width()*img.Height() > maxPixels {
		return fmt.Errorf("%dx%d exceeds %d pixels", img.Width(), img.Height(), maxPixels)
	}
	return nil
}

func (e vipsEngine) transform(src []byte, format string) ([]byte, error) {
	if err := e.guard(src); err != nil {
		return nil, err
	}
	img, err := e.load(src)
	if err != nil {
		return nil, err
	}
	defer img.Close()
	return export(img, format)
}

// load: full decode, then crop and resize.
func (e vipsEngine) load(src []byte) (*vips.ImageRef, error) {
	if e.shrink {
		return e.loadShrink(src)
	}
	img, err := vips.LoadImageFromBuffer(src, vips.NewImportParams())
	if err != nil {
		return nil, err
	}
	if err := img.AutoRotate(); err != nil {
		img.Close()
		return nil, err
	}
	c := focalCrop(img.Width(), img.Height())
	if err := img.ExtractArea(c.Min.X, c.Min.Y, c.Dx(), c.Dy()); err != nil {
		img.Close()
		return nil, err
	}
	if err := img.Thumbnail(outW, outH, vips.InterestingNone); err != nil {
		img.Close()
		return nil, err
	}
	return img, nil
}

// loadShrink: thumbnail_buffer with shrink-on-load (JPEG/WebP decode at a
// reduced scale), sized so the focal crop lands at exactly outW x outH, then
// extract the crop from the small image.
func (e vipsEngine) loadShrink(src []byte) (*vips.ImageRef, error) {
	hdr, err := vips.LoadImageFromBuffer(src, vips.NewImportParams())
	if err != nil {
		return nil, err
	}
	w, h := hdr.Width(), hdr.Height()
	hdr.Close()
	c := focalCrop(w, h)
	tw := (w*outW + c.Dx() - 1) / c.Dx()
	img, err := vips.NewThumbnailWithSizeFromBuffer(src, tw, 1<<20, vips.InterestingNone, vips.SizeDown)
	if err != nil {
		return nil, err
	}
	sx := float64(img.Width()) / float64(w)
	x, y := int(float64(c.Min.X)*sx), int(float64(c.Min.Y)*sx)
	x, y = min(x, img.Width()-outW), min(y, img.Height()-outH)
	if err := img.ExtractArea(x, y, outW, outH); err != nil {
		img.Close()
		return nil, err
	}
	return img, nil
}

func export(img *vips.ImageRef, format string) ([]byte, error) {
	var out []byte
	var err error
	switch format {
	case "jpeg":
		p := vips.NewJpegExportParams()
		p.Quality, p.StripMetadata = 80, true
		out, _, err = img.ExportJpeg(p)
	case "png":
		out, _, err = img.ExportPng(vips.NewPngExportParams())
	case "webp":
		p := vips.NewWebpExportParams()
		p.Quality, p.StripMetadata = 80, true
		out, _, err = img.ExportWebp(p)
	case "avif":
		p := vips.NewAvifExportParams()
		p.Quality, p.Speed = 50, 8
		out, _, err = img.ExportAvif(p)
	default:
		err = fmt.Errorf("unknown format %s", format)
	}
	return out, err
}
