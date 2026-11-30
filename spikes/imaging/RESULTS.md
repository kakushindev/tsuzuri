# Image library spike — results (30 November 2026)

Step 1 of [IMPLEMENTATION.md](../../IMPLEMENTATION.md): choose the library for AST-4 asset transforms.

## Method

`bash bench.sh` inside the `Dockerfile` here (Debian bookworm, the production base; `golang:1.27.4-bookworm`, `--memory=2g`, OrbStack on Apple Silicon). Each engine runs in its own process, 15 runs per format, the same pipeline: decode → 16:9 crop around focal point (0.70, 0.30) → resize to 800×450 → encode JPEG q80, WebP q80, AVIF q50 speed 8, PNG. Inputs are synthetic (no user photos): a 4032×3024 photo-like JPEG (4.3 MB) and a 2000×2000 RGBA PNG.

Reproduce:

```sh
docker build -t tsuzuri-imaging-spike spikes/imaging
docker run --rm --memory=2g -e N=15 tsuzuri-imaging-spike
```

## Results — 12 MP photo, median time / output size, peak RSS

| Engine | JPEG | WebP | AVIF | PNG | Peak RSS |
|---|---|---|---|---|---|
| Pure Go (stdlib + `x/image/draw`) + WASM libwebp/libavif (`gen2brain`, no cgo) | 267 ms / 41 KB | 273 ms / 22 KB | 419 ms / 16 KB | 279 ms / 485 KB | 229 MiB |
| Pure Go + `nativewebp` (pure-Go WebP, lossless only) | 271 ms / 41 KB | 327 ms / 361 KB | 401 ms / 16 KB | 277 ms / 485 KB | 236 MiB |
| libvips 8.14.1 via `govips` v2.20 (cgo), full decode | 350 ms / 39 KB | 410 ms / 23 KB | 1028 ms / 6 KB | 373 ms / 884 KB | 130 MiB |
| **libvips, shrink-on-load** (`thumbnail_buffer`) | **46 ms / 39 KB** | **65 ms / 23 KB** | 786 ms / 6 KB | **48 ms** / 884 KB | **123 MiB** |

2000×2000 PNG with alpha: all engines 50–60 ms for JPEG/PNG and 85–120 ms for WebP; AVIF 175–190 ms (WASM) vs 650–690 ms (libvips).

Decompression bomb (PNG header claiming 30000×30000): both engines refuse it from the header alone, in under 1 ms, before decoding pixels.

## Findings

- **libvips with shrink-on-load is about 5.7× faster on photos and uses about half the memory**, because JPEG and WebP decode at a reduced scale. Without shrink-on-load, libvips is slower than pure Go here; the implementation must use `thumbnail_buffer`.
- **AVIF numbers aren't comparable on quality.** libheif's and libavif's `quality` scales differ: libvips produced files 2.6× smaller at the same nominal setting. Settle AVIF quality by visual comparison (or SSIM) before setting presets. AVIF is the slowest format on every engine; cache it and consider generating it in the worker only.
- **WASM codecs compile on first use**: the first AVIF encode in a process took about 600 ms longer (p95 ≈ 970 ms). Warm them at startup if pure Go is kept.
- **`nativewebp` is lossless only** (361 KB for the photo), so it's not usable for photos.
- **Correctness gaps in the pure-Go pipeline:** Go's decoders ignore EXIF orientation (phone photos come out rotated unless we parse it ourselves) and ICC profiles (Display P3 phone photos render with shifted colours). libvips handles both (`autorotate`, ICC to sRGB).
- **Cost of libvips:** the binary needs cgo and links 104 shared libraries (libvips plus codec libraries), so the production image can't stay a static `CGO_ENABLED=0` build and must install `libvips42`, and image parsing runs in C, a larger memory-safety surface. The WASM codecs run sandboxed in wazero.

## Recommendation

Use **libvips (shrink-on-load) for production transforms**, behind a small `imaging` interface, running in the worker with bounded concurrency, a pixel limit checked from the header, per-job memory and time limits, and EXIF/metadata stripping on output. Reasons: 5–6× throughput, half the memory, correct orientation and colour. Accept the cgo build and the `libvips42` runtime dependency in the image.

**Decided (30 November 2026): libvips everywhere.** No pure-Go fallback: every build, including local development and CI, links libvips, so there is one transform engine to test. The pure-Go engine in this spike stays only as benchmark evidence.
