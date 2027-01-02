package controllers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/chtiwa/dzbazar-server/dto"
	"github.com/chtiwa/dzbazar-server/initializers"
	"github.com/chtiwa/dzbazar-server/models"
	"github.com/chtiwa/dzbazar-server/services"
	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type CreateShopInput struct {
	Name        string `form:"name" binding:"required"`
	Slug        string `form:"slug" binding:"required"`
	Description string `form:"description"`
}

type UpdateShopInput struct {
	Name         *string `form:"name"`
	Slug         *string `form:"slug"`
	Description  *string `form:"description"`
	Phone        *string `form:"phone"`
	Email        *string `form:"email"`
	Address      *string `form:"address"`
	FacebookURL  *string `form:"facebookUrl"`
	InstagramURL *string `form:"instagramUrl"`
	TiktokURL    *string `form:"tiktokUrl"`
	// IsActive intentionally not accepted here — it's the same column
	// super-admin suspension writes (services.UpdateShopStatus); a merchant
	// accepting it from settings.edit would let a suspended shop
	// un-suspend itself. See important.todo LAUNCH BLOCKER 6.

	BanIncognitoEnabled  *bool `form:"banIncognitoEnabled"`
	BanVpnEnabled        *bool `form:"banVpnEnabled"`
	BanDatacenterEnabled *bool `form:"banDatacenterEnabled"`
	BanFacebookIDEnabled *bool `form:"banFacebookIdEnabled"`
	BanTiktokIDEnabled   *bool `form:"banTiktokIdEnabled"`
	FreeDeliveryEnabled  *bool `form:"freeDeliveryEnabled"`
	CourierPricingEnabled  *bool `form:"courierPricingEnabled"`
	SimpleDashboardEnabled *bool `form:"simpleDashboardEnabled"`
	AutoAssignEnabled   *bool `form:"autoAssignEnabled"`
	OrderCooldownHours   *int  `form:"orderCooldownHours"`

	ReassignAfterMinutes  *int  `form:"reassignAfterMinutes"`
	ReassignWindowEnabled *bool `form:"reassignWindowEnabled"`
	ReassignWindowStart   *int  `form:"reassignWindowStart"`
	ReassignWindowEnd     *int  `form:"reassignWindowEnd"`
}

type MyShopResponse struct {
	Role string      `json:"role"`
	Shop models.Shop `json:"shop"`
}

// reserved for super admin
func GetShops(c *gin.Context) {}

func GetShopByID(c *gin.Context) {
	shopIDStr := c.Param("shopId")
	shopID, err := uuid.Parse(shopIDStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Invalid Shop ID parameter format",
		})
		return
	}

	var shop models.Shop
	if err := initializers.DB.Preload("LogoImage").First(&shop, "id = ?", shopID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{
				"success": false,
				"message": "Shop not found",
			})
			return
		}
		RespondError(c, http.StatusInternalServerError, "Failed to retrieve shop", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "Shop retrieved successfully",
		"data":    shop,
	})
}

func GetMyShops(c *gin.Context) {
	user, ok := c.Get("user")
	if !ok {
		c.JSON(http.StatusInternalServerError, gin.H{
			"success": false,
			"message": "Failed to retrieve authenticated session user",
		})
		return
	}

	userData, ok := user.(models.User)
	if !ok {
		c.JSON(http.StatusInternalServerError, gin.H{
			"success": false,
			"message": "Invalid session user structure context",
		})
		return
	}

	var memberships []models.ShopMember
	if err := initializers.DB.
		Preload("Shop").
		Preload("Shop.LogoImage").
		Where("user_id = ?", userData.ID).
		Find(&memberships).Error; err != nil {
		RespondError(c, http.StatusInternalServerError, "Failed to fetch user shop memberships", err)
		return
	}

	response := make([]MyShopResponse, 0, len(memberships))
	for _, membership := range memberships {
		response = append(response, MyShopResponse{
			Role: membership.Role,
			Shop: membership.Shop,
		})
	}

	// ponytail: same check createShop enforces, so UI and server can't disagree
	limitErr := services.CheckShopLimit(userData)
	blockReason := ""
	switch {
	case errors.Is(limitErr, services.ErrShopContactTaken):
		blockReason = "SHOP_CONTACT_TAKEN"
	case limitErr != nil:
		blockReason = "PLAN_LIMIT_REACHED"
	}

	c.JSON(http.StatusOK, gin.H{
		"success":         true,
		"message":         "User shops fetched successfully",
		"data":            response,
		"canCreateShop":   limitErr == nil,
		"shopBlockReason": blockReason,
	})
}

