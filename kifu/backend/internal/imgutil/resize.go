package imgutil

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"

	"github.com/HugoSmits86/nativewebp"
	"golang.org/x/image/draw"
)

// EncodeToWebP encodes an image into lossless WebP (VP8L) format using pure Go.
func EncodeToWebP(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := nativewebp.Encode(&buf, img, nil); err != nil {
		return nil, fmt.Errorf("failed to encode webp: %w", err)
	}
	return buf.Bytes(), nil
}

// CompressToWebP decodes an image, downscales it to maxWidth if its width exceeds maxWidth (maintaining aspect ratio),
// and compresses it as a lossless WebP.
func CompressToWebP(srcData []byte, maxWidth int) ([]byte, error) {
	srcImg, err := decodeImage(srcData)
	if err != nil {
		return nil, err
	}

	bounds := srcImg.Bounds()
	srcW := bounds.Dx()
	srcH := bounds.Dy()
	if srcW <= 0 || srcH <= 0 {
		return nil, fmt.Errorf("invalid image bounds: %v", bounds)
	}

	targetW := srcW
	targetH := srcH
	if maxWidth > 0 && srcW > maxWidth {
		targetW = maxWidth
		targetH = (srcH * maxWidth) / srcW
		if targetH <= 0 {
			targetH = 1
		}
	}

	finalImg := srcImg
	if targetW != srcW || targetH != srcH {
		dstImg := image.NewRGBA(image.Rect(0, 0, targetW, targetH))
		draw.CatmullRom.Scale(dstImg, dstImg.Bounds(), srcImg, bounds, draw.Over, nil)
		finalImg = dstImg
	}

	return EncodeToWebP(finalImg)
}

const (
	maxImageDimension = 4096
	maxImagePixels    = 16 * 1024 * 1024
)

func checkImageBounds(w, h int) error {
	if w <= 0 || h <= 0 || w > maxImageDimension || h > maxImageDimension || int64(w)*int64(h) > maxImagePixels {
		return fmt.Errorf("image dimensions exceed allowed limits: %dx%d", w, h)
	}
	return nil
}

func decodeImage(srcData []byte) (image.Image, error) {
	contentType := detectContentType(srcData)
	switch contentType {
	case "image/png":
		cfg, err := png.DecodeConfig(bytes.NewReader(srcData))
		if err != nil {
			return nil, fmt.Errorf("failed to decode png config: %w", err)
		}
		if err := checkImageBounds(cfg.Width, cfg.Height); err != nil {
			return nil, err
		}
		img, err := png.Decode(bytes.NewReader(srcData))
		if err != nil {
			return nil, fmt.Errorf("failed to decode png: %w", err)
		}
		return img, nil
	case "image/jpeg":
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(srcData))
		if err != nil {
			return nil, fmt.Errorf("failed to decode jpeg config: %w", err)
		}
		if err := checkImageBounds(cfg.Width, cfg.Height); err != nil {
			return nil, err
		}
		img, err := jpeg.Decode(bytes.NewReader(srcData))
		if err != nil {
			return nil, fmt.Errorf("failed to decode jpeg: %w", err)
		}
		return img, nil
	case "image/webp":
		img, err := nativewebp.Decode(bytes.NewReader(srcData))
		if err != nil {
			return nil, fmt.Errorf("failed to decode webp: %w", err)
		}
		return img, nil
	default:
		cfg, _, err := image.DecodeConfig(bytes.NewReader(srcData))
		if err != nil {
			return nil, fmt.Errorf("failed to decode image config: %w", err)
		}
		if err := checkImageBounds(cfg.Width, cfg.Height); err != nil {
			return nil, err
		}
		img, _, err := image.Decode(bytes.NewReader(srcData))
		if err != nil {
			return nil, fmt.Errorf("failed to decode image: %w", err)
		}
		return img, nil
	}
}

func detectContentType(data []byte) string {
	if len(data) >= 8 && bytes.Equal(data[:8], []byte("\x89PNG\r\n\x1a\n")) {
		return "image/png"
	}
	if len(data) >= 3 && bytes.Equal(data[:3], []byte("\xff\xd8\xff")) {
		return "image/jpeg"
	}
	if len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")) {
		return "image/webp"
	}
	return ""
}
