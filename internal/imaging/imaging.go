// Package imaging reads image dimensions and renders asset transforms
// (PRD AST-4) with libvips, using shrink-on-load (thumbnail_buffer) so JPEG
// and WebP decode at a reduced scale (spikes/imaging/RESULTS.md). Inputs
// over MaxPixels are refused from the header, before pixels are decoded;
// outputs drop metadata (EXIF, GPS) and are auto-rotated.
package imaging

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"

	"github.com/davidbyttow/govips/v2/vips"
)

// MaxPixels bounds the input image (width × height).
const MaxPixels = 100_000_000

// MaxDimension bounds requested output sizes.
const MaxDimension = 8000

var once sync.Once

// Start initialises libvips once per process; safe to call repeatedly.
func Start() {
	once.Do(func() {
		vips.LoggingSettings(func(string, vips.LogLevel, string) {}, vips.LogLevelError)
		vips.Startup(&vips.Config{ConcurrencyLevel: 1, MaxCacheMem: 0, MaxCacheSize: 0, MaxCacheFiles: 0})
	})
}

// Version is the linked libvips version.
func Version() string { Start(); return vips.Version }

// ErrUnsupported: not an image libvips can read.
var ErrUnsupported = errors.New("imaging: unsupported image")

// Meta is what an upload records about an image.
type Meta struct {
	Width, Height int
	Type          string // MIME type libvips detected
}

var mimes = map[vips.ImageType]string{
	vips.ImageTypeJPEG: "image/jpeg", vips.ImageTypePNG: "image/png", vips.ImageTypeWEBP: "image/webp",
	vips.ImageTypeGIF: "image/gif", vips.ImageTypeTIFF: "image/tiff", vips.ImageTypeAVIF: "image/avif",
	vips.ImageTypeHEIF: "image/heif", vips.ImageTypeSVG: "image/svg+xml",
}

// Transformable reports whether a MIME type can be transformed. SVG is
// served as is: rasterising untrusted SVG isn't worth the risk.
func Transformable(mime string) bool {
	switch mime {
	case "image/jpeg", "image/png", "image/webp", "image/gif", "image/tiff", "image/avif", "image/heif":
		return true
	}
	return false
}

// header loads the image lazily (header only) with orientation applied.
func header(src []byte) (*vips.ImageRef, error) {
	Start()
	p := vips.NewImportParams()
	p.AutoRotate.Set(true)
	img, err := vips.LoadImageFromBuffer(src, p)
	if err != nil {
		return nil, ErrUnsupported
	}
	if int64(img.Width())*int64(img.Height()) > MaxPixels {
		w, h := img.Width(), img.Height()
		img.Close()
		return nil, fmt.Errorf("imaging: %dx%d exceeds %d pixels", w, h, MaxPixels)
	}
	return img, nil
}

// Probe reads dimensions and type from the header.
func Probe(src []byte) (Meta, error) {
	img, err := header(src)
	if err != nil {
		return Meta{}, err
	}
	defer img.Close()
	return Meta{Width: img.Width(), Height: img.Height(), Type: mimes[img.OriginalFormat()]}, nil
}

// Params is one transform, as in the reference /assets query.
type Params struct {
	Width, Height int    // 0: keep the aspect ratio from the other side
	Fit           string // cover (default), contain, inside, outside
	Quality       int    // 1–100, default 80
	Format        string // jpg, png, webp, avif, tiff; "" keeps the source format
	Enlarge       bool   // allow output larger than the source
	FocalX        *int   // focal point in source pixels, for cover crops
	FocalY        *int
}

// Key is a canonical description for caching.
func (p Params) Key() string {
	fx, fy := -1, -1
	if p.FocalX != nil && p.FocalY != nil {
		fx, fy = *p.FocalX, *p.FocalY
	}
	return fmt.Sprintf("w%d-h%d-%s-q%d-%s-e%t-f%d,%d", p.Width, p.Height, p.Fit, p.Quality, p.Format, p.Enlarge, fx, fy)
}

// Validate rejects transforms Tsuzuri won't render.
func (p *Params) Validate() error {
	if p.Width < 0 || p.Height < 0 || p.Width > MaxDimension || p.Height > MaxDimension {
		return fmt.Errorf("width and height must be between 1 and %d", MaxDimension)
	}
	if p.Fit == "" {
		p.Fit = "cover"
	}
	switch p.Fit {
	case "cover", "contain", "inside", "outside":
	default:
		return fmt.Errorf("fit must be cover, contain, inside or outside")
	}
	if p.Quality == 0 {
		p.Quality = 80
	}
	if p.Quality < 1 || p.Quality > 100 {
		return fmt.Errorf("quality must be between 1 and 100")
	}
	p.Format = strings.ToLower(p.Format)
	if p.Format == "jpeg" {
		p.Format = "jpg"
	}
	switch p.Format {
	case "", "jpg", "png", "webp", "avif", "tiff":
	default:
		return fmt.Errorf("format must be jpg, png, webp, avif or tiff")
	}
	return nil
}