// reservedSlugs: top-level paths used by client/admin routes and infra files;
// a shop slug equal to one would shadow or be shadowed by them.
var reservedSlugs = map[string]bool{
	"api": true, "admin": true, "super-admin": true, "superadmin": true, "login": true, "logout": true,
	"register": true, "signup": true, "terms": true, "privacy": true, "shop-selection": true,
	"notifications": true, "dashboard": true, "orders": true, "users": true, "delivery-rates": true,
	"bureaux": true, "plans": true, "invoices": true, "settings": true, "pixels": true, "sheets": true,
	"clients": true, "products": true, "stock": true, "landing-pages": true, "ai-image": true,
	"experiments": true, "confirmatrices": true, "coupons": true, "offers": true, "thank-you": true,
	"favorites": true, "assets": true, "static": true, "favicon": true, "robots": true, "sitemap": true,
	"www": true, "app": true, "health": true, "ws": true,
}

const reservedSlugMessage = "This storefront URL slug is reserved, please choose another"

func IndexShopBySlug(c *gin.Context) {
	slug := strings.ToLower(strings.TrimSpace(c.Param("slug")))
	if slug == "" {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Shop slug is required",
		})
		return
	}

	var shop models.Shop
	err := initializers.DB.
		Preload("LogoImage").
		Where("slug = ?", slug).
		First(&shop).Error

	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{
				"success": false,
				"message": "Shop not found",
			})
			return
		}

		RespondError(c, http.StatusInternalServerError, "Failed to retrieve shop by slug", err)
		return
	}

	// A suspended shop must 404 like it doesn't exist, not just be filtered
	// out of the product list — this is the storefront's own entry point.
	if !shop.IsActive {
		c.JSON(http.StatusNotFound, gin.H{
			"success": false,
			"message": "Shop not found",
		})
		return
	}

	// LAUNCH BLOCKER 12: tells the client whether the checkout form should
	// even render — shop.IsActive is already known true above (the 404
	// branch caught the false case); the only other reason a shop can't take
	// orders right now is its own plan's order cap.
	acceptingOrders := services.HasOrderCapacity(shop.ID)

	response := dto.PublicShopResponse{
		ID:              shop.ID.String(),
		Slug:            shop.Slug,
		Name:            shop.Name,
		Description:     shop.Description,
		FacebookURL:     shop.FacebookURL,
		InstagramURL:    shop.InstagramURL,
		TiktokURL:       shop.TiktokURL,
		AcceptingOrders: acceptingOrders,
	}
	if shop.LogoImage != nil {
		response.LogoImage = &dto.ProductImageResponse{ID: shop.LogoImage.ID.String(), URL: shop.LogoImage.URL}
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "Shop retrieved successfully",
		"data":    response,
	})
}

