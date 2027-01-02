//go:build !windows

package services

import (
	"fmt"
	"sync"

	"github.com/davidbyttow/govips/v2/vips"
)

var (
	vipsOnce  sync.Once
	vipsStart error
	// ponytail: 2 encodes at a time, caps memory on a small instance.
	vipsSlots = make(chan struct{}, 2)
)

// CompressImage converts JPEG/PNG/WebP bytes to lossy WebP, upright, at most
// MaxImageWidth wide, never upscaled, alpha kept, metadata (GPS) stripped.
// The caller must have checked the magic bytes.
func CompressImage(data []byte) (CompressedImage, error) {
	vipsOnce.Do(func() {
		vips.LoggingSettings(nil, vips.LogLevelError)
		vipsStart = vips.Startup(&vips.Config{ConcurrencyLevel: 1})
	})
	if vipsStart != nil {
		return CompressedImage{}, vipsStart
	}
	vipsSlots <- struct{}{}
	defer func() { <-vipsSlots }()

	// Header read only: reject before any pixel is decoded.
	head, err := vips.NewImageFromBuffer(data)
	if err != nil {
		return CompressedImage{}, fmt.Errorf("%w: %v", ErrInvalidImage, err)
	}
	pixels, pages := head.Width()*head.Height(), head.Pages()
	head.Close()
	if pixels > MaxImagePixels {
		return CompressedImage{}, ErrImageTooLarge
	}
	if pages > 1 {
		return CompressedImage{}, ErrAnimatedImage
	}

	// ponytail: decodes again per quality step (max 4); cache the pixels if it shows up in profiles.
	return stepQuality(func(quality int) (CompressedImage, error) {
		img, err := vips.NewThumbnailWithSizeFromBuffer(data, MaxImageWidth, 10_000_000, vips.InterestingNone, vips.SizeDown)
		if err != nil {
			return CompressedImage{}, err
		}
		defer img.Close()
		// Converts wide-gamut phone photos to sRGB before the profile is stripped.
		if err := img.OptimizeICCProfile(); err != nil {
			return CompressedImage{}, err
		}
		params := vips.NewWebpExportParams()
		params.Quality, params.Lossless, params.StripMetadata = quality, false, true
		out, _, err := img.ExportWebp(params)
		if err != nil {
			return CompressedImage{}, err
		}
		return CompressedImage{Data: out, Width: img.Width(), Height: img.Height(), Quality: quality}, nil
	})
}
