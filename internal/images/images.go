// Package images validates, decodes, resizes, and re-encodes uploaded images
// using only the Go standard library. Every image is checked for magic bytes and
// decoded dimensions before full pixel allocation, then re-encoded to a clean
// PNG so EXIF, GPS, and trailing payloads are stripped.
package images

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"net/http"
)

const (
	// MaxUploadBytes caps an uploaded image request body (2 MiB).
	MaxUploadBytes = 2 << 20
	// MaxDimension caps either side of a source image before decoding pixels.
	MaxDimension = 4096
	// MaxPixels caps total source pixels before decoding to prevent memory bombs.
	MaxPixels = 16_000_000
	// LogoSize is the maximum width or height of a stored church logo.
	LogoSize = 256
	// MaxStoredLogoBytes caps a re-encoded logo PNG stored in SQLite.
	MaxStoredLogoBytes = 256 << 10
	// BannerMaxWidth and BannerMaxHeight cap a stored church header banner.
	BannerMaxWidth  = 960
	BannerMaxHeight = 240
	// MaxStoredBannerBytes caps a re-encoded banner PNG stored in SQLite.
	MaxStoredBannerBytes = 512 << 10
)

var (
	// ErrInvalid is a file that is empty, too large, not a PNG/JPEG/GIF,
	// exceeds dimension limits, or cannot be decoded cleanly.
	ErrInvalid = errors.New("images: not a supported PNG, JPEG, or GIF image")
	// ErrTooLarge is an upload exceeding MaxUploadBytes or MaxDimension/MaxPixels.
	ErrTooLarge = errors.New("images: image is too large")
	// ErrStoredTooLarge is a valid image whose re-encoded PNG exceeds the storage cap.
	ErrStoredTooLarge = errors.New("images: re-encoded image exceeds storage limit")
)

// decodeSem bounds concurrent full image decodes to keep peak memory small.
var decodeSem = make(chan struct{}, 2)

// ProcessLogo sniffs, bounds-checks, decodes, downscales to fit LogoSize, and
// re-encodes raw as a clean PNG with all metadata stripped.
func ProcessLogo(raw []byte) ([]byte, error) {
	return processImage(raw, LogoSize, LogoSize, MaxStoredLogoBytes)
}

// ProcessBanner sniffs, bounds-checks, decodes, downscales to fit
// BannerMaxWidth x BannerMaxHeight, and re-encodes raw as a clean PNG with all
// metadata stripped.
func ProcessBanner(raw []byte) ([]byte, error) {
	return processImage(raw, BannerMaxWidth, BannerMaxHeight, MaxStoredBannerBytes)
}

func processImage(raw []byte, maxW, maxH, maxStored int) ([]byte, error) {
	if len(raw) == 0 {
		return nil, ErrInvalid
	}
	if len(raw) > MaxUploadBytes {
		return nil, ErrTooLarge
	}
	switch http.DetectContentType(raw) {
	case "image/png", "image/jpeg", "image/gif":
	default:
		return nil, ErrInvalid
	}

	decodeSem <- struct{}{}
	defer func() { <-decodeSem }()

	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, ErrInvalid
	}
	if format != "png" && format != "jpeg" && format != "gif" {
		return nil, ErrInvalid
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, ErrInvalid
	}
	if cfg.Width > MaxDimension || cfg.Height > MaxDimension || int64(cfg.Width)*int64(cfg.Height) > MaxPixels {
		return nil, ErrTooLarge
	}

	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, ErrInvalid
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || w > MaxDimension || h > MaxDimension || int64(w)*int64(h) > MaxPixels {
		return nil, ErrInvalid
	}

	outW, outH := fitRect(w, h, maxW, maxH)
	dst := resizeNRGBA(img, outW, outH)

	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, dst); err != nil {
		return nil, err
	}
	if buf.Len() > maxStored {
		return nil, ErrStoredTooLarge
	}
	return buf.Bytes(), nil
}

// fitRect scales (w, h) proportionally to fit inside maxW x maxH without
// upscaling small images.
func fitRect(w, h, maxW, maxH int) (int, int) {
	if w <= maxW && h <= maxH {
		return w, h
	}
	if int64(w)*int64(maxH) >= int64(h)*int64(maxW) {
		outH := int((int64(h)*int64(maxW) + int64(w)/2) / int64(w))
		if outH < 1 {
			outH = 1
		}
		if outH > maxH {
			outH = maxH
		}
		return maxW, outH
	}
	outW := int((int64(w)*int64(maxH) + int64(h)/2) / int64(h))
	if outW < 1 {
		outW = 1
	}
	if outW > maxW {
		outW = maxW
	}
	return outW, maxH
}

// resizeNRGBA converts img into a fresh NRGBA of size dstW x dstH using
// premultiplied area averaging when downscaling so logos stay crisp.
func resizeNRGBA(img image.Image, dstW, dstH int) *image.NRGBA {
	b := img.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	src := image.NewNRGBA(image.Rect(0, 0, srcW, srcH))
	draw.Draw(src, src.Bounds(), img, b.Min, draw.Src)
	if srcW == dstW && srcH == dstH {
		return src
	}

	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	scaleX := float64(srcW) / float64(dstW)
	scaleY := float64(srcH) / float64(dstH)
	for dy := 0; dy < dstH; dy++ {
		sy0 := int(float64(dy) * scaleY)
		sy1 := int(float64(dy+1) * scaleY)
		if sy1 <= sy0 {
			sy1 = sy0 + 1
		}
		if sy1 > srcH {
			sy1 = srcH
		}
		for dx := 0; dx < dstW; dx++ {
			sx0 := int(float64(dx) * scaleX)
			sx1 := int(float64(dx+1) * scaleX)
			if sx1 <= sx0 {
				sx1 = sx0 + 1
			}
			if sx1 > srcW {
				sx1 = srcW
			}
			var rSum, gSum, bSum, aSum, count uint64
			for sy := sy0; sy < sy1; sy++ {
				rowOff := sy * src.Stride
				for sx := sx0; sx < sx1; sx++ {
					off := rowOff + sx*4
					a := uint64(src.Pix[off+3])
					rSum += uint64(src.Pix[off]) * a
					gSum += uint64(src.Pix[off+1]) * a
					bSum += uint64(src.Pix[off+2]) * a
					aSum += a
					count++
				}
			}
			var c color.NRGBA
			if aSum > 0 {
				c = color.NRGBA{
					R: uint8((rSum + aSum/2) / aSum),
					G: uint8((gSum + aSum/2) / aSum),
					B: uint8((bSum + aSum/2) / aSum),
					A: uint8((aSum + count/2) / count),
				}
			}
			dst.SetNRGBA(dx, dy, c)
		}
	}
	return dst
}
