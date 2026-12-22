package controllers

import (
	"context"
	"net/http"
	"os"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/chtiwa/dzbazar-server/initializers"
	"github.com/chtiwa/dzbazar-server/models"
	"github.com/chtiwa/dzbazar-server/services"
	"github.com/chtiwa/dzbazar-server/utils"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const maxBulkDelete = 500

type bulkDeleteInput struct {
	IDs []string `json:"ids" binding:"required,min=1"`
}

// parseBulkDelete reads :shopId + {ids:[...]}; it answers the error itself and returns ok=false.
func parseBulkDelete(c *gin.Context) (shopID uuid.UUID, ids []uuid.UUID, ok bool) {
	shopID, err := uuid.Parse(c.Param("shopId"))
	if err != nil {
		RespondError(c, http.StatusBadRequest, "Invalid shop ID", err)
		return
	}
	var body bulkDeleteInput
	if err := c.ShouldBindJSON(&body); err != nil || len(body.IDs) > maxBulkDelete {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "ids required (max 500)"})
		return
	}
	for _, s := range body.IDs {
		id, err := uuid.Parse(s)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid ID: " + s})
			return
		}
		ids = append(ids, id)
	}
	return shopID, ids, true
}

// bulkDeleteSimple soft-deletes shop-owned rows of `model` by id; after() runs once on success.
func bulkDeleteSimple(c *gin.Context, model interface{}, label string, after func(shopID uuid.UUID, ids []uuid.UUID)) {
	shopID, ids, ok := parseBulkDelete(c)
	if !ok {
		return
	}
	res := initializers.DB.Where("id IN ? AND shop_id = ?", ids, shopID).Delete(model)
	if res.Error != nil {
		RespondError(c, http.StatusInternalServerError, "Failed to delete "+label, res.Error)
		return
	}
	if after != nil {
		after(shopID, ids)
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": label + " deleted", "deleted": res.RowsAffected})
}

func BulkDeleteProductsByShop(c *gin.Context) {
	bulkDeleteSimple(c, &models.Product{}, "products", func(shopID uuid.UUID, ids []uuid.UUID) {
		for _, id := range ids {
			InvalidateProductCaches(id, shopID)
		}
	})
}

func BulkDeleteCoupons(c *gin.Context) { bulkDeleteSimple(c, &models.Coupon{}, "coupons", nil) }
func BulkDeleteOffers(c *gin.Context)  { bulkDeleteSimple(c, &models.Offer{}, "offers", nil) }
func BulkDeletePixels(c *gin.Context)  { bulkDeleteSimple(c, &models.Pixel{}, "pixels", nil) }
func BulkDeleteAbandonedLeads(c *gin.Context) {
	bulkDeleteSimple(c, &models.AbandonedLead{}, "leads", nil)
}

// BulkDeleteLandingPagesByShop mirrors DeleteLandingPageByShop: delete rows, then B2 images + caches.
func BulkDeleteLandingPagesByShop(c *gin.Context) {
	shopID, ids, ok := parseBulkDelete(c)
	if !ok {
		return
	}
	var owned []uuid.UUID
	initializers.DB.Model(&models.LandingPage{}).Where("id IN ? AND shop_id = ?", ids, shopID).Pluck("id", &owned)
	if len(owned) == 0 {
		c.JSON(http.StatusOK, gin.H{"success": true, "message": "nothing to delete", "deleted": 0})
		return
	}
	var images []models.LandingPageImage
	initializers.DB.Where("landing_page_id IN ?", owned).Find(&images)

	res := initializers.DB.Where("id IN ? AND shop_id = ?", owned, shopID).Delete(&models.LandingPage{})
	if res.Error != nil {
		RespondError(c, http.StatusInternalServerError, "Failed to delete landing pages", res.Error)
		return
	}

	bucket := os.Getenv("B2_BUCKET_NAME")
	for _, img := range images {
		if key := utils.ExtractB2KeyFromURL(img.URL); key != "" {
			_, _ = initializers.S3Client.DeleteObject(context.Background(), &s3.DeleteObjectInput{
				Bucket: aws.String(bucket), Key: aws.String(key),
			})
		}
	}
	for _, id := range owned {
		services.InvalidateLandingPageCaches(shopID, id)
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "Landing pages deleted", "deleted": res.RowsAffected})
}

// BulkDeleteClientsByShop skips clients that have orders (same rule as the single delete) and reports how many.
func BulkDeleteClientsByShop(c *gin.Context) {
	shopID, ids, ok := parseBulkDelete(c)
	if !ok {
		return
	}
	res := initializers.DB.
		Where("id IN ? AND shop_id = ?", ids, shopID).
		// Unscoped: soft-deleted orders still hold the FK.
		Where("NOT EXISTS (SELECT 1 FROM orders o WHERE o.client_id = clients.id)").
		Delete(&models.Client{})
	if res.Error != nil {
		RespondError(c, http.StatusInternalServerError, "Failed to delete clients", res.Error)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true, "message": "Clients deleted",
		"deleted": res.RowsAffected, "skipped": int64(len(ids)) - res.RowsAffected,
	})
}
