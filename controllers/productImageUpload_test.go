//go:build !windows

package controllers

import (
	"bytes"
	"errors"
	"image"
	"image/color/palette"
	"image/jpeg"
	"image/png"
	"testing"
)

func TestPrepareProductImage(t *testing.T) {
	var jpg, gifLike, huge bytes.Buffer
	jpeg.Encode(&jpg, image.NewGray(image.Rect(0, 0, 2000, 1000)), nil)
	png.Encode(&gifLike, image.NewPaletted(image.Rect(0, 0, 2, 2), palette.Plan9))
	png.Encode(&huge, image.NewGray(image.Rect(0, 0, 8000, 7000)))

	data, ct, name, err := prepareProductImage(jpg.Bytes(), "image/jpeg", "صورة 1.JPG")
	if err != nil || ct != "image/webp" || name != "صورة 1.webp" || !bytes.HasPrefix(data, []byte("RIFF")) {
		t.Errorf("jpeg: %s %q %v", ct, name, err)
	}
	// GIFs pass through untouched so animations survive.
	if data, ct, name, err := prepareProductImage(gifLike.Bytes(), "image/gif", "a.gif"); err != nil || ct != "image/gif" || name != "a.gif" || !bytes.Equal(data, gifLike.Bytes()) {
		t.Errorf("gif: %s %q %v", ct, name, err)
	}
	for _, bad := range [][]byte{[]byte("\xFF\xD8\xFFbroken"), huge.Bytes()} {
		if _, _, _, err := prepareProductImage(bad, "image/jpeg", "x.jpg"); !errors.Is(err, errInvalidImageUpload) {
			t.Errorf("want rejection, got %v", err)
		}
	}
}
