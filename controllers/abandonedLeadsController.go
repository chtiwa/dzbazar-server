package controllers

import (
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/chtiwa/dzbazar-server/dto"
	"github.com/chtiwa/dzbazar-server/initializers"
	"github.com/chtiwa/dzbazar-server/models"
	"github.com/chtiwa/dzbazar-server/realtime"
	"github.com/chtiwa/dzbazar-server/services"
	"github.com/chtiwa/dzbazar-server/utils"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type CreateAbandonedLeadInput struct {
	ShopID           string  `json:"shopId"` // legacy; the :shopId route param is authoritative
	ProductID        string  `json:"productId" binding:"required"`
	ProductTitle     string  `json:"productTitle"`
	Price            float64 `json:"price"`
	ShippingPrice    float64 `json:"shippingPrice"`
	TotalPrice       float64 `json:"totalPrice"`
	CombinationStr   string  `json:"combinationStr"`
	State           string  `json:"state"`
	City             string  `json:"city"`
	ShippingMethod   string  `json:"shippingMethod"`
	Quantity         int     `json:"quantity"`
	FullName         string  `json:"fullName"`
	PhoneNumber      string  `json:"phoneNumber" binding:"required"`
	FBclid           string  `json:"fbclid"`
	FBp              string  `json:"fbp"`
	FBc              string  `json:"fbc"`
	ConversionSource string  `json:"conversionSource"`
	models.AdAttribution
}

const abandonedLeadWindow = 1 * time.Hour

func abandonedLeadKey(shopID uuid.UUID, phone string) string {
	return fmt.Sprintf("ratelimit:abandoned:phone:%s:%s", shopID, phone)
}

func CreateAbandonedLead(c *gin.Context) {
	var body CreateAbandonedLeadInput
	if err := c.ShouldBindJSON(&body); err != nil {
		RespondError(c, http.StatusBadRequest, "Invalid request body", err)
		return
	}

	parsedShopID, err := uuid.Parse(c.Param("shopId"))
	if err != nil || (body.ShopID != "" && body.ShopID != parsedShopID.String()) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid shop ID"})
		return
	}

	body.PhoneNumber = services.NormalizePhone(body.PhoneNumber)
	if !services.IsValidPhoneNumber(body.PhoneNumber) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid phone number format"})
		return
	}

	// Plan without abandoned-lead capture: accept silently, store nothing.
	// Storefront must never see an error here (fire-and-forget beacon).
	if ok, err := services.HasPlanFeature(parsedShopID, "abandoned"); err == nil && !ok {
		c.JSON(http.StatusOK, gin.H{"success": true})
		return
	}

	if active, err := services.IsShopActive(parsedShopID); err != nil || !active {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "This store is not currently accepting orders."})
		return
	}

	parsedProductID, err := uuid.Parse(body.ProductID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid product ID"})
		return
	}

	var productInShop int64
	initializers.DB.Model(&models.Product{}).Where("id = ? AND shop_id = ?", parsedProductID, parsedShopID).Count(&productInShop)
	if productInShop == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid product ID"})
		return
	}

	// Rate limit: 1 abandoned lead per phone+shop per hour; silent accept on breach
	key := abandonedLeadKey(parsedShopID, body.PhoneNumber)
	set, redisErr := initializers.RClient.SetNX(initializers.Ctx, key, 1, abandonedLeadWindow).Result()
	repeat := redisErr == nil && !set

	lead := models.AbandonedLead{
		ShopID:           parsedShopID,
		ProductID:        parsedProductID,
		ProductTitle:     body.ProductTitle,
		Price:            body.Price,
		ShippingPrice:    body.ShippingPrice,
		TotalPrice:       body.TotalPrice,
		CombinationStr:  body.CombinationStr,
		State:            body.State,
		City:             body.City,
		ShippingMethod:   body.ShippingMethod,
		Quantity:         body.Quantity,
		FullName:         body.FullName,
		PhoneNumber:      body.PhoneNumber,
		FBclid:           body.FBclid,
		FBp:              body.FBp,
		FBc:              body.FBc,
		ConversionSource: body.ConversionSource,
		AdAttribution:    body.AdAttribution.Clean(),
		ClientIP:         c.ClientIP(),
		ClientUserAgent:  c.Request.UserAgent(),
	}

	if repeat {
		// Refresh the recent lead with the latest form data instead of dropping it;
		// no new notification/event. If it was deleted meanwhile, fall through and create.
		res := initializers.DB.Model(&models.AbandonedLead{}).
			Where("id = (?)", initializers.DB.Model(&models.AbandonedLead{}).Select("id").
				Where("shop_id = ? AND phone_number = ? AND created_at > ?", parsedShopID, body.PhoneNumber, time.Now().Add(-abandonedLeadWindow)).
				Order("created_at DESC").Limit(1)).
			Updates(lead)
		if res.Error == nil && res.RowsAffected > 0 {
			c.JSON(http.StatusOK, gin.H{"success": true, "message": "Lead recorded"})
			return
		}
	}

	if err := initializers.DB.Create(&lead).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "Failed to save lead"})
		return
	}
	enqueueEvent(orderEventPayload{OrderID: lead.ID, Kind: "lead"})

	clientName := lead.FullName
	if clientName == "" {
		clientName = lead.PhoneNumber
	}
	notificationPayload := map[string]any{
		"leadId":      lead.ID.String(),
		"clientName":  clientName,
		"productName": lead.ProductTitle,
	}
	services.CreateNotificationsForShop(lead.ShopID, "abandoned_lead_created", lead.ID, notificationPayload)

	select {
	case realtime.Broadcast <- realtime.Message{
		Event:  "abandoned_lead_created",
		ShopID: lead.ShopID.String(),
		Data:   notificationPayload,
	}:
	default: // never hold the public request on hub backpressure
		fmt.Println("ws broadcast dropped: hub backpressure")
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "message": "Lead recorded"})
}

