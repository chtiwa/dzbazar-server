package controllers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/chtiwa/dzbazar-server/initializers"
	"github.com/chtiwa/dzbazar-server/services"
)

// prepareProductImage picks what to store. Only an invalid or oversized file is
// rejected: any other compressor problem keeps the original, so a merchant's
// product save never breaks. Animated images are kept as they are.
func prepareProductImage(data []byte, contentType, filename string) ([]byte, string, string, error) {
	if contentType == "image/gif" {
		return data, contentType, filename, nil
	}
	out, err := services.CompressImage(data)
	switch {
	case errors.Is(err, services.ErrInvalidImage), errors.Is(err, services.ErrImageTooLarge):
		return nil, "", "", errInvalidImageUpload
	case errors.Is(err, services.ErrAnimatedImage):
		return data, contentType, filename, nil
	case err != nil:
		log.Printf("image compression skipped for %q: %v", filename, err)
		return data, contentType, filename, nil
	}
	return out.Data, "image/webp", strings.TrimSuffix(filename, filepath.Ext(filename)) + ".webp", nil
}

// uploadProductImage validates, compresses and stores one product image under
// prefix, returning its object key.
func uploadProductImage(file *multipart.FileHeader, prefix string) (string, error) {
	src, contentType, err := openImageUpload(file, maxImageUploadBytes)
	if err != nil {
		return "", err
	}
	defer src.Close()
	data, err := io.ReadAll(src)
	if err != nil {
		return "", err
	}
	data, contentType, name, err := prepareProductImage(data, contentType, filepath.Base(file.Filename))
	if err != nil {
		return "", err
	}

	key := fmt.Sprintf("%s/%d_%s", prefix, time.Now().UnixNano(), name)
	_, err = initializers.S3Client.PutObject(context.Background(), &s3.PutObjectInput{
		Bucket:       aws.String(os.Getenv("B2_BUCKET_NAME")),
		Key:          aws.String(key),
		Body:         bytes.NewReader(data),
		ContentType:  aws.String(contentType),
		CacheControl: aws.String("public, max-age=31536000, immutable"),
	})
	return key, err
}
