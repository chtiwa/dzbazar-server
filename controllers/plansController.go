package controllers

import (
	"net/http"
	"strings"
	"time"

	"github.com/chtiwa/dzbazar-server/initializers"
	"github.com/chtiwa/dzbazar-server/models"
	"github.com/chtiwa/dzbazar-server/services"
	"github.com/chtiwa/dzbazar-server/utils"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ---------------------------------------------------------------------------
// Plans (admin-managed global catalog)
// ---------------------------------------------------------------------------

type CreatePlanInput struct {
	Name     string  `json:"name" binding:"required"`
	Price    float64 `json:"price"`
	IsActive *bool   `json:"isActive"`

	// Caps (omit or send 0 to use default: -1 = unlimited, except MaxShops default 1)
	MaxShops          *int `json:"maxShops"`
	MaxProducts       *int `json:"maxProducts"`
	MaxOrders         *int `json:"maxOrders"`
	MaxLandingPages   *int `json:"maxLandingPages"`
	MaxUsers          *int `json:"maxUsers"`
	MaxFacebookPixels *int `json:"maxFacebookPixels"`
	MaxTikTokPixels   *int `json:"maxTikTokPixels"`
	CreditsPerMonth   *int `json:"creditsPerMonth"`

	// Feature flags
	HasConfirmationOrders *bool `json:"hasConfirmationOrders"`
	HasAbandonedOrders    *bool `json:"hasAbandonedOrders"`
	HasOrderTracking      *bool `json:"hasOrderTracking"`
	HasClientTracking     *bool `json:"hasClientTracking"`
	HasOrderHourlyStats   *bool `json:"hasOrderHourlyStats"`
	HasAssistantActions   *bool `json:"hasAssistantActions"`
}

type UpdatePlanInput struct {
	Name     *string  `json:"name"`
	Price    *float64 `json:"price"`
	IsActive *bool    `json:"isActive"`

	MaxShops          *int `json:"maxShops"`
	MaxProducts       *int `json:"maxProducts"`
	MaxOrders         *int `json:"maxOrders"`
	MaxLandingPages   *int `json:"maxLandingPages"`
	MaxUsers          *int `json:"maxUsers"`
	MaxFacebookPixels *int `json:"maxFacebookPixels"`
	MaxTikTokPixels   *int `json:"maxTikTokPixels"`
	CreditsPerMonth   *int `json:"creditsPerMonth"`

	HasConfirmationOrders *bool `json:"hasConfirmationOrders"`
	HasAbandonedOrders    *bool `json:"hasAbandonedOrders"`
	HasOrderTracking      *bool `json:"hasOrderTracking"`
	HasClientTracking     *bool `json:"hasClientTracking"`
	HasOrderHourlyStats   *bool `json:"hasOrderHourlyStats"`
	HasAssistantActions   *bool `json:"hasAssistantActions"`
}

func GetPlans(c *gin.Context) {
	var plans []models.Plan
	if err := initializers.DB.Where("is_active = true").Find(&plans).Error; err != nil {
		RespondError(c, http.StatusInternalServerError, "Failed to fetch plans", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "data": plans})
}

// GetSupportContact exposes only the support_whatsapp / support_email
// global_settings keys (edited in super-admin Settings) — never the whole
// table. Missing keys come back as "" and the admin hides that link.
func GetSupportContact(c *gin.Context) {
	var settings []models.GlobalSetting
	if err := initializers.DB.Where("key IN ?", []string{"support_whatsapp", "support_email"}).Find(&settings).Error; err != nil {
		RespondError(c, http.StatusInternalServerError, "Failed to fetch support contact", err)
		return
	}
	data := gin.H{"whatsapp": "", "email": ""}
	for _, s := range settings {
		data[strings.TrimPrefix(s.Key, "support_")] = strings.TrimSpace(s.Value)
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": data})
}

func CreatePlan(c *gin.Context) {
	var body CreatePlanInput
	if err := c.ShouldBindJSON(&body); err != nil {
		RespondError(c, http.StatusBadRequest, "Validation failed", err)
		return
	}

	derefInt := func(p *int, def int) int {
		if p != nil {
			return *p
		}
		return def
	}
	derefBool := func(p *bool, def bool) bool {
		if p != nil {
			return *p
		}
		return def
	}

	plan := models.Plan{
		Name:     strings.TrimSpace(body.Name),
		Price:    body.Price,
		IsActive: derefBool(body.IsActive, true),

		MaxShops:          derefInt(body.MaxShops, 1),
		MaxProducts:       derefInt(body.MaxProducts, -1),
		MaxOrders:         derefInt(body.MaxOrders, -1),
		MaxLandingPages:   derefInt(body.MaxLandingPages, -1),
		MaxUsers:          derefInt(body.MaxUsers, -1),
		MaxFacebookPixels: derefInt(body.MaxFacebookPixels, 1),
		MaxTikTokPixels:   derefInt(body.MaxTikTokPixels, 1),
		CreditsPerMonth:   derefInt(body.CreditsPerMonth, 0),

		HasConfirmationOrders: derefBool(body.HasConfirmationOrders, true),
		HasAbandonedOrders:    derefBool(body.HasAbandonedOrders, false),
		HasOrderTracking:      derefBool(body.HasOrderTracking, false),
		HasClientTracking:     derefBool(body.HasClientTracking, false),
		HasOrderHourlyStats:   derefBool(body.HasOrderHourlyStats, false),
		HasAssistantActions:   derefBool(body.HasAssistantActions, false),
	}

	if err := initializers.DB.Create(&plan).Error; err != nil {
		RespondError(c, http.StatusInternalServerError, "Failed to create plan", err)
		return
	}

	utils.LogAudit(c, "plan.create", "Plan", &plan.ID, gin.H{"name": plan.Name, "price": plan.Price})

	c.JSON(http.StatusCreated, gin.H{"success": true, "message": "Plan created successfully", "data": plan})
}

func UpdatePlan(c *gin.Context) {
	planID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid plan ID"})
		return
	}

	var body UpdatePlanInput
	if err := c.ShouldBindJSON(&body); err != nil {
		RespondError(c, http.StatusBadRequest, "Validation failed", err)
		return
	}

	var plan models.Plan
	if err := initializers.DB.First(&plan, "id = ?", planID).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "Plan not found"})
			return
		}
		RespondError(c, http.StatusInternalServerError, "Database error", err)
		return
	}

	updates := map[string]any{}
	if body.Name != nil {
		updates["name"] = strings.TrimSpace(*body.Name)
	}
	if body.Price != nil {
		updates["price"] = *body.Price
	}
	if body.IsActive != nil {
		updates["is_active"] = *body.IsActive
	}
	if body.MaxShops != nil {
		updates["max_shops"] = *body.MaxShops
	}
	if body.MaxProducts != nil {
		updates["max_products"] = *body.MaxProducts
	}
	if body.MaxOrders != nil {
		updates["max_orders"] = *body.MaxOrders
	}
	if body.MaxLandingPages != nil {
		updates["max_landing_pages"] = *body.MaxLandingPages
	}
	if body.MaxUsers != nil {
		updates["max_users"] = *body.MaxUsers
	}
	if body.MaxFacebookPixels != nil {
		updates["max_facebook_pixels"] = *body.MaxFacebookPixels
	}
	if body.MaxTikTokPixels != nil {
		updates["max_tik_tok_pixels"] = *body.MaxTikTokPixels
	}
	if body.CreditsPerMonth != nil {
		updates["credits_per_month"] = *body.CreditsPerMonth
	}
	if body.HasConfirmationOrders != nil {
		updates["has_confirmation_orders"] = *body.HasConfirmationOrders
	}
	if body.HasAbandonedOrders != nil {
		updates["has_abandoned_orders"] = *body.HasAbandonedOrders
	}
	if body.HasOrderTracking != nil {
		updates["has_order_tracking"] = *body.HasOrderTracking
	}
	if body.HasClientTracking != nil {
		updates["has_client_tracking"] = *body.HasClientTracking
	}
	if body.HasOrderHourlyStats != nil {
		updates["has_order_hourly_stats"] = *body.HasOrderHourlyStats
	}
	if body.HasAssistantActions != nil {
		updates["has_assistant_actions"] = *body.HasAssistantActions
	}

	if len(updates) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "No fields provided for update"})
		return
	}

	if err := initializers.DB.Model(&plan).Updates(updates).Error; err != nil {
		RespondError(c, http.StatusInternalServerError, "Failed to update plan", err)
		return
	}

	utils.LogAudit(c, "plan.update", "Plan", &plan.ID, updates)

	c.JSON(http.StatusOK, gin.H{"success": true, "message": "Plan updated successfully", "data": plan})
}