func GetAbandonedLeadsByShopID(c *gin.Context) {
	shopIDStr := c.Param("shopId")
	shopID, err := uuid.Parse(shopIDStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid shop ID"})
		return
	}

	page := 1
	perPage := 10

	if p := c.Query("page"); p != "" {
		if parsed, parseErr := strconv.Atoi(p); parseErr == nil && parsed > 0 {
			page = parsed
		}
	}
	if pp := c.Query("perPage"); pp != "" {
		if parsed, parseErr := strconv.Atoi(pp); parseErr == nil && parsed > 0 {
			perPage = min(parsed, 100)
		}
	}

	dateFrom := c.Query("dateFrom")
	dateTo := c.Query("dateTo")
	status := c.Query("status")
	platform := c.Query("platform")
	search := strings.TrimSpace(c.Query("search"))

	baseQuery := initializers.DB.Model(&models.AbandonedLead{}).Where("shop_id = ?", shopID)

	// A start date with no end date means "that single day only" (same as orders).
	if dateTo == "" {
		dateTo = dateFrom
	}
	if dateFrom != "" {
		if parsed, err := utils.ParseDay(dateFrom); err == nil {
			baseQuery = baseQuery.Where("created_at >= ?", parsed)
		}
	}
	if dateTo != "" {
		if parsed, err := utils.ParseDay(dateTo); err == nil {
			baseQuery = baseQuery.Where("created_at < ?", parsed.AddDate(0, 0, 1))
		}
	}

	if status != "" && status != "Tous" {
		baseQuery = baseQuery.Where("status IN ?", strings.Split(status, ","))
	}

	// "organic" also covers the empty string, same as the orders list.
	switch platform {
	case "organic":
		baseQuery = baseQuery.Where("COALESCE(conversion_source, '') = '' OR conversion_source = ?", platform)
	case "facebook", "tiktok":
		baseQuery = baseQuery.Where("conversion_source = ?", platform)
	}

	if search != "" {
		like := "%" + search + "%"
		baseQuery = baseQuery.Where("(full_name ILIKE ? OR phone_number LIKE ?)", like, like)
	}

	var totalRows int64
	if err := baseQuery.Count(&totalRows).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "Failed to count leads"})
		return
	}

	totalPages := int(math.Ceil(float64(totalRows) / float64(perPage)))
	if totalPages == 0 {
		totalPages = 1
	}
	if page > totalPages {
		page = totalPages
	}
	offset := (page - 1) * perPage

	var leads []models.AbandonedLead
	if err := baseQuery.Order("created_at DESC").Limit(perPage).Offset(offset).Find(&leads).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "Failed to fetch leads"})
		return
	}

	pagination := utils.GetPaginationData(page, totalPages, "/abandoned-leads")
	pagination.TotalRows = totalRows

	c.JSON(http.StatusOK, gin.H{
		"success":    true,
		"message":    "Leads retrieved successfully",
		"data":       leads,
		"pagination": pagination,
	})
}

