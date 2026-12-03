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
