package services

import "errors"

const (
	// MaxImageWidth is the widest the storefront ever requests (client/src/lib/utils.ts img()).
	MaxImageWidth   = 828
	MaxImagePixels  = 50_000_000
	targetImageSize = 50 * 1024
)

// Quality steps tried in order until the result fits targetImageSize; the last
// one is accepted whatever its size.
var webpQualities = []int{75, 70, 65, 60}

var (
	ErrInvalidImage          = errors.New("invalid image")
	ErrImageTooLarge         = errors.New("image dimensions are too large")
	ErrAnimatedImage         = errors.New("animated image")
	ErrCompressorUnavailable = errors.New("image compressor is not available on this platform")
)

type CompressedImage struct {
	Data          []byte
	Width, Height int
	Quality       int
}

func stepQuality(encode func(quality int) (CompressedImage, error)) (out CompressedImage, err error) {
	for _, q := range webpQualities {
		if out, err = encode(q); err != nil || len(out.Data) <= targetImageSize {
			break
		}
	}
	return out, err
}
