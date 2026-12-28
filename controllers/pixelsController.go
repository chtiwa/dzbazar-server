package controllers

import (
	"errors"
	"net/http"
	"strings"

	"github.com/chtiwa/dzbazar-server/initializers"
	"github.com/chtiwa/dzbazar-server/models"
	"github.com/chtiwa/dzbazar-server/services"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type CreatePixelInput struct {
	Platform    string `json:"platform" binding:"required"`
	Title       string `json:"title" binding:"required"`
	PixelID     string `json:"pixelId" binding:"required"`
	AccessToken string `json:"accessToken"`
	CapiSendOn  string `json:"capiSendOn"`
}

type UpdatePixelInput struct {
	Title       *string `json:"title"`
	PixelID     *string `json:"pixelId"`
	IsActive    *bool   `json:"isActive"`
	AccessToken *string `json:"accessToken"`
	ClearToken  *bool   `json:"clearToken"`
	CapiSendOn  *string `json:"capiSendOn"`
}

// validCapiSendOn: which orders feed Meta CAPI Purchase (see orderEvents.go).
var validCapiSendOn = map[string]bool{"all": true, "confirmed": true, "delivered": true}

// pixelResponse is the AccessToken-free projection of models.Pixel returned
// by every handler in this file — same reasoning as IndexActivePixelByShop's
// existing whitelist below: the plaintext third-party API token never
// belongs in an HTTP response.
type pixelResponse struct {
	ID             uuid.UUID `json:"id"`
	ShopID         uuid.UUID `json:"shopId"`
	Platform       string    `json:"platform"`
	Title          string    `json:"title"`
	PixelID        string    `json:"pixelId"`
	HasAccessToken bool      `json:"hasAccessToken"`
	IsActive       bool      `json:"isActive"`
	CapiSendOn     string    `json:"capiSendOn"`
}

func toPixelResponse(p models.Pixel) pixelResponse {
	return pixelResponse{
		ID:             p.ID,
		ShopID:         p.ShopID,
		Platform:       p.Platform,
		Title:          p.Title,
		PixelID:        p.PixelID,
		HasAccessToken: p.HasAccessToken,
		IsActive:       p.IsActive,
		CapiSendOn:     p.CapiSendOn,
	}
}

func toPixelResponses(pixels []models.Pixel) []pixelResponse {
	out := make([]pixelResponse, 0, len(pixels))
	for _, p := range pixels {
		out = append(out, toPixelResponse(p))
	}
	return out
}

func GetPixelsByShop(c *gin.Context) {
	shopID, err := uuid.Parse(c.Param("shopId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Invalid shop ID",
		})
		return
	}

	platform := strings.ToLower(strings.TrimSpace(c.Query("platform")))

	var pixels []models.Pixel
	query := initializers.DB.Where("shop_id = ?", shopID)

	if platform != "" {
		query = query.Where("platform = ?", platform)
	}

	if err := query.Order("created_at DESC").Find(&pixels).Error; err != nil {
		RespondError(c, http.StatusInternalServerError, "Failed to retrieve pixels", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"count":   len(pixels),
		"data":    toPixelResponses(pixels),
	})
}

func IndexPixel(c *gin.Context) {
	shopID, err := uuid.Parse(c.Param("shopId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Invalid shop ID",
		})
		return
	}

	pixelID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Invalid pixel ID",
		})
		return
	}

	var pixel models.Pixel
	err = initializers.DB.
		Where("id = ? AND shop_id = ?", pixelID, shopID).
		First(&pixel).Error

	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{
				"success": false,
				"message": "Pixel not found",
			})
			return
		}

		RespondError(c, http.StatusInternalServerError, "Failed to retrieve pixel", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    toPixelResponse(pixel),
	})
}

func IndexActivePixelByShop(c *gin.Context) {
	shopID, err := uuid.Parse(c.Param("shopId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Invalid shop ID",
		})
		return
	}

	platform := strings.ToLower(strings.TrimSpace(c.Query("platform")))
	if platform == "" {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Platform is required",
		})
		return
	}

	if platform != "facebook" && platform != "tiktok" {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Unsupported platform",
		})
		return
	}

	var pixel models.Pixel
	err = initializers.DB.
		Where("shop_id = ? AND platform = ? AND is_active = ?", shopID, platform, true).
		Order("created_at DESC").
		First(&pixel).Error

	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{
			"success": false,
			"message": "Active pixel not found",
		})
		return
	}

	// Public endpoint — never expose the access token, only whether one is set.
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"platform":       pixel.Platform,
			"title":          pixel.Title,
			"pixelId":        pixel.PixelID,
			"isActive":       pixel.IsActive,
			"hasAccessToken": pixel.HasAccessToken,
		},
	})
}