// Transform renders the image; it returns the bytes and their MIME type.
func Transform(src []byte, p Params) ([]byte, string, error) {
	if err := p.Validate(); err != nil {
		return nil, "", err
	}
	hdr, err := header(src)
	if err != nil {
		return nil, "", err
	}
	w0, h0, srcType := hdr.Width(), hdr.Height(), hdr.OriginalFormat()
	hdr.Close()

	tw, th := p.Width, p.Height
	size := vips.SizeDown
	if p.Enlarge {
		size = vips.SizeBoth
	}
	var img *vips.ImageRef
	switch {
	case tw == 0 && th == 0:
		img, err = vips.NewThumbnailWithSizeFromBuffer(src, w0, h0, vips.InterestingNone, vips.SizeBoth)
	case tw == 0 || th == 0 || p.Fit == "inside" || p.Fit == "contain":
		bw, bh := tw, th
		if bw == 0 {
			bw = MaxDimension
		}
		if bh == 0 {
			bh = MaxDimension
		}
		img, err = vips.NewThumbnailWithSizeFromBuffer(src, bw, bh, vips.InterestingNone, size)
	default: // cover, outside: scale so both sides reach the box
		scale := math.Max(float64(tw)/float64(w0), float64(th)/float64(h0))
		if !p.Enlarge {
			scale = math.Min(scale, 1)
		}
		sw := max(1, int(math.Ceil(float64(w0)*scale)))
		img, err = vips.NewThumbnailWithSizeFromBuffer(src, sw, MaxDimension*4, vips.InterestingNone, vips.SizeBoth)
		if err == nil && p.Fit == "cover" {
			err = crop(img, w0, tw, th, p.FocalX, p.FocalY)
		}
	}
	if err != nil {
		if img != nil {
			img.Close()
		}
		return nil, "", fmt.Errorf("imaging: %w", err)
	}
	defer img.Close()
	if p.Fit == "contain" && tw > 0 && th > 0 && (img.Width() < tw || img.Height() < th) {
		bg := &vips.Color{R: 255, G: 255, B: 255}
		if err := img.EmbedBackground((tw-img.Width())/2, (th-img.Height())/2, tw, th, bg); err != nil {
			return nil, "", fmt.Errorf("imaging: %w", err)
		}
	}
	format := p.Format
	if format == "" {
		format = map[vips.ImageType]string{vips.ImageTypePNG: "png", vips.ImageTypeWEBP: "webp", vips.ImageTypeAVIF: "avif", vips.ImageTypeTIFF: "tiff", vips.ImageTypeGIF: "png"}[srcType]
		if format == "" {
			format = "jpg"
		}
	}
	return export(img, format, p.Quality)
}

// crop cuts tw×th out of the scaled image around the focal point (source
// pixels), or the centre.
func crop(img *vips.ImageRef, w0, tw, th int, fx, fy *int) error {
	w, h := img.Width(), img.Height()
	tw, th = min(tw, w), min(th, h)
	scale := float64(w) / float64(w0)
	cx, cy := float64(w)/2, float64(h)/2
	if fx != nil && fy != nil {
		cx, cy = float64(*fx)*scale, float64(*fy)*scale
	}
	x := int(math.Round(cx - float64(tw)/2))
	y := int(math.Round(cy - float64(th)/2))
	x = max(0, min(x, w-tw))
	y = max(0, min(y, h-th))
	return img.ExtractArea(x, y, tw, th)
}

func export(img *vips.ImageRef, format string, q int) ([]byte, string, error) {
	var out []byte
	var err error
	switch format {
	case "jpg":
		if img.HasAlpha() {
			if err := img.Flatten(&vips.Color{R: 255, G: 255, B: 255}); err != nil {
				return nil, "", err
			}
		}
		p := vips.NewJpegExportParams()
		p.Quality, p.StripMetadata, p.Interlace = q, true, true
		out, _, err = img.ExportJpeg(p)
		return out, "image/jpeg", err
	case "png":
		p := vips.NewPngExportParams()
		p.StripMetadata = true
		out, _, err = img.ExportPng(p)
		return out, "image/png", err
	case "webp":
		p := vips.NewWebpExportParams()
		p.Quality, p.StripMetadata = q, true
		out, _, err = img.ExportWebp(p)
		return out, "image/webp", err
	case "avif":
		p := vips.NewAvifExportParams()
		p.Quality, p.Speed, p.StripMetadata = q, 8, true
		out, _, err = img.ExportAvif(p)
		return out, "image/avif", err
	case "tiff":
		p := vips.NewTiffExportParams()
		p.Quality, p.StripMetadata = q, true
		out, _, err = img.ExportTiff(p)
		return out, "image/tiff", err
	}
	return nil, "", fmt.Errorf("imaging: unknown format %s", format)
}