func DeletePlan(c *gin.Context) {
	planID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid plan ID"})
		return
	}

	var plan models.Plan
	if err := initializers.DB.First(&plan, "id = ?", planID).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "Plan not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "Database error"})
		return
	}

	if err := initializers.DB.Delete(&plan).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "Failed to delete plan"})
		return
	}

	utils.LogAudit(c, "plan.delete", "Plan", &plan.ID, gin.H{"name": plan.Name})

	c.JSON(http.StatusOK, gin.H{"success": true, "message": "Plan deleted successfully"})
}

// ---------------------------------------------------------------------------
// Shop subscriptions
// ---------------------------------------------------------------------------

type SubscribeInput struct {
	PlanID    string     `json:"planId" binding:"required"`
	ExpiresAt *time.Time `json:"expiresAt"`
}

func GetShopSubscription(c *gin.Context) {
	shopID, err := uuid.Parse(c.Param("shopId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid shop ID"})
		return
	}

	var sub *models.ShopSubscription
	err = initializers.DB.Preload("Plan").Where("shop_id = ?", shopID).First(&sub).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		RespondError(c, http.StatusInternalServerError, "Failed to fetch subscription", err)
		return
	}
	// GORM allocates a zero-value struct through a **T dest even on
	// ErrRecordNotFound — reset explicitly or "no subscription" serializes
	// as a non-null subscription with an empty plan name instead of null.
	if err == gorm.ErrRecordNotFound {
		sub = nil
	}

	// Covered by the owner's paid plan on another shop: show that plan (and its
	// expiry) instead of this shop's raw trial/expired row.
	covered := false
	if cover, ok, cErr := services.CoveringSubscription(shopID); cErr != nil {
		RespondError(c, http.StatusInternalServerError, "Failed to fetch subscription", cErr)
		return
	} else if ok {
		sub, covered = &cover, true
	}

	var pendingRequest *models.PlanSwitchRequest
	err = initializers.DB.Preload("Plan").Where("shop_id = ? AND status = 'pending'", shopID).First(&pendingRequest).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		RespondError(c, http.StatusInternalServerError, "Failed to fetch pending request", err)
		return
	}
	if err == gorm.ErrRecordNotFound {
		pendingRequest = nil
	}

	credits, err := services.GetCreditsSummary(shopID)
	if err != nil {
		RespondError(c, http.StatusInternalServerError, "Failed to fetch AI credits", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
		"subscription":   sub,
		"coveredByOwner": covered,
		"pendingRequest": pendingRequest,
		"credits":        credits,
	}})
}