func ExportAbandonedLeadsExcel(c *gin.Context) {
	shopID, err := uuid.Parse(c.Param("shopId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid shop ID"})
		return
	}

	data, err := services.ExportAbandonedLeadsExcel(initializers.DB, shopID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "failed to generate the excel file"})
		return
	}

	c.Header("Content-Description", "File Transfer")
	c.Header("Content-Disposition", "attachment; filename=abandoned-leads.xlsx")
	c.Data(http.StatusOK, "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", data)
}

func DeleteAbandonedLead(c *gin.Context) {
	shopIDStr := c.Param("shopId")
	shopID, err := uuid.Parse(shopIDStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid shop ID"})
		return
	}

	leadIDStr := c.Param("id")
	leadID, err := uuid.Parse(leadIDStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid lead ID"})
		return
	}

	var lead models.AbandonedLead
	if err := initializers.DB.First(&lead, "id = ? AND shop_id = ?", leadID, shopID).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "Lead not found"})
		return
	}

	if err := initializers.DB.Delete(&lead).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "Failed to delete lead"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "message": "Lead deleted"})
}

var abandonedLeadStatuses = map[string]bool{"new": true, "no_answer": true, "callback": true, "not_interested": true}

func UpdateAbandonedLeadStatus(c *gin.Context) {
	shopID, err := uuid.Parse(c.Param("shopId"))
	leadID, err2 := uuid.Parse(c.Param("id"))
	if err != nil || err2 != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid ID"})
		return
	}
	var body struct {
		Status string `json:"status"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || !abandonedLeadStatuses[body.Status] {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid status"})
		return
	}
	var lead models.AbandonedLead
	if err := initializers.DB.Select("id", "status").First(&lead, "id = ? AND shop_id = ?", leadID, shopID).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "Lead not found"})
		return
	}
	if err := initializers.DB.Model(&models.AbandonedLead{}).Where("id = ? AND shop_id = ?", leadID, shopID).Update("status", body.Status).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "Failed to update lead"})
		return
	}
	if lead.Status != body.Status {
		utils.LogAudit(c, "abandoned_lead.status_changed", "AbandonedLead", &leadID, map[string]string{
			"from": lead.Status,
			"to":   body.Status,
		})
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "Lead updated"})
}

// GetAbandonedLeadStatusHistory lists who changed a lead's status and when.
func GetAbandonedLeadStatusHistory(c *gin.Context) {
	shopID, err := uuid.Parse(c.Param("shopId"))
	leadID, err2 := uuid.Parse(c.Param("id"))
	if err != nil || err2 != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid ID"})
		return
	}
	var count int64
	initializers.DB.Model(&models.AbandonedLead{}).Where("id = ? AND shop_id = ?", leadID, shopID).Count(&count)
	if count == 0 {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "Lead not found"})
		return
	}
	var logs []models.AuditLog
	if err := initializers.DB.
		Where("target_type = ? AND target_id = ? AND action = ?", "AbandonedLead", leadID, "abandoned_lead.status_changed").
		Order("created_at DESC").Find(&logs).Error; err != nil {
		RespondError(c, http.StatusInternalServerError, "Failed to fetch lead status history", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": dto.ToOrderStatusLogs(logs)})
}
