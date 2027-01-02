//go:build !windows

package services

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math/rand"
	"testing"
)

func noise(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	rand.Read(img.Pix)
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 255
	}
	return img
}

func encodeJPEG(t *testing.T, img image.Image) []byte {
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func mustCompress(t *testing.T, data []byte) CompressedImage {
	out, err := CompressImage(data)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(out.Data, []byte("RIFF")) || string(out.Data[8:12]) != "WEBP" {
		t.Fatal("not WebP")
	}
	return out
}

func TestCompressImageLargePhoto(t *testing.T) {
	src := encodeJPEG(t, noise(6000, 4000))
	out := mustCompress(t, src)
	if out.Width != 828 || out.Height != 552 {
		t.Errorf("size %dx%d", out.Width, out.Height)
	}
	t.Logf("6000x4000: %d -> %d bytes, q%d", len(src), len(out.Data), out.Quality)
}

// Noise that is not downscaled never reaches 50 KB: stop at the quality floor.
func TestCompressImageQualityFloor(t *testing.T) {
	out := mustCompress(t, encodeJPEG(t, noise(800, 800)))
	if out.Quality != 60 || len(out.Data) <= targetImageSize {
		t.Errorf("quality %d, %d bytes", out.Quality, len(out.Data))
	}
}

func TestCompressImageNoUpscaleAndAlpha(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 200, 100))
	img.Set(5, 5, color.NRGBA{255, 0, 0, 255})
	var b bytes.Buffer
	png.Encode(&b, img)
	out := mustCompress(t, b.Bytes())
	if out.Width != 200 || out.Height != 100 || out.Quality != 75 {
		t.Errorf("got %dx%d q%d", out.Width, out.Height, out.Quality)
	}
	// VP8X header: bit 4 of the flags byte = has alpha.
	if string(out.Data[12:16]) != "VP8X" || out.Data[20]&0x10 == 0 {
		t.Error("transparency lost")
	}
}

func TestCompressImageOrientation(t *testing.T) {
	// Splice an EXIF APP1 with Orientation=6 (rotate 90°) into a 300x100 JPEG.
	tiff := []byte{'E', 'x', 'i', 'f', 0, 0, 'I', 'I', 42, 0, 8, 0, 0, 0, 1, 0, 0x12, 0x01, 3, 0, 1, 0, 0, 0, 6, 0, 0, 0, 0, 0, 0, 0}
	src := encodeJPEG(t, noise(300, 100))
	app1 := binary.BigEndian.AppendUint16([]byte{0xFF, 0xE1}, uint16(len(tiff)+2))
	data := append(append(append([]byte{}, src[:2]...), append(app1, tiff...)...), src[2:]...)
	out := mustCompress(t, data)
	if out.Width != 100 || out.Height != 300 {
		t.Errorf("not rotated: %dx%d", out.Width, out.Height)
	}
}

func TestCompressImageRejects(t *testing.T) {
	if _, err := CompressImage([]byte("\xFF\xD8\xFFnot really a jpeg")); !errors.Is(err, ErrInvalidImage) {
		t.Errorf("garbage: %v", err)
	}
	var b bytes.Buffer
	png.Encode(&b, image.NewGray(image.Rect(0, 0, 8000, 7000)))
	if _, err := CompressImage(b.Bytes()); !errors.Is(err, ErrImageTooLarge) {
		t.Errorf("56MP: %v", err)
	}
}
