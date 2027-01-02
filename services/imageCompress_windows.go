package services

// Local Windows dev has no libvips: uploads keep the original file and the
// compressor tool returns 503. Production builds from the Dockerfile.
func CompressImage([]byte) (CompressedImage, error) {
	return CompressedImage{}, ErrCompressorUnavailable
}
