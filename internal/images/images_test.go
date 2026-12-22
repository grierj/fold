package images

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
)

func makePNG(t *testing.T, w, h int, c color.Color) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{138, 61, 107, 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeGIF(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewPaletted(image.Rect(0, 0, w, h), color.Palette{color.RGBA{46, 94, 68, 255}})
	var buf bytes.Buffer
	if err := gif.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// pngWithTextChunk injects a tEXt metadata chunk right before IEND so we can
// verify re-encoding strips metadata chunks.
func pngWithTextChunk(t *testing.T, raw []byte, text string) []byte {
	t.Helper()
	const iendLen = 12
	body := raw[:len(raw)-iendLen]
	iend := raw[len(raw)-iendLen:]
	data := append([]byte("Comment\x00"), []byte(text)...)
	var chunk bytes.Buffer
	binary.Write(&chunk, binary.BigEndian, uint32(len(data)))
	chunk.WriteString("tEXt")
	chunk.Write(data)
	crc := crc32.ChecksumIEEE(append([]byte("tEXt"), data...))
	binary.Write(&chunk, binary.BigEndian, crc)
	var out bytes.Buffer
	out.Write(body)
	out.Write(chunk.Bytes())
	out.Write(iend)
	return out.Bytes()
}

// pngBombHeader crafts a valid 57-byte PNG header claiming w x h pixels so
// DecodeConfig catches it before allocating pixel memory.
func pngBombHeader(w, h uint32) []byte {
	var buf bytes.Buffer
	buf.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], w)
	binary.BigEndian.PutUint32(ihdr[4:8], h)
	ihdr[8] = 8 // bit depth
	ihdr[9] = 6 // RGBA
	binary.Write(&buf, binary.BigEndian, uint32(len(ihdr)))
	buf.WriteString("IHDR")
	buf.Write(ihdr)
	binary.Write(&buf, binary.BigEndian, crc32.ChecksumIEEE(append([]byte("IHDR"), ihdr...)))
	// Minimal IEND so DetectContentType + DecodeConfig see a valid PNG header.
	binary.Write(&buf, binary.BigEndian, uint32(0))
	buf.WriteString("IEND")
	binary.Write(&buf, binary.BigEndian, crc32.ChecksumIEEE([]byte("IEND")))
	return buf.Bytes()
}

func TestProcessLogoFormatsAndResize(t *testing.T) {
	// Wide JPEG resized cleanly to 256x128 PNG.
	out, err := ProcessLogo(makeJPEG(t, 600, 300))
	if err != nil {
		t.Fatalf("jpeg: %v", err)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(out))
	if err != nil || format != "png" || cfg.Width != 256 || cfg.Height != 128 {
		t.Fatalf("jpeg output = %s %dx%d (err=%v), want png 256x128", format, cfg.Width, cfg.Height, err)
	}

	// Small GIF kept at original size (not upscaled) and re-encoded to PNG.
	out, err = ProcessLogo(makeGIF(t, 64, 64))
	if err != nil {
		t.Fatalf("gif: %v", err)
	}
	cfg, format, err = image.DecodeConfig(bytes.NewReader(out))
	if err != nil || format != "png" || cfg.Width != 64 || cfg.Height != 64 {
		t.Fatalf("gif output = %s %dx%d (err=%v), want png 64x64", format, cfg.Width, cfg.Height, err)
	}

	// Metadata tEXt chunk is stripped by re-encoding.
	secret := "GPS-LAT-43.615-LON-116.202"
	withMeta := pngWithTextChunk(t, makePNG(t, 128, 128, color.NRGBA{138, 61, 107, 255}), secret)
	if !bytes.Contains(withMeta, []byte(secret)) {
		t.Fatal("test setup failed to inject metadata")
	}
	clean, err := ProcessLogo(withMeta)
	if err != nil {
		t.Fatalf("png with meta: %v", err)
	}
	if bytes.Contains(clean, []byte(secret)) {
		t.Fatal("metadata survived PNG re-encoding")
	}
}

func TestProcessLogoRejectsInvalidAndBombs(t *testing.T) {
	cases := []struct {
		name string
		raw  []byte
		want error
	}{
		{"empty", nil, ErrInvalid},
		{"svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`), ErrInvalid},
		{"html", []byte(`<html><body>not an image</body></html>`), ErrInvalid},
		{"corrupt png", []byte("\x89PNG\r\n\x1a\nbogus"), ErrInvalid},
		{"too large bytes", make([]byte, MaxUploadBytes+1), ErrTooLarge},
		{"dimension bomb", pngBombHeader(20000, 20000), ErrTooLarge},
		{"pixel count bomb", pngBombHeader(4096, 4096), ErrTooLarge}, // 16,777,216 > 16,000,000
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ProcessLogo(tc.raw)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got err %v, want %v", err, tc.want)
			}
		})
	}
}

func makeNoisyPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	rng := rand.New(rand.NewPCG(42, 99))
	for i := range img.Pix {
		img.Pix[i] = uint8(rng.Uint32())
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestProcessBannerResizeLimitsAndMetadata(t *testing.T) {
	// Wide banner JPEG downscales to fit 960x240 by width.
	out, err := ProcessBanner(makeJPEG(t, 1920, 400))
	if err != nil {
		t.Fatalf("wide jpeg: %v", err)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(out))
	if err != nil || format != "png" || cfg.Width != 960 || cfg.Height != 200 {
		t.Fatalf("wide banner = %s %dx%d (err=%v), want png 960x200", format, cfg.Width, cfg.Height, err)
	}

	// Taller lockup downscales by height to fit 960x240.
	out, err = ProcessBanner(makePNG(t, 1432, 896, color.NRGBA{52, 75, 69, 255}))
	if err != nil {
		t.Fatalf("tall lockup: %v", err)
	}
	cfg, format, err = image.DecodeConfig(bytes.NewReader(out))
	if err != nil || format != "png" || cfg.Width != 384 || cfg.Height != 240 {
		t.Fatalf("tall banner = %s %dx%d (err=%v), want png 384x240", format, cfg.Width, cfg.Height, err)
	}

	// Small banner is never upscaled.
	out, err = ProcessBanner(makePNG(t, 480, 100, color.NRGBA{52, 75, 69, 255}))
	if err != nil {
		t.Fatalf("small banner: %v", err)
	}
	cfg, _, err = image.DecodeConfig(bytes.NewReader(out))
	if err != nil || cfg.Width != 480 || cfg.Height != 100 {
		t.Fatalf("small banner = %dx%d (err=%v), want 480x100", cfg.Width, cfg.Height, err)
	}

	// Extreme aspect ratios stay bounded and positive.
	for _, tc := range []struct {
		w, h, wantW, wantH int
	}{
		{4096, 10, 960, 2},
		{10, 4096, 1, 240},
	} {
		out, err = ProcessBanner(makePNG(t, tc.w, tc.h, color.NRGBA{52, 75, 69, 255}))
		if err != nil {
			t.Fatalf("extreme %dx%d: %v", tc.w, tc.h, err)
		}
		cfg, _, err = image.DecodeConfig(bytes.NewReader(out))
		if err != nil || cfg.Width != tc.wantW || cfg.Height != tc.wantH {
			t.Fatalf("extreme %dx%d = %dx%d (err=%v), want %dx%d", tc.w, tc.h, cfg.Width, cfg.Height, err, tc.wantW, tc.wantH)
		}
	}

	// Metadata tEXt chunk is stripped by ProcessBanner.
	secret := "BANNER-SECRET-META"
	withMeta := pngWithTextChunk(t, makePNG(t, 400, 100, color.NRGBA{52, 75, 69, 255}), secret)
	clean, err := ProcessBanner(withMeta)
	if err != nil {
		t.Fatalf("banner metadata: %v", err)
	}
	if bytes.Contains(clean, []byte(secret)) {
		t.Fatal("metadata survived banner PNG re-encoding")
	}

	// Stored size caps return ErrStoredTooLarge distinctly for logo (256 KiB) and banner (512 KiB).
	noisyLogo := makeNoisyPNG(t, 256, 256)
	if _, err := ProcessLogo(noisyLogo); !errors.Is(err, ErrStoredTooLarge) {
		t.Fatalf("noisy 256x256 logo err = %v, want ErrStoredTooLarge", err)
	}
	// A 400x200 noisy image exceeds the 256 KiB logo cap yet fits cleanly under the 512 KiB banner cap.
	midBanner := makeNoisyPNG(t, 400, 200)
	if out, err := ProcessBanner(midBanner); err != nil || len(out) <= MaxStoredLogoBytes || len(out) > MaxStoredBannerBytes {
		t.Fatalf("noisy 400x200 as banner: len=%d err=%v, want (256KiB..512KiB] nil", len(out), err)
	}
	// A 600x240 noisy PNG exceeds even the 512 KiB banner cap.
	noisyBanner := makeNoisyPNG(t, 600, 240)
	if _, err := ProcessBanner(noisyBanner); !errors.Is(err, ErrStoredTooLarge) {
		t.Fatalf("noisy 600x240 banner err = %v, want ErrStoredTooLarge", err)
	}

	// The example Cloverdale Church banner passes ProcessBanner intact at 900x200.
	example, err := os.ReadFile(filepath.Join("..", "..", "docs", "examples", "cloverdale-banner.png"))
	if err != nil {
		t.Fatalf("read example banner: %v", err)
	}
	out, err = ProcessBanner(example)
	if err != nil {
		t.Fatalf("ProcessBanner(cloverdale-banner.png): %v", err)
	}
	cfg, format, err = image.DecodeConfig(bytes.NewReader(out))
	if err != nil || format != "png" || cfg.Width != 900 || cfg.Height != 200 {
		t.Fatalf("cloverdale banner = %s %dx%d (err=%v), want png 900x200", format, cfg.Width, cfg.Height, err)
	}
}