func CreatePixel(c *gin.Context) {
	shopID, err := uuid.Parse(c.Param("shopId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Invalid shop ID",
		})
		return
	}

	var body CreatePixelInput
	if err := c.ShouldBindJSON(&body); err != nil {
		RespondError(c, http.StatusBadRequest, "Invalid request body", err)
		return
	}

	platform := strings.ToLower(strings.TrimSpace(body.Platform))
	title := strings.TrimSpace(body.Title)
	pixelID := strings.TrimSpace(body.PixelID)
	accessToken := strings.TrimSpace(body.AccessToken)

	if err := services.CheckPixelLimit(shopID, platform); err != nil {
		if errors.Is(err, services.ErrPlanLimitReached) {
			c.JSON(http.StatusForbidden, gin.H{
				"success": false,
				"message": "Pixel limit reached for your plan. Upgrade to add more pixels.",
				"code":    "PLAN_LIMIT_REACHED",
			})
			return
		}
		RespondError(c, http.StatusInternalServerError, "Failed to verify plan limits", err)
		return
	}

	encryptedAccessToken, err := services.EncryptPixelAccessToken(accessToken)
	if err != nil {
		RespondError(c, http.StatusInternalServerError, "Failed to secure access token", err)
		return
	}

	capiSendOn := strings.TrimSpace(body.CapiSendOn)
	if capiSendOn == "" {
		capiSendOn = "all"
	}
	if !validCapiSendOn[capiSendOn] {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid capiSendOn"})
		return
	}

	// New pixels start active and replace the previous one (one active per
	// shop + platform, same rule as UpdatePixel).
	pixel := models.Pixel{
		ShopID:         shopID,
		Platform:       platform,
		Title:          title,
		PixelID:        pixelID,
		HasAccessToken: accessToken != "",
		AccessToken:    encryptedAccessToken,
		IsActive:       true,
		CapiSendOn:     capiSendOn,
	}

	if err := initializers.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.Pixel{}).
			Where("shop_id = ? AND platform = ?", shopID, platform).
			Update("is_active", false).Error; err != nil {
			return err
		}
		return tx.Create(&pixel).Error
	}); err != nil {
		RespondError(c, http.StatusConflict, "Failed to create pixel. It may already exist for this shop.", err)
		return
	}

	c.JSON(http.StatusCreated, gin.H{
		"success": true,
		"message": "Pixel created successfully",
		"data":    toPixelResponse(pixel),
	})
}

func UpdatePixel(c *gin.Context) {
	shopID, err := uuid.Parse(c.Param("shopId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Invalid shop ID",
		})
		return
	}

	pixelID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Invalid pixel ID",
		})
		return
	}

	var input UpdatePixelInput
	if err := c.ShouldBindJSON(&input); err != nil {
		RespondError(c, http.StatusBadRequest, "Invalid request body", err)
		return
	}

	var pixel models.Pixel
	err = initializers.DB.
		Where("id = ? AND shop_id = ?", pixelID, shopID).
		First(&pixel).Error

	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{
				"success": false,
				"message": "Pixel not found",
			})
			return
		}

		RespondError(c, http.StatusInternalServerError, "Failed to load pixel", err)
		return
	}

	tx := initializers.DB.Begin()
	if tx.Error != nil {
		RespondError(c, http.StatusInternalServerError, "Failed to start transaction", tx.Error)
		return
	}

	updateData := map[string]interface{}{}

	if input.Title != nil {
		updateData["title"] = strings.TrimSpace(*input.Title)
	}

	if input.PixelID != nil {
		updateData["pixel_id"] = strings.TrimSpace(*input.PixelID)
	}

	if input.AccessToken != nil {
		cleanToken := strings.TrimSpace(*input.AccessToken)
		encryptedToken, err := services.EncryptPixelAccessToken(cleanToken)
		if err != nil {
			tx.Rollback()
			RespondError(c, http.StatusInternalServerError, "Failed to secure access token", err)
			return
		}
		updateData["access_token"] = encryptedToken
		updateData["has_access_token"] = cleanToken != ""
	}

	if input.CapiSendOn != nil {
		mode := strings.TrimSpace(*input.CapiSendOn)
		if !validCapiSendOn[mode] {
			tx.Rollback()
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid capiSendOn"})
			return
		}
		updateData["capi_send_on"] = mode
	}

	if input.ClearToken != nil && *input.ClearToken {
		updateData["access_token"] = ""
		updateData["has_access_token"] = false
	}

	if input.IsActive != nil {
		if *input.IsActive {
			// Deactivate other active pixels in same shop + platform
			if err := tx.Model(&models.Pixel{}).
				Where("shop_id = ? AND platform = ? AND id <> ?", pixel.ShopID, pixel.Platform, pixel.ID).
				Update("is_active", false).Error; err != nil {
				tx.Rollback()
				RespondError(c, http.StatusInternalServerError, "Failed to deactivate other pixels", err)
				return
			}

			updateData["is_active"] = true
		} else {
			updateData["is_active"] = false
		}
	}

	if len(updateData) == 0 {
		tx.Rollback()
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"message": "No changes provided",
			"data":    toPixelResponse(pixel),
		})
		return
	}

	if err := tx.Model(&pixel).Updates(updateData).Error; err != nil {
		tx.Rollback()
		RespondError(c, http.StatusInternalServerError, "Failed to update pixel", err)
		return
	}

	if err := tx.Commit().Error; err != nil {
		RespondError(c, http.StatusInternalServerError, "Failed to commit pixel update", err)
		return
	}

	if err := initializers.DB.First(&pixel, "id = ?", pixel.ID).Error; err != nil {
		RespondError(c, http.StatusInternalServerError, "Pixel updated but failed to reload record", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "Pixel updated successfully",
		"data":    toPixelResponse(pixel),
	})
}

func DeletePixel(c *gin.Context) {
	shopID, err := uuid.Parse(c.Param("shopId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Invalid shop ID",
		})
		return
	}

	pixelID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Invalid pixel ID",
		})
		return
	}

	var pixel models.Pixel
	err = initializers.DB.
		Where("id = ? AND shop_id = ?", pixelID, shopID).
		First(&pixel).Error

	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{
				"success": false,
				"message": "Pixel not found",
			})
			return
		}

		RespondError(c, http.StatusInternalServerError, "Failed to load pixel", err)
		return
	}

	if err := initializers.DB.Delete(&pixel).Error; err != nil {
		RespondError(c, http.StatusInternalServerError, "Failed to delete pixel", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "Pixel deleted successfully",
	})
}
