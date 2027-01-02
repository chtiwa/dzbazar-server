package controllers

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/chtiwa/dzbazar-server/initializers"
	"github.com/chtiwa/dzbazar-server/models"
	"github.com/chtiwa/dzbazar-server/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// CompressImageTool converts one uploaded image to WebP and returns it inline.
// Nothing is stored.
func CompressImageTool(c *gin.Context) {
	fh, err := c.FormFile("image")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": errImageUploadMsg})
		return
	}
	src, _, err := openImageUpload(fh, maxImageUploadBytes)
	if err != nil {
		if !respondIfInvalidImage(c, err) {
			RespondError(c, http.StatusBadRequest, "Failed to read uploaded image", err)
		}
		return
	}
	defer src.Close()
	data, err := io.ReadAll(src)
	if err != nil {
		RespondError(c, http.StatusBadRequest, "Failed to read uploaded image", err)
		return
	}

	out, err := services.CompressImage(data)
	switch {
	case errors.Is(err, services.ErrInvalidImage), errors.Is(err, services.ErrImageTooLarge):
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": errImageUploadMsg})
		return
	case errors.Is(err, services.ErrAnimatedImage):
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Animated images are not supported", "code": "ANIMATED"})
		return
	case errors.Is(err, services.ErrCompressorUnavailable):
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "Image compression is not available on this server"})
		return
	case err != nil:
		RespondError(c, http.StatusInternalServerError, "Failed to compress image", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "message": "Image compressed", "data": gin.H{
		"image":        "data:image/webp;base64," + base64.StdEncoding.EncodeToString(out.Data),
		"originalSize": len(data),
		"size":         len(out.Data),
		"width":        out.Width,
		"height":       out.Height,
	}})
}

// GenerateAdTextTool writes Meta or TikTok ad copy in Arabic from a product's
// title and description. Billed like a product description.
func GenerateAdTextTool(c *gin.Context) {
	shopID, err := uuid.Parse(c.Param("shopId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid shop ID"})
		return
	}
	var body struct {
		ProductID uuid.UUID `json:"productId" binding:"required"`
		Platform  string    `json:"platform" binding:"required"`
		Language  string    `json:"language" binding:"required"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || !services.ValidAdRequest(body.Platform, body.Language) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid request"})
		return
	}
	var product models.Product
	if err := initializers.DB.Where("id = ? AND shop_id = ?", body.ProductID, shopID).First(&product).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "Product not found"})
		return
	}

	release, ok := reserveAICredits(c, shopID, services.CreditCostDescription)
	if !ok {
		return
	}
	defer release()

	texts, usage, err := services.GenerateAdText(product, body.Platform, body.Language)
	if err != nil {
		if errors.Is(err, services.ErrAIUnconfigured) {
			c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "AI is not configured"})
			return
		}
		RespondError(c, http.StatusBadGateway, "Failed to generate ad text", err)
		return
	}
	// Don't fail the response over a usage row: the merchant already has the text.
	if err := services.RecordAiDescriptionUsage(shopID, currentUserID(c), usage); err != nil {
		fmt.Printf("failed to record ad text usage for shop %s: %v\n", shopID, err)
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "Ad text generated", "data": texts})
}
