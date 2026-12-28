package controllers

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/chtiwa/dzbazar-server/initializers"
	"github.com/chtiwa/dzbazar-server/models"
	"github.com/chtiwa/dzbazar-server/services"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const (
	maxRefImageBytes = 10 << 20 // 10 MB
	maxRefImages     = 3        // the smallest per-model limit we offer

	// Super-admin kill switch for AI landing pages, off since migration 00080.
	flagAILanding = "ai_landing_enabled"
	// Same for the standalone image tool, off since migration 00081.
	flagAIImageTool = "ai_image_tool_enabled"
)

func currentUserID(c *gin.Context) *uuid.UUID {
	if u, ok := c.Get("user"); ok {
		if userData, ok := u.(models.User); ok {
			return &userData.ID
		}
	}
	return nil
}

// GenerateAIImage generates one image from a free-text prompt and an
// optional reference photo, for both the first generation and any later
// regenerate — same action, same endpoint. The reference photo is never
// persisted server-side: it lives in memory for this one outbound AI call
// and is discarded when the request returns. The prompt is moderated (via
// services.ModerateImagePrompt) before the paid image-gen call runs, on
// every call, so a regenerate is re-checked exactly like a first generate.
func GenerateAIImage(c *gin.Context) {
	shopID, err := uuid.Parse(c.Param("shopId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid shop ID"})
		return
	}

	prompt := strings.TrimSpace(c.PostForm("prompt"))
	if prompt == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "prompt is required"})
		return
	}

	model := services.AIImageModel(c.PostForm("model"))
	if model == "" {
		model = services.AIImageModelPro
	}
	if !model.Valid() {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid model"})
		return
	}
	if utf8.RuneCountInString(prompt) > services.MaxImagePromptRunes {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": fmt.Sprintf("prompt must be at most %d characters", services.MaxImagePromptRunes)})
		return
	}

	// "9:16" = landing page image: returned as the model produced it, the
	// browser does the (lossy) compression. "" = the standalone image tool.
	aspectRatio := c.PostForm("aspectRatio")
	if aspectRatio != "" && aspectRatio != "9:16" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid aspect ratio"})
		return
	}

	flag := flagAIImageTool
	if aspectRatio != "" {
		flag = flagAILanding
	}
	if !services.IsFeatureEnabled(flag) {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "This feature is currently disabled", "code": "FEATURE_DISABLED"})
		return
	}

	var files []*multipart.FileHeader
	if form, ferr := c.MultipartForm(); ferr == nil {
		files = form.File["image"]
	}
	if len(files) > maxRefImages {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": fmt.Sprintf("at most %d reference images", maxRefImages)})
		return
	}
	var refs []services.ReferenceImage
	for _, fh := range files {
		if fh.Size > maxRefImageBytes {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "reference image must be at most 10 MB"})
			return
		}
		contentType := fh.Header.Get("Content-Type")
		if !strings.HasPrefix(contentType, "image/") {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "only image files are allowed"})
			return
		}
		src, oerr := fh.Open()
		if oerr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "failed to read uploaded image"})
			return
		}
		data, rerr := io.ReadAll(src)
		src.Close()
		if rerr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "failed to read uploaded image"})
			return
		}
		// Held in memory for the one outbound call, never written anywhere.
		refs = append(refs, services.ReferenceImage{Bytes: data, MimeType: contentType})
	}

	if err := services.ModerateImagePrompt(prompt); err != nil {
		var rejected services.PromptRejectedError
		if errors.As(err, &rejected) {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": rejected.Reason, "code": "PROMPT_REJECTED"})
			return
		}
		if errors.Is(err, services.ErrAIUnconfigured) {
			c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "Image generation is not configured"})
			return
		}
		RespondError(c, http.StatusBadGateway, "Failed to verify prompt", err)
		return
	}

	release, ok := reserveAICredits(c, shopID, services.AIImageModelCredits[model])
	if !ok {
		return
	}
	defer release()

	image, mimeType, err := services.GenerateToolImage(prompt, refs, aspectRatio, model)
	if err != nil {
		if errors.Is(err, services.ErrAIUnconfigured) {
			c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "Image generation is not configured"})
			return
		}
		c.JSON(http.StatusBadGateway, gin.H{"success": false, "message": "Failed to generate image"})
		return
	}

	if aspectRatio == "" {
		webp, err := services.ToWebP(image)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "Failed to compress generated image"})
			return
		}
		image, mimeType = webp, "image/webp"
	}

	// Log error but don't fail the response — the merchant already has their
	// image; a failed usage-row write shouldn't cost them the result.
	if err := services.RecordAiImageToolUsage(shopID, currentUserID(c), prompt, string(model)); err != nil {
		fmt.Printf("failed to record AI image tool usage for shop %s: %v\n", shopID, err)
	}

	dataURL := "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(image)
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "Image generated successfully", "data": dataURL})
}

// GenerateLandingPrompts has the text model write one image prompt per
// requested slot from the product's own data. Not billed: a cheap text call,
// rate limited, and only for plans that still have AI credits.
func GenerateLandingPrompts(c *gin.Context) {
	if !services.IsFeatureEnabled(flagAILanding) {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "This feature is currently disabled", "code": "FEATURE_DISABLED"})
		return
	}
	shopID, err := uuid.Parse(c.Param("shopId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid shop ID"})
		return
	}
	var body struct {
		ProductID uuid.UUID `json:"productId" binding:"required"`
		Slots     []string  `json:"slots" binding:"required,min=1,max=10,dive,oneof=hero colors lifestyle offer trust custom"`
		Notes     string    `json:"notes" binding:"max=2000"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid request"})
		return
	}

	var product models.Product
	if err := initializers.DB.
		Where("id = ? AND shop_id = ?", body.ProductID, shopID).
		Preload("Variants.VariantItems").
		First(&product).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "Product not found"})
		return
	}

	release, ok := reserveAICredits(c, shopID, 1)
	if !ok {
		return
	}
	defer release()

	prompts, err := services.WriteLandingPrompts(product, body.Slots, body.Notes)
	if err != nil {
		if errors.Is(err, services.ErrAIUnconfigured) {
			c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "AI is not configured"})
			return
		}
		RespondError(c, http.StatusBadGateway, "Failed to write prompts", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "Prompts written", "data": prompts})
}