// GetShopUsage returns used-vs-cap for every plan-limited resource.
func GetShopUsage(c *gin.Context) {
	shopID, err := uuid.Parse(c.Param("shopId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid shop ID"})
		return
	}
	usage, err := services.GetUsageSummary(shopID)
	if err != nil {
		RespondError(c, http.StatusInternalServerError, "Failed to fetch usage", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": usage})
}

// SubscribeShopToPlan used to switch a shop's plan immediately. It now only
// files a pending PlanSwitchRequest — a super admin has to approve it
// (see superadmin.ApprovePlanSwitchRequest) before ShopSubscription changes.
func SubscribeShopToPlan(c *gin.Context) {
	shopID, err := uuid.Parse(c.Param("shopId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid shop ID"})
		return
	}

	var body SubscribeInput
	if err := c.ShouldBindJSON(&body); err != nil {
		RespondError(c, http.StatusBadRequest, "Validation failed", err)
		return
	}

	planID, err := uuid.Parse(body.PlanID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid plan ID"})
		return
	}

	var plan models.Plan
	if err := initializers.DB.First(&plan, "id = ? AND is_active = true", planID).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "Plan not found or inactive"})
			return
		}
		RespondError(c, http.StatusInternalServerError, "Database error", err)
		return
	}

	var existingPending models.PlanSwitchRequest
	err = initializers.DB.Where("shop_id = ? AND status = 'pending'", shopID).First(&existingPending).Error
	if err == nil {
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "A plan switch request is already pending approval"})
		return
	}
	if err != gorm.ErrRecordNotFound {
		RespondError(c, http.StatusInternalServerError, "Database error", err)
		return
	}

	request := models.PlanSwitchRequest{ShopID: shopID, PlanID: planID, Status: "pending"}
	if err := initializers.DB.Create(&request).Error; err != nil {
		RespondError(c, http.StatusInternalServerError, "Failed to request plan switch", err)
		return
	}

	utils.LogAudit(c, "plan_switch_request.create", "PlanSwitchRequest", &request.ID, gin.H{"shopId": shopID, "planId": planID})

	initializers.DB.Preload("Plan").First(&request, "id = ?", request.ID)

	c.JSON(http.StatusCreated, gin.H{"success": true, "message": "Plan switch requested — pending super admin approval", "data": request})
}