func CreateShop(c *gin.Context) {
	user, ok := c.Get("user")
	if !ok {
		c.JSON(http.StatusInternalServerError, gin.H{
			"success": false,
			"message": "Failed to retrieve authenticated session user",
		})
		return
	}

	userData, ok := user.(models.User)
	if !ok {
		c.JSON(http.StatusInternalServerError, gin.H{
			"success": false,
			"message": "Invalid session user structure context",
		})
		return
	}

	if err := services.CheckShopLimit(userData); err != nil {
		if errors.Is(err, services.ErrPlanLimitReached) {
			c.JSON(http.StatusForbidden, gin.H{
				"success": false,
				"message": "You have reached the maximum number of shops allowed on your current plan.",
				"code":    "PLAN_LIMIT_REACHED",
			})
			return
		}
		if errors.Is(err, services.ErrShopContactTaken) {
			c.JSON(http.StatusConflict, gin.H{
				"success": false,
				"message": "This email or phone number is already linked to a shop on the free plan. Upgrade to create another shop.",
				"code":    "SHOP_CONTACT_TAKEN",
			})
			return
		}
		RespondError(c, http.StatusInternalServerError, "Failed to verify plan limits", err)
		return
	}

	var body CreateShopInput
	if err := c.ShouldBindWith(&body, binding.FormMultipart); err != nil {
		RespondError(c, http.StatusBadRequest, "Validation failed for request parameters", err)
		return
	}

	processedSlug := strings.ToLower(strings.TrimSpace(body.Slug))
	reg := regexp.MustCompile(`[^a-z0-9-]+`)
	processedSlug = reg.ReplaceAllString(processedSlug, "-")
	processedSlug = strings.Trim(processedSlug, "-")

	if len(processedSlug) < 3 {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "The slug must be at least 3 alphanumeric characters long after normalization",
		})
		return
	}
	if reservedSlugs[processedSlug] {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": reservedSlugMessage})
		return
	}

	description := strings.TrimSpace(body.Description)
	if len(description) > 200 {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Description cannot exceed 200 characters",
		})
		return
	}

	wilayas, err := services.GetWilayas()
	if err != nil {
		RespondError(c, http.StatusInternalServerError, "Failed to load static wilayas configuration", err)
		return
	}

	var uploadedLogoURL string

	file, err := c.FormFile("logoImage")
	if err == nil && file != nil {
		src, contentType, openErr := openImageUpload(file, maxImageUploadBytes)
		if openErr != nil {
			if !respondIfInvalidImage(c, openErr) {
				RespondError(c, http.StatusBadRequest, "Failed to open uploaded logo image", openErr)
			}
			return
		}
		defer src.Close()

		cleanFileName := filepath.Base(file.Filename)
		key := fmt.Sprintf("uploads/shops/%s/%d_%s", processedSlug, time.Now().UnixNano(), cleanFileName)

		bucketName := os.Getenv("B2_BUCKET_NAME")
		b2Region := os.Getenv("B2_REGION")
		b2PublicBaseURL := strings.TrimSpace(os.Getenv("B2_PUBLIC_BASE_URL"))

		_, putErr := initializers.S3Client.PutObject(context.TODO(), &s3.PutObjectInput{
			Bucket:        aws.String(bucketName),
			Key:           aws.String(key),
			Body:          src,
			ContentType:   aws.String(contentType),
			ContentLength: aws.Int64(file.Size),
		})
		if putErr != nil {
			RespondError(c, http.StatusInternalServerError, "Failed to upload shop logo image", putErr)
			return
		}

		if b2PublicBaseURL != "" {
			uploadedLogoURL = fmt.Sprintf("%s/%s", strings.TrimRight(b2PublicBaseURL, "/"), key)
		} else {
			uploadedLogoURL = fmt.Sprintf("https://%s.s3.%s.backblazeb2.com/%s", bucketName, b2Region, key)
		}
	}

	var shop models.Shop

	err = initializers.DB.Transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Model(&models.Shop{}).Where("slug = ?", processedSlug).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return gorm.ErrDuplicatedKey
		}

		shop = models.Shop{
			Name:        strings.TrimSpace(body.Name),
			Slug:        processedSlug,
			Description: description,
			OwnerID:     userData.ID,
			IsActive:    true,
			IsVerified:  false,
		}

		if err := tx.Omit("Owner", "Members", "Products", "Orders", "Clients", "LogoImage").Create(&shop).Error; err != nil {
			return err
		}

		if uploadedLogoURL != "" {
			logoImage := models.ShopLogoImage{
				ShopID: shop.ID,
				URL:    uploadedLogoURL,
			}

			if err := tx.Create(&logoImage).Error; err != nil {
				return err
			}

			shop.LogoImage = &logoImage
		}

		membership := models.ShopMember{
			ShopID: shop.ID,
			UserID: userData.ID,
			Role:   "owner",
		}
		if err := tx.Create(&membership).Error; err != nil {
			return err
		}

		rates := make([]models.DeliveryRate, 0, len(wilayas))
		for _, wilaya := range wilayas {
			rates = append(rates, models.DeliveryRate{
				ShopID:       shop.ID,
				WilayaID:     wilaya.ID,
				WilayaName:   wilaya.Name,
				IsActive:     wilaya.IsActive,
				HasDoorstep:  wilaya.HasDoorstep,
				DoorstepRate: wilaya.DoorstepRate,
				HasStopdesk:  wilaya.HasStopdesk,
				StopdeskRate: wilaya.StopdeskRate,
			})
		}

		if len(rates) > 0 {
			if err := tx.Create(&rates).Error; err != nil {
				return err
			}
		}

		// One stopdesk bureau per wilaya, named "Bureau {wilaya}", mirroring
		// the DeliveryRate seed directly above -- so a brand-new shop's order
		// form has a stopdesk option in every wilaya from minute one. The
		// owner renames or adds beside them on the /bureaux page. Migration
		// 00036 backfills the identical set for shops created before this.
		bureaux := make([]models.Bureau, 0, len(wilayas))
		for _, wilaya := range wilayas {
			bureaux = append(bureaux, models.Bureau{
				ShopID:   shop.ID,
				WilayaID: wilaya.ID,
				Name:     "Bureau " + wilaya.Name,
			})
		}

		if len(bureaux) > 0 {
			if err := tx.Create(&bureaux).Error; err != nil {
				return err
			}
		}

		var trialPlan models.Plan
		if err := tx.Where("name = ?", "Trial").First(&trialPlan).Error; err != nil {
			return err
		}
		start := time.Now()
		expires := start.AddDate(0, 0, 2)
		if err := tx.Create(&models.ShopSubscription{
			ShopID: shop.ID, PlanID: trialPlan.ID, StartedAt: start, ExpiresAt: &expires,
		}).Error; err != nil {
			return err
		}

		return nil
	})

	if err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			c.JSON(http.StatusConflict, gin.H{
				"success": false,
				"message": "This storefront URL slug is already taken by another merchant",
			})
			return
		}

		RespondError(c, http.StatusInternalServerError, "An unexpected error occurred while instantiating the workspace", err)
		return
	}

	c.JSON(http.StatusCreated, gin.H{
		"success": true,
		"message": "Shop workspace initialized successfully",
		"data":    shop,
	})
}

