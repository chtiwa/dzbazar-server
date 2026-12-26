package controllers

import (
	"net/http"

	"github.com/chtiwa/dzbazar-server/initializers"
	"github.com/chtiwa/dzbazar-server/utils"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type CampaignAdStat struct {
	Platform   string `json:"platform"`
	CampaignID string `json:"campaignId"`
	Campaign   string `json:"campaign"`
	AdsetID    string `json:"adsetId"`
	Adset      string `json:"adset"`
	AdID       string `json:"adId"`
	Ad         string `json:"ad"`
	Orders     int64  `json:"orders"`
	Confirmed  int64  `json:"confirmed"`
	Delivered  int64  `json:"delivered"`
	Returned   int64  `json:"returned"`
}

// GetCampaignStats returns one row per (platform, campaign, ad set, ad). Ad orders with
// no campaign data come back with empty campaignId/campaign. Rates are computed
// by the client so campaign totals can be summed from the rows.
func GetCampaignStats(c *gin.Context) {
	shopID, err := uuid.Parse(c.Param("shopId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid shop ID"})
		return
	}

	q := initializers.DB.Table("orders").
		Where("orders.shop_id = ? AND orders.deleted_at IS NULL AND orders.is_hidden = false AND orders.status <> 'Abandonné'", shopID).
		Where("(orders.conversion_source IN ('facebook','tiktok') OR orders.campaign_id <> '' OR orders.utm_campaign <> '')")
	if from, err := utils.ParseDay(c.Query("from")); err == nil {
		q = q.Where("orders.created_at >= ?", from)
	}
	if to, err := utils.ParseDay(c.Query("to")); err == nil {
		q = q.Where("orders.created_at < ?", to.AddDate(0, 0, 1))
	}

	// Grouped by id so a renamed campaign/ad stays one row, showing its latest name.
	rows := []CampaignAdStat{}
	err = q.Select(`
			orders.conversion_source AS platform,
			COALESCE(NULLIF(campaign_id, ''), utm_campaign) AS campaign_id,
			(array_agg(utm_campaign ORDER BY created_at DESC))[1] AS campaign,
			COALESCE(NULLIF(adset_id, ''), utm_term) AS adset_id,
			(array_agg(utm_term ORDER BY created_at DESC))[1] AS adset,
			COALESCE(NULLIF(ad_id, ''), utm_content) AS ad_id,
			(array_agg(utm_content ORDER BY created_at DESC))[1] AS ad,
			COUNT(*) AS orders,
			COUNT(*) FILTER (WHERE ` + wasEverConfirmed + `) AS confirmed,
			COUNT(*) FILTER (WHERE status = 'Livré') AS delivered,
			COUNT(*) FILTER (WHERE status = 'Retour') AS returned
		`).Group("1, 2, 4, 6").Order("orders DESC").Scan(&rows).Error
	if err != nil {
		RespondError(c, http.StatusInternalServerError, "Error fetching campaign stats", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "data": rows})
}
