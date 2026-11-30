// Command imaging benchmarks candidate image libraries for AST-4 asset
// transforms (IMPLEMENTATION.md step 1). Each invocation runs one engine and
// one input in its own process so peak RSS is attributable.
//
//	imaging gen  DIR                         write synthetic inputs
//	imaging run  ENGINE INPUT N              run the pipeline N times
//	imaging bomb ENGINE                      decompression-bomb check
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"syscall"
	"time"
)

// Target transform: 800x450 cover crop around a focal point (PRD AST-4).
const (
	outW, outH = 800, 450
	focalX     = 0.70
	focalY     = 0.30
	maxPixels  = 50_000_000 // project limit for decoded inputs
)

type engine interface {
	name() string
	// transform decodes src, crops/resizes per the constants and encodes to
	// each format, returning encoded sizes.
	transform(src []byte, format string) ([]byte, error)
	// guard reports whether src is refused before full decode.
	guard(src []byte) error
}

var engines = map[string]engine{}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: imaging gen|run|bomb …")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "gen":
		must(generate(os.Args[2]))
	case "run":
		n, _ := strconv.Atoi(os.Args[4])
		must(run(os.Args[2], os.Args[3], n))
	case "bomb":
		must(bomb(os.Args[2]))
	}
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// generate writes a photo-like 12 MP JPEG (gradients, texture, edges and
// noise, so codecs can't cheat on flat areas) and a 2000x2000 RGBA PNG.
func generate(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	r := rand.New(rand.NewPCG(1, 2))
	photo := image.NewRGBA(image.Rect(0, 0, 4032, 3024))
	b := photo.Bounds()
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			fx, fy := float64(x)/float64(b.Dx()), float64(y)/float64(b.Dy())
			v := 0.5 + 0.25*math.Sin(fx*23+fy*7) + 0.15*math.Sin(fx*fy*90)
			if (x/180+y/140)%7 == 0 {
				v = 1 - v // hard edges
			}
			n := r.Float64()*0.12 - 0.06
			photo.Set(x, y, color.RGBA{clamp(v + n + 0.1*fx), clamp(v*0.8 + n), clamp(0.6 - v*0.4 + n + 0.2*fy), 255})
		}
	}
	var jb bytes.Buffer
	if err := jpeg.Encode(&jb, photo, &jpeg.Options{Quality: 90}); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "photo.jpg"), jb.Bytes(), 0o644); err != nil {
		return err
	}
	alpha := image.NewNRGBA(image.Rect(0, 0, 2000, 2000))
	for y := 0; y < 2000; y++ {
		for x := 0; x < 2000; x++ {
			d := math.Hypot(float64(x-1000), float64(y-1000)) / 1000
			alpha.Set(x, y, color.NRGBA{clamp(1 - d), clamp(float64(x) / 2000), clamp(float64(y) / 2000), clamp(1.2 - d)})
		}
	}
	var pb bytes.Buffer
	if err := png.Encode(&pb, alpha); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "logo.png"), pb.Bytes(), 0o644)
}

func clamp(v float64) uint8 { return uint8(math.Max(0, math.Min(1, v)) * 255) }

type result struct {
	Engine  string                  `json:"engine"`
	Input   string                  `json:"input"`
	Runs    int                     `json:"runs"`
	Formats map[string]formatResult `json:"formats"`
	PeakRSS float64                 `json:"peakRssMiB"`
	Errors  map[string]string       `json:"errors,omitempty"`
}

type formatResult struct {
	P50ms float64 `json:"p50ms"`
	P95ms float64 `json:"p95ms"`
	Bytes int     `json:"bytes"`
	OutW  int     `json:"outW"`
	OutH  int     `json:"outH"`
}

func run(name, input string, n int) error {
	e, ok := engines[name]
	if !ok {
		return fmt.Errorf("engine %q not built in", name)
	}
	src, err := os.ReadFile(input)
	if err != nil {
		return err
	}
	res := result{Engine: e.name(), Input: filepath.Base(input), Runs: n, Formats: map[string]formatResult{}, Errors: map[string]string{}}
	for _, f := range []string{"jpeg", "png", "webp", "avif"} {
		var times []float64
		var out []byte
		for i := 0; i < n; i++ {
			start := time.Now()
			out, err = e.transform(src, f)
			if err != nil {
				break
			}
			times = append(times, float64(time.Since(start).Microseconds())/1000)
		}
		if err != nil {
			res.Errors[f] = err.Error()
			continue
		}
		cfg, _, _ := image.DecodeConfig(bytes.NewReader(out))
		sort.Float64s(times)
		res.Formats[f] = formatResult{P50ms: times[len(times)/2], P95ms: times[int(float64(len(times))*0.95)], Bytes: len(out), OutW: cfg.Width, OutH: cfg.Height}
		_ = os.WriteFile(fmt.Sprintf("/tmp/out-%s-%s.%s", name, res.Input, f), out, 0o644)
	}
	var ru syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	res.PeakRSS = maxRSSMiB(ru.Maxrss)
	return json.NewEncoder(os.Stdout).Encode(res)
}

// bomb builds a PNG whose header claims 30000x30000 pixels (900 MP) and
// checks the engine refuses it without allocating the full bitmap.
func bomb(name string) error {
	e := engines[name]
	var buf bytes.Buffer
	img := image.NewGray(image.Rect(0, 0, 30000, 30000))
	if err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&buf, img); err != nil {
		return err
	}
	start := time.Now()
	err := e.guard(buf.Bytes())
	var ru syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	return json.NewEncoder(os.Stdout).Encode(map[string]any{
		"engine": e.name(), "compressedBytes": buf.Len(), "refused": err != nil,
		"reason": fmt.Sprint(err), "ms": time.Since(start).Milliseconds(),
		"peakRssMiB": maxRSSMiB(ru.Maxrss),
	})
}

// focalCrop returns the largest outW:outH rectangle inside (w,h) centred on
// the focal point and clamped to the image.
func focalCrop(w, h int) image.Rectangle {
	cw, ch := w, w*outH/outW
	if ch > h {
		ch, cw = h, h*outW/outH
	}
	x := int(focalX*float64(w)) - cw/2
	y := int(focalY*float64(h)) - ch/2
	x = max(0, min(x, w-cw))
	y = max(0, min(y, h-ch))
	return image.Rect(x, y, x+cw, y+ch)
}