func UpdateShop(c *gin.Context) {
	shopIDStr := c.Param("shopId")
	shopID, err := uuid.Parse(shopIDStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Invalid Shop ID parameter format",
		})
		return
	}

	var input UpdateShopInput
	if err := c.ShouldBind(&input); err != nil {
		RespondError(c, http.StatusBadRequest, "Validation failed for request parameters", err)
		return
	}

	var shop models.Shop
	if err := initializers.DB.Preload("LogoImage").First(&shop, "id = ?", shopID).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			c.JSON(http.StatusNotFound, gin.H{
				"success": false,
				"message": "Shop workspace not found",
			})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{
			"success": false,
			"message": "Database tracking error",
		})
		return
	}

	updateData := make(map[string]interface{})

	if input.Name != nil {
		trimmedName := strings.TrimSpace(*input.Name)
		if trimmedName == "" {
			c.JSON(http.StatusBadRequest, gin.H{
				"success": false,
				"message": "Shop name cannot be empty",
			})
			return
		}
		updateData["name"] = trimmedName
	}

	if input.Description != nil {
		trimmedDescription := strings.TrimSpace(*input.Description)
		if len(trimmedDescription) > 200 {
			c.JSON(http.StatusBadRequest, gin.H{
				"success": false,
				"message": "Description cannot exceed 200 characters",
			})
			return
		}
		updateData["description"] = trimmedDescription
	}

	if input.Phone != nil {
		trimmedPhone := strings.TrimSpace(*input.Phone)
		if len(trimmedPhone) > 30 {
			c.JSON(http.StatusBadRequest, gin.H{
				"success": false,
				"message": "Phone number is too long",
			})
			return
		}
		updateData["phone"] = trimmedPhone
	}

	if input.Email != nil {
		trimmedEmail := strings.TrimSpace(*input.Email)
		if trimmedEmail != "" {
			if len(trimmedEmail) > 254 {
				c.JSON(http.StatusBadRequest, gin.H{
					"success": false,
					"message": "Email address is too long",
				})
				return
			}
			if _, parseErr := mail.ParseAddress(trimmedEmail); parseErr != nil {
				c.JSON(http.StatusBadRequest, gin.H{
					"success": false,
					"message": "Invalid email address",
				})
				return
			}
		}
		updateData["email"] = trimmedEmail
	}

	if input.Address != nil {
		trimmedAddress := strings.TrimSpace(*input.Address)
		if len(trimmedAddress) > 200 {
			c.JSON(http.StatusBadRequest, gin.H{
				"success": false,
				"message": "Address cannot exceed 200 characters",
			})
			return
		}
		updateData["address"] = trimmedAddress
	}

	socialFields := []struct {
		input  *string
		column string
		label  string
	}{
		{input.FacebookURL, "facebook_url", "Facebook"},
		{input.InstagramURL, "instagram_url", "Instagram"},
		{input.TiktokURL, "tiktok_url", "TikTok"},
	}
	for _, f := range socialFields {
		if f.input == nil {
			continue
		}
		trimmed := strings.TrimSpace(*f.input)
		if trimmed != "" {
			if len(trimmed) > 300 {
				c.JSON(http.StatusBadRequest, gin.H{
					"success": false,
					"message": fmt.Sprintf("%s link is too long", f.label),
				})
				return
			}
			parsed, parseErr := url.ParseRequestURI(trimmed)
			if parseErr != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
				c.JSON(http.StatusBadRequest, gin.H{
					"success": false,
					"message": fmt.Sprintf("Invalid %s link", f.label),
				})
				return
			}
		}
		updateData[f.column] = trimmed
	}

	if input.BanIncognitoEnabled != nil {
		updateData["ban_incognito_enabled"] = *input.BanIncognitoEnabled
	}
	if input.BanVpnEnabled != nil {
		updateData["ban_vpn_enabled"] = *input.BanVpnEnabled
	}
	if input.BanDatacenterEnabled != nil {
		updateData["ban_datacenter_enabled"] = *input.BanDatacenterEnabled
	}
	if input.BanFacebookIDEnabled != nil {
		updateData["ban_facebook_id_enabled"] = *input.BanFacebookIDEnabled
	}
	if input.BanTiktokIDEnabled != nil {
		updateData["ban_tiktok_id_enabled"] = *input.BanTiktokIDEnabled
	}
	if input.FreeDeliveryEnabled != nil {
		updateData["free_delivery_enabled"] = *input.FreeDeliveryEnabled
	}
	if input.CourierPricingEnabled != nil {
		updateData["courier_pricing_enabled"] = *input.CourierPricingEnabled
	}
	if input.SimpleDashboardEnabled != nil {
		updateData["simple_dashboard_enabled"] = *input.SimpleDashboardEnabled
	}
	if input.OrderCooldownHours != nil {
		h := *input.OrderCooldownHours
		if h < 0 || h > 720 {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "orderCooldownHours must be between 0 and 720"})
			return
		}
		updateData["order_cooldown_hours"] = h
	}
	if input.AutoAssignEnabled != nil {
		updateData["auto_assign_enabled"] = *input.AutoAssignEnabled
	}
	if input.ReassignAfterMinutes != nil {
		m := *input.ReassignAfterMinutes
		if m != 0 && (m < 5 || m > 1440) {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "reassignAfterMinutes must be 0 (off) or between 5 and 1440"})
			return
		}
		updateData["reassign_after_minutes"] = m
	}
	if input.ReassignWindowEnabled != nil {
		updateData["reassign_window_enabled"] = *input.ReassignWindowEnabled
	}
	if input.ReassignWindowStart != nil || input.ReassignWindowEnd != nil {
		if input.ReassignWindowStart == nil || input.ReassignWindowEnd == nil ||
			*input.ReassignWindowStart < 0 || *input.ReassignWindowStart > 23 ||
			*input.ReassignWindowEnd < 1 || *input.ReassignWindowEnd > 24 ||
			*input.ReassignWindowStart >= *input.ReassignWindowEnd {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Reassign window needs start (0-23) before end (1-24)"})
			return
		}
		updateData["reassign_window_start"] = *input.ReassignWindowStart
		updateData["reassign_window_end"] = *input.ReassignWindowEnd
	}

	if input.Slug != nil {
		processedSlug := strings.ToLower(strings.TrimSpace(*input.Slug))
		reg, _ := regexp.Compile("[^a-z0-9-]+")
		processedSlug = reg.ReplaceAllString(processedSlug, "-")
		processedSlug = strings.Trim(processedSlug, "-")

		if len(processedSlug) < 3 {
			c.JSON(http.StatusBadRequest, gin.H{
				"success": false,
				"message": "The slug must be at least 3 alphanumeric characters long after normalization",
			})
			return
		}

		if processedSlug != shop.Slug {
			if reservedSlugs[processedSlug] {
				c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": reservedSlugMessage})
				return
			}
			var count int64
			err := initializers.DB.Model(&models.Shop{}).
				Where("slug = ? AND id != ?", processedSlug, shop.ID).
				Count(&count).Error

			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{
					"success": false,
					"message": "Database tracking error",
				})
				return
			}

			if count > 0 {
				c.JSON(http.StatusConflict, gin.H{
					"success": false,
					"message": "This storefront URL slug is already taken by another merchant",
				})
				return
			}

			updateData["slug"] = processedSlug
		}
	}

	var uploadedLogoURL string
	file, err := c.FormFile("logoImage")
	if err == nil && file != nil {
		src, contentType, openErr := openImageUpload(file, maxImageUploadBytes)
		if openErr != nil {
			if !respondIfInvalidImage(c, openErr) {
				RespondError(c, http.StatusBadRequest, "Failed to open uploaded logo image", openErr)
			}
			return
		}
		defer src.Close()

		targetSlug := shop.Slug
		if slugVal, exists := updateData["slug"].(string); exists && slugVal != "" {
			targetSlug = slugVal
		}

		cleanFileName := filepath.Base(file.Filename)
		key := fmt.Sprintf("uploads/shops/%s/%d_%s", targetSlug, time.Now().UnixNano(), cleanFileName)

		bucketName := os.Getenv("B2_BUCKET_NAME")
		b2Region := os.Getenv("B2_REGION")
		b2PublicBaseURL := strings.TrimSpace(os.Getenv("B2_PUBLIC_BASE_URL"))

		_, putErr := initializers.S3Client.PutObject(context.TODO(), &s3.PutObjectInput{
			Bucket:        aws.String(bucketName),
			Key:           aws.String(key),
			Body:          src,
			ContentType:   aws.String(contentType),
			ContentLength: aws.Int64(file.Size),
		})
		if putErr != nil {
			RespondError(c, http.StatusInternalServerError, "Failed to upload shop logo image", putErr)
			return
		}

		if b2PublicBaseURL != "" {
			uploadedLogoURL = fmt.Sprintf("%s/%s", strings.TrimRight(b2PublicBaseURL, "/"), key)
		} else {
			uploadedLogoURL = fmt.Sprintf("https://%s.s3.%s.backblazeb2.com/%s", bucketName, b2Region, key)
		}
	}

	// Read before Updates(), which writes the new values back into shop.
	wasCourierPricing := shop.CourierPricingEnabled
	err = initializers.DB.Transaction(func(tx *gorm.DB) error {
		if len(updateData) > 0 {
			if err := tx.Model(&shop).Updates(updateData).Error; err != nil {
				return err
			}
		}

		if uploadedLogoURL != "" {
			var existingLogo models.ShopLogoImage
			logoErr := tx.Where("shop_id = ?", shop.ID).First(&existingLogo).Error

			if logoErr != nil {
				if logoErr == gorm.ErrRecordNotFound {
					newLogo := models.ShopLogoImage{
						ShopID: shop.ID,
						URL:    uploadedLogoURL,
					}
					if err := tx.Create(&newLogo).Error; err != nil {
						return err
					}
				} else {
					return logoErr
				}
			} else {
				if err := tx.Model(&existingLogo).Update("url", uploadedLogoURL).Error; err != nil {
					return err
				}
			}
		}

		return nil
	})

	if err != nil {
		RespondError(c, http.StatusInternalServerError, "Failed updating shop workspace parameters downstream", err)
		return
	}

	if input.FreeDeliveryEnabled != nil {
		invalidateDeliveryRatesCache(shopID)
	}
	if input.CourierPricingEnabled != nil {
		InvalidateDashboardCache(shopID)
		// Only on the off -> on switch; the settings form resends every field.
		if *input.CourierPricingEnabled && !wasCourierPricing {
			go backfillCourierFees(shopID)
		}
	}
	// Public product pages are cached under products:slug:<slug>:..., tracked
	// in the shop's index set; drop them so the old slug can't serve stale
	// data (or another shop's, once the slug is re-claimed).
	if _, slugChanged := updateData["slug"]; slugChanged {
		InvalidateProductCaches(uuid.Nil, shop.ID)
	}

	var updatedShop models.Shop
	if err := initializers.DB.Preload("LogoImage").First(&updatedShop, "id = ?", shop.ID).Error; err != nil {
		RespondError(c, http.StatusInternalServerError, "Shop updated but failed to reload fresh state", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "Shop workspace parameters updated successfully",
		"data":    updatedShop,
	})
}

func DeleteShop(c *gin.Context) {}
