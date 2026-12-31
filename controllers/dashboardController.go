package controllers

import (
	"encoding/json"
	"fmt"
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

const dashboardCacheTTL = 5 * time.Minute

type TimeCount struct {
	Label string `json:"label"`
	Count int64  `json:"count"`
}

type StatusStat struct {
	Status     string  `json:"status"`
	Count      int64   `json:"count"`
	Percentage float64 `json:"percentage"`
}

type WilayaStat struct {
	Wilaya string `json:"wilaya"`
	Count  int64  `json:"count"`
}

type DashboardData struct {
	Daily              []TimeCount  `json:"daily"`
	Weekly             []TimeCount  `json:"weekly"`
	Monthly            []TimeCount  `json:"monthly"`
	StatusStats        []StatusStat `json:"statusStats"`
	TotalOrders        int64        `json:"totalOrders"`
	WilayaStats        []WilayaStat `json:"wilayaStats"`
	DeliveredRevenue   float64      `json:"deliveredRevenue"`
	PendingRevenue     float64      `json:"pendingRevenue"`
	DeliveredOrders    int64        `json:"deliveredOrders"`
	DeliveredProducts  int64        `json:"deliveredProducts"`
	ReturnedOrders     int64        `json:"returnedOrders"`
	AvgOrderValue      float64      `json:"avgOrderValue"`
	ShippedOrders      int64        `json:"shippedOrders"`
	DispatchedOrders   int64        `json:"dispatchedOrders"`
	DispatchedProducts int64        `json:"dispatchedProducts"`
	DeliveryRate       float64      `json:"deliveryRate"`
	MaturedShipped     int64        `json:"maturedShipped"`
	MaturedDelivered   int64        `json:"maturedDelivered"`
	MaturingOrders     int64        `json:"maturingOrders"`
	ConfirmedOrders    int64        `json:"confirmedOrders"`
	ConfirmationRate   float64      `json:"confirmationRate"`
	// Resolved = left "En attente" limbo (same definition as confirmatrices.go).
	// Narrows the denominator to orders that were actually worked, so it isn't
	// dragged down by orders nobody has called yet.
	ResolvedOrders           int64   `json:"resolvedOrders"`
	ResolvedConfirmationRate float64 `json:"resolvedConfirmationRate"`
	// ResolvedShipped/ResolvedDelivered = shipments that reached a terminal
	// state (Livré/Retour), no maturity wait — an order is resolved the
	// instant it lands there, unlike deliveryRate which needs time to judge
	// carriers still in flight. StuckInTransit still uses the maturity
	// buffer: matured (past buffer) but still sitting in a non-terminal
	// status — a failing/slow carrier, distinct from MaturingOrders (too
	// recent to judge yet).
	ResolvedShipped      int64   `json:"resolvedShipped"`
	ResolvedDelivered    int64   `json:"resolvedDeliveredOrders"`
	StuckInTransit       int64   `json:"stuckInTransit"`
	ResolvedDeliveryRate float64 `json:"resolvedDeliveryRate"`
	// RealCostFactor = 1 / (confirmation × delivery) over paid-ad orders only
	// (Facebook/TikTok). Organic orders cost no ad spend, so they are excluded.
	// 0 = not computable (no ad orders yet, or platform=organic).
	RealCostFactor float64 `json:"realCostFactor"`
}

// deliveryRateMaturityBuffer: a shipment needs time to actually arrive before
// counting it against the carrier. 3 days covers Alger (1-2d); slower wilayas
// (e.g. Tamanrasset) just stay in "still in transit" a bit longer instead of
// wrongly tanking the rate. See dashboardController deliveryRate comment.
const deliveryRateMaturityBuffer = "3 days"

// Source buckets for the platform filter. Exclusive, and matching the order
// label (dto.socialApp): the in-app browser wins over the click id, except TikTok.
const (
	sourceSQL   = "COALESCE(conversion_source, '')"
	igAppSQL    = "COALESCE(client_user_agent, '') LIKE '%Instagram%'"
	fbAppSQL    = `(COALESCE(client_user_agent, '') LIKE '%FBAN%' OR COALESCE(client_user_agent, '') LIKE '%FBAV%' OR COALESCE(client_user_agent, '') LIKE '%FB\_IAB%')`
	notTiktokQL = sourceSQL + " <> 'tiktok'"
)

var platformSQL = map[string]string{
	"tiktok":    sourceSQL + " = 'tiktok'",
	"instagram": notTiktokQL + " AND " + igAppSQL,
	"facebook":  notTiktokQL + " AND NOT " + igAppSQL + " AND (" + sourceSQL + " = 'facebook' OR " + fbAppSQL + ")",
	"organic":   sourceSQL + " IN ('', 'organic') AND NOT " + igAppSQL + " AND NOT " + fbAppSQL,
}

// platformCondition turns a comma-separated selection into one OR condition.
// "" (nothing or only unknown values) = no filter.
func platformCondition(platforms string) string {
	var conds []string
	for _, p := range strings.Split(platforms, ",") {
		if cond, ok := platformSQL[p]; ok {
			conds = append(conds, "("+cond+")")
		}
	}
	return strings.Join(conds, " OR ")
}

func platformScope(platforms string) func(*gorm.DB) *gorm.DB {
	return func(q *gorm.DB) *gorm.DB {
		if cond := platformCondition(platforms); cond != "" {
			return q.Where("(" + cond + ")")
		}
		return q
	}
}

// isAdOrderSQL: paid-ad orders only (organic/manual = empty or 'organic' source).
const isAdOrderSQL = "(COALESCE(conversion_source, '') NOT IN ('', 'organic'))"

func dashboardCacheKey(shopID uuid.UUID) string {
	return fmt.Sprintf("dashboard:orders:%s", shopID)
}

func InvalidateDashboardCache(shopID uuid.UUID) {
	initializers.RClient.Del(initializers.Ctx, dashboardCacheKey(shopID))
}

func GetOrdersDashboard(c *gin.Context) {
	shopID, err := uuid.Parse(c.Param("shopId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid shop ID"})
		return
	}

	fromStr := c.Query("from")
	toStr := c.Query("to")

	var fromTime, toTime time.Time
	hasDateFilter := fromStr != "" && toStr != ""
	if hasDateFilter {
		fromTime, err = utils.ParseDay(fromStr)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid from date"})
			return
		}
		toTime, err = utils.ParseDay(toStr)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid to date"})
			return
		}
		toTime = toTime.Add(24 * time.Hour) // make end date inclusive
	}

	var productID uuid.UUID
	if v := c.Query("productId"); v != "" {
		productID, err = uuid.Parse(v)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid product ID"})
			return
		}
	}
	hasProduct := productID != uuid.Nil

	var deliveryCompanyID uuid.UUID
	if v := c.Query("deliveryCompanyId"); v != "" {
		deliveryCompanyID, err = uuid.Parse(v)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid delivery company ID"})
			return
		}
	}
	hasDeliveryCompany := deliveryCompanyID != uuid.Nil
	platform := c.Query("platform")

	cacheKey := dashboardCacheKey(shopID)

	// Cache hit — only for unfiltered, unscoped (all-time, all-products, all-carriers) requests
	if !hasDateFilter && !hasProduct && !hasDeliveryCompany && platform == "" {
		if cached, err := initializers.RClient.Get(initializers.Ctx, cacheKey).Bytes(); err == nil {
			var data DashboardData
			if json.Unmarshal(cached, &data) == nil {
				c.JSON(http.StatusOK, gin.H{"success": true, "cached": true, "data": data})
				return
			}
		}
	}

	db := initializers.DB
	now := time.Now()

	daily := []TimeCount{}
	dailyQ := db.Table("orders").Where("shop_id = ? AND deleted_at IS NULL AND is_hidden = false AND status <> 'Abandonné'", shopID)
	if hasDateFilter {
		dailyQ = dailyQ.Where("created_at >= ? AND created_at < ?", fromTime, toTime)
	} else {
		dailyQ = dailyQ.Where("created_at >= ?", now.AddDate(0, 0, -30))
	}
	if hasProduct {
		dailyQ = dailyQ.Where(orderContainsProductSQL, productID)
	}
	dailyQ = dailyQ.Scopes(platformScope(platform))
	if err := dailyQ.Select("DATE(created_at AT TIME ZONE 'Africa/Algiers')::text AS label, COUNT(*) AS count").
		Group("DATE(created_at AT TIME ZONE 'Africa/Algiers')").Order("DATE(created_at AT TIME ZONE 'Africa/Algiers') ASC").Scan(&daily).Error; err != nil {
		RespondError(c, http.StatusInternalServerError, "Error fetching daily stats", err)
		return
	}

	weekly := []TimeCount{}
	weeklyQ := db.Table("orders").Where("shop_id = ? AND deleted_at IS NULL AND is_hidden = false AND status <> 'Abandonné'", shopID)
	if hasDateFilter {
		weeklyQ = weeklyQ.Where("created_at >= ? AND created_at < ?", fromTime, toTime)
	} else {
		weeklyQ = weeklyQ.Where("created_at >= ?", now.AddDate(0, 0, -7*12))
	}
	if hasProduct {
		weeklyQ = weeklyQ.Where(orderContainsProductSQL, productID)
	}
	weeklyQ = weeklyQ.Scopes(platformScope(platform))
	if err := weeklyQ.Select("TO_CHAR(DATE_TRUNC('week', created_at AT TIME ZONE 'Africa/Algiers'), 'IYYY-IW') AS label, COUNT(*) AS count").
		Group("DATE_TRUNC('week', created_at AT TIME ZONE 'Africa/Algiers')").Order("DATE_TRUNC('week', created_at AT TIME ZONE 'Africa/Algiers') ASC").Scan(&weekly).Error; err != nil {
		RespondError(c, http.StatusInternalServerError, "Error fetching weekly stats", err)
		return
	}

	monthly := []TimeCount{}
	monthlyQ := db.Table("orders").Where("shop_id = ? AND deleted_at IS NULL AND is_hidden = false AND status <> 'Abandonné'", shopID)
	if hasDateFilter {
		monthlyQ = monthlyQ.Where("created_at >= ? AND created_at < ?", fromTime, toTime)
	} else {
		monthlyQ = monthlyQ.Where("created_at >= ?", now.AddDate(-1, 0, 0))
	}
	if hasProduct {
		monthlyQ = monthlyQ.Where(orderContainsProductSQL, productID)
	}
	monthlyQ = monthlyQ.Scopes(platformScope(platform))
	if err := monthlyQ.Select("TO_CHAR(DATE_TRUNC('month', created_at AT TIME ZONE 'Africa/Algiers'), 'YYYY-MM') AS label, COUNT(*) AS count").
		Group("DATE_TRUNC('month', created_at AT TIME ZONE 'Africa/Algiers')").Order("DATE_TRUNC('month', created_at AT TIME ZONE 'Africa/Algiers') ASC").Scan(&monthly).Error; err != nil {
		RespondError(c, http.StatusInternalServerError, "Error fetching monthly stats", err)
		return
	}

	var totalOrders int64
	totalQ := db.Table("orders").Where("shop_id = ? AND deleted_at IS NULL AND is_hidden = false AND status <> 'Abandonné'", shopID)
	if hasDateFilter {
		totalQ = totalQ.Where("created_at >= ? AND created_at < ?", fromTime, toTime)
	}
	if hasProduct {
		totalQ = totalQ.Where(orderContainsProductSQL, productID)
	}
	totalQ = totalQ.Scopes(platformScope(platform))
	if err := totalQ.Count(&totalOrders).Error; err != nil {
		RespondError(c, http.StatusInternalServerError, "Error counting total orders", err)
		return
	}

	// Livré = cash actually collected (COD). Pending = still in play, not yet
	// collected and not dead (Annulé/Abandonné).
	var rev struct {
		DeliveredRevenue    float64
		DeliveredNetRevenue float64
		PendingRevenue      float64
		DeliveredOrders     int64
		DeliveredProducts   int64
		ReturnedOrders      int64
		ShippedOrders       int64
		DispatchedOrders    int64
		DispatchedProducts  int64
		MaturedShipped      int64
		MaturedDelivered    int64
		MaturedResolved     int64
		ResolvedShipped     int64
		ResolvedDelivered   int64
		ConfirmedOrders     int64
		ResolvedOrders      int64
		AdConfirmed         int64
		AdResolved          int64
		AdResolvedShipped   int64
		AdResolvedDelivered int64
	}
	revQ := db.Table("orders").Where("shop_id = ? AND deleted_at IS NULL AND is_hidden = false AND status <> 'Abandonné'", shopID)
	if hasDateFilter {
		revQ = revQ.Where("created_at >= ? AND created_at < ?", fromTime, toTime)
	}
	if hasProduct {
		revQ = revQ.Where(orderContainsProductSQL, productID)
	}
	revQ = revQ.Scopes(platformScope(platform))

	// Money is always order-level (total_price: COD cash at the door, shipping,
	// coupon and overrides included). When scoped to one product it is split by that
	// product's share of the order's items, so a single-product shop sees identical
	// numbers with and without the filter.
	// Carrier filter scopes only the delivery KPIs (a shop-wide count like
	// total/confirmation/status can't be attributed to a carrier). uuid literal is safe.
	carrier := ""
	if hasDeliveryCompany {
		carrier = fmt.Sprintf(" AND shipped_via_id = '%s'", deliveryCompanyID.String())
	}
	deliveredExpr := "total_price"
	// What leaves the order total before it's the merchant's money.
	feeExpr := "COALESCE(shipping_price, 0)"
	var shop models.Shop
	if err := db.Select("courier_pricing_enabled").First(&shop, "id = ?", shopID).Error; err != nil {
		RespondError(c, http.StatusInternalServerError, "Error fetching shop", err)
		return
	}
	if shop.CourierPricingEnabled {
		feeExpr = courierFeeExpr
	}
	netExpr := "total_price - " + feeExpr
	if hasProduct {
		// productID is a parsed uuid.UUID — .String() can only ever emit hex and
		// dashes, so interpolating it as a literal cannot inject. Done as a literal
		// rather than a bind arg to avoid GORM's Select-vs-Where placeholder ordering.
		share := fmt.Sprintf(
			"COALESCE((SELECT SUM(oi.price*oi.quantity) FROM order_items oi WHERE oi.order_id = orders.id AND oi.deleted_at IS NULL AND oi.product_id = '%s')"+
				" / NULLIF((SELECT SUM(oi.price*oi.quantity) FROM order_items oi WHERE oi.order_id = orders.id AND oi.deleted_at IS NULL), 0), 1)",
			productID.String(),
		)
		// ponytail: an all-free-items multi-product order credits its full total to each product (share=1); use a per-line count ratio if it ever matters.
		deliveredExpr = "total_price * " + share
		netExpr = "(total_price - " + feeExpr + ") * " + share
	}

	// Everything that left the shop: manual-shipping shops only move the status and
	// never set is_shipped.
	const dispatched = "(is_shipped = true OR status IN ('Expedié', 'Livré', 'Retour'))"

	// %[1]s..: carrier is ANDed into every delivery-side filter, never into the
	// confirmation/pending ones.
	// Units on delivered/dispatched orders (an order can hold several items); scoped to the
	// filtered product when one is selected. productID is a parsed uuid — safe literal.
	itemProduct := ""
	if hasProduct {
		itemProduct = fmt.Sprintf(" AND oi.product_id = '%s'", productID.String())
	}
	revSelect := fmt.Sprintf(`
			COALESCE(SUM(CASE WHEN status = 'Livré'%[5]s THEN %[1]s END), 0) AS delivered_revenue,
			COALESCE(SUM(CASE WHEN status = 'Livré'%[5]s THEN %[2]s END), 0) AS delivered_net_revenue,
			COALESCE(SUM(CASE WHEN status = 'Expedié' THEN %[2]s END), 0) AS pending_revenue,
			COUNT(*) FILTER (WHERE status = 'Livré'%[5]s) AS delivered_orders,
				COALESCE(SUM(CASE WHEN status = 'Livré'%[5]s THEN (SELECT COALESCE(SUM(oi.quantity), 0) FROM order_items oi WHERE oi.order_id = orders.id AND oi.deleted_at IS NULL%[6]s) END), 0) AS delivered_products,
				COUNT(*) FILTER (WHERE status = 'Retour'%[5]s) AS returned_orders,
			COUNT(*) FILTER (WHERE is_shipped = true%[5]s) AS shipped_orders,
			COUNT(*) FILTER (WHERE %[8]s%[5]s) AS dispatched_orders,
			COALESCE(SUM(CASE WHEN %[8]s%[5]s THEN (SELECT COALESCE(SUM(oi.quantity), 0) FROM order_items oi WHERE oi.order_id = orders.id AND oi.deleted_at IS NULL%[6]s) END), 0) AS dispatched_products,
			COUNT(*) FILTER (WHERE ((is_shipped = true AND shipped_at <= now() - interval '%[3]s') OR status IN ('Livré', 'Retour'))%[5]s) AS matured_shipped,
			COUNT(*) FILTER (WHERE status = 'Livré'%[5]s) AS matured_delivered,
			COUNT(*) FILTER (WHERE status IN ('Livré', 'Retour')%[5]s) AS matured_resolved,
			COUNT(*) FILTER (WHERE status IN ('Livré', 'Retour')%[5]s) AS resolved_shipped,
			COUNT(*) FILTER (WHERE status = 'Livré'%[5]s) AS resolved_delivered,
			COUNT(*) FILTER (WHERE %[4]s) AS confirmed_orders,
			COUNT(*) FILTER (WHERE status <> 'En attente' OR %[4]s) AS resolved_orders,
			COUNT(*) FILTER (WHERE %[4]s AND %[7]s) AS ad_confirmed,
			COUNT(*) FILTER (WHERE (status <> 'En attente' OR %[4]s) AND %[7]s) AS ad_resolved,
			COUNT(*) FILTER (WHERE status IN ('Livré', 'Retour')%[5]s AND %[7]s) AS ad_resolved_shipped,
			COUNT(*) FILTER (WHERE status = 'Livré'%[5]s AND %[7]s) AS ad_resolved_delivered
		`, deliveredExpr, netExpr, deliveryRateMaturityBuffer, wasEverConfirmed, carrier, itemProduct, isAdOrderSQL, dispatched)

	if err := revQ.Select(revSelect).Scan(&rev).Error; err != nil {
		RespondError(c, http.StatusInternalServerError, "Error fetching revenue stats", err)
		return
	}

	confirmationRate := 0.0
	if totalOrders > 0 {
		confirmationRate = float64(rev.ConfirmedOrders) * 100.0 / float64(totalOrders)
	}
	resolvedConfirmationRate := 0.0
	if rev.ResolvedOrders > 0 {
		resolvedConfirmationRate = float64(rev.ConfirmedOrders) * 100.0 / float64(rev.ResolvedOrders)
	}
	// AOV is merchandise-only: shipping is passed through to the carrier, so
	// including it inflates the figure by the delivery tarif and makes AOV
	// track wilaya mix (Tamanrasset ships at 1600 DA, Alger at 350) instead of
	// basket size. DeliveredRevenue above deliberately still includes shipping
	// — that one is cash actually collected at the door (COD).
	avgOrderValue := 0.0
	if rev.DeliveredOrders > 0 {
		avgOrderValue = rev.DeliveredNetRevenue / float64(rev.DeliveredOrders)
	}
	// Of orders actually dispatched to a carrier (is_shipped), what fraction
	// arrived. Denominator is shipment attempts, not all orders — orders
	// still stuck pre-shipment (Confirmé, Reporté, ...) never had a delivery
	// attempt, so counting them here would blame delivery for a confirmation
	// problem. is_shipped is written in the same query as status on every
	// ship path (manual PATCH, Osen/ZR/Leopard ship, sync jobs), unlike
	// audit_logs which those carrier flows bypass entirely.
	//
	// Denominator is further restricted to shipments old enough to have
	// plausibly resolved (deliveryRateMaturityBuffer) — a same-day shipment
	// can't be Livré yet, so counting it against the rate before it's had
	// time to arrive makes any "today"/"last 7 days" view look artificially
	// bad. Orders that are still in transit *past* the buffer stay counted
	// (against the rate) rather than excluded — a stuck/failing carrier
	// should show up, not silently vanish from the denominator.
	deliveryRate := 0.0
	if rev.MaturedShipped > 0 {
		deliveryRate = float64(rev.MaturedDelivered) * 100.0 / float64(rev.MaturedShipped)
	}
	maturingOrders := rev.ShippedOrders - rev.MaturedShipped

	// Unlike deliveryRate, no maturity gate here: Livré/Retour is already a
	// terminal outcome the moment it happens, no reason to wait 3 days to
	// count an order that's already resolved. The buffer only matters for
	// judging shipments still in flight (stuckInTransit below).
	resolvedDeliveryRate := 0.0
	if rev.ResolvedShipped > 0 {
		resolvedDeliveryRate = float64(rev.ResolvedDelivered) * 100.0 / float64(rev.ResolvedShipped)
	}
	stuckInTransit := rev.MaturedShipped - rev.MaturedResolved

	realCostFactor := 0.0
	if rev.AdResolved > 0 && rev.AdResolvedShipped > 0 && rev.AdConfirmed > 0 && rev.AdResolvedDelivered > 0 {
		adConf := float64(rev.AdConfirmed) / float64(rev.AdResolved)
		adDeliv := float64(rev.AdResolvedDelivered) / float64(rev.AdResolvedShipped)
		realCostFactor = 1 / (adConf * adDeliv)
	}

	statusStats := []StatusStat{}
	statusQ := db.Table("orders").Where("shop_id = ? AND deleted_at IS NULL AND is_hidden = false AND status <> 'Abandonné'", shopID)
	if hasDateFilter {
		statusQ = statusQ.Where("created_at >= ? AND created_at < ?", fromTime, toTime)
	}
	if hasProduct {
		statusQ = statusQ.Where(orderContainsProductSQL, productID)
	}
	statusQ = statusQ.Scopes(platformScope(platform))
	if err := statusQ.Select("status, COUNT(*) AS count").Group("status").Scan(&statusStats).Error; err != nil {
		RespondError(c, http.StatusInternalServerError, "Error fetching status stats", err)
		return
	}
	for i := range statusStats {
		if totalOrders > 0 {
			statusStats[i].Percentage = float64(statusStats[i].Count) * 100.0 / float64(totalOrders)
		}
	}

	wilayaStats := []WilayaStat{}
	wilayaQ := db.Table("orders").
		Where("orders.shop_id = ? AND orders.deleted_at IS NULL AND orders.is_hidden = false AND orders.status <> 'Abandonné' AND orders.state != ''", shopID)
	if hasDateFilter {
		wilayaQ = wilayaQ.Where("orders.created_at >= ? AND orders.created_at < ?", fromTime, toTime)
	}
	if hasProduct {
		wilayaQ = wilayaQ.Where(orderContainsProductSQL, productID)
	}
	wilayaQ = wilayaQ.Scopes(platformScope(platform))
	if err := wilayaQ.Select("orders.state AS wilaya, COUNT(*) AS count").
		Group("orders.state").Order("count DESC").Scan(&wilayaStats).Error; err != nil {
		RespondError(c, http.StatusInternalServerError, "Error fetching wilaya stats", err)
		return
	}

	data := DashboardData{
		Daily:                    daily,
		Weekly:                   weekly,
		Monthly:                  monthly,
		StatusStats:              statusStats,
		TotalOrders:              totalOrders,
		WilayaStats:              wilayaStats,
		DeliveredRevenue:         rev.DeliveredNetRevenue, // excl. shipping: the courier keeps its fee out of the COD it remits
		PendingRevenue:           rev.PendingRevenue,
		DeliveredOrders:          rev.DeliveredOrders,
		DeliveredProducts:        rev.DeliveredProducts,
		ReturnedOrders:           rev.ReturnedOrders,
		AvgOrderValue:            avgOrderValue,
		ShippedOrders:            rev.ShippedOrders,
		DispatchedOrders:         rev.DispatchedOrders,
		DispatchedProducts:       rev.DispatchedProducts,
		DeliveryRate:             deliveryRate,
		MaturedShipped:           rev.MaturedShipped,
		MaturedDelivered:         rev.MaturedDelivered,
		MaturingOrders:           maturingOrders,
		ConfirmedOrders:          rev.ConfirmedOrders,
		ConfirmationRate:         confirmationRate,
		ResolvedOrders:           rev.ResolvedOrders,
		ResolvedConfirmationRate: resolvedConfirmationRate,
		ResolvedShipped:          rev.ResolvedShipped,
		ResolvedDelivered:        rev.ResolvedDelivered,
		StuckInTransit:           stuckInTransit,
		ResolvedDeliveryRate:     resolvedDeliveryRate,
		RealCostFactor:           realCostFactor,
	}

	// Store in cache — failure is non-fatal; skip for date-filtered or product/carrier-scoped requests
	if !hasDateFilter && !hasProduct && !hasDeliveryCompany && platform == "" {
		if b, err := json.Marshal(data); err == nil {
			initializers.RClient.Set(initializers.Ctx, cacheKey, b, dashboardCacheTTL)
		}
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "cached": false, "data": data})
}

// GetPagePerformance returns views/orders/conversionRate for a single product or landing page,
// optionally scoped to a date range — same views/orders/conversionRate math as the all-time
// figures on the Products and LandingPages list endpoints (see productsController.go), but for
// one entity so it can be date-filtered without touching those cached list responses.
func GetPagePerformance(c *gin.Context) {
	shopID, err := uuid.Parse(c.Param("shopId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid shop ID"})
		return
	}
	pageType := c.Query("type")
	if pageType != "product" && pageType != "landing_page" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "type must be 'product' or 'landing_page'"})
		return
	}

	entityID, err := uuid.Parse(c.Query("entityId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid entity ID"})
		return
	}

	fromStr := c.Query("from")
	toStr := c.Query("to")
	var fromTime, toTime time.Time
	hasDateFilter := fromStr != "" && toStr != ""
	if hasDateFilter {
		fromTime, err = utils.ParseDay(fromStr)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid from date"})
			return
		}
		toTime, err = utils.ParseDay(toStr)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid to date"})
			return
		}
		toTime = toTime.Add(24 * time.Hour) // make end date inclusive
	}

	viewsQ := initializers.DB.Table("page_visits").
		Joins(entityShopJoin(pageType)).
		Where("page_visits.page_type = ? AND page_visits.entity_id = ? AND entity.shop_id = ?", pageType, entityID, shopID)
	if hasDateFilter {
		viewsQ = viewsQ.Where("page_visits.day >= ? AND page_visits.day < ?", fromTime, toTime)
	}
	// With a source filter, views and orders must cover the same period: visits
	// have a source only since migration 00077, so older orders are left out.
	var sources []string
	for _, p := range strings.Split(c.Query("platform"), ",") {
		if v := visitSource(p); v != nil {
			sources = append(sources, *v)
		}
	}
	if len(sources) > 0 {
		viewsQ = viewsQ.Where("page_visits.source IN ?", sources)
	}
	sinceSourced := func(q *gorm.DB) *gorm.DB {
		if len(sources) == 0 {
			return q
		}
		return q.Where("COALESCE(NULLIF(conversion_source, ''), 'organic') IN ?", sources).Where(
			"orders.created_at >= (SELECT MIN(day) FROM page_visits WHERE shop_id = ? AND page_type = ? AND entity_id = ? AND source IS NOT NULL)",
			shopID, pageType, entityID)
	}
	var views int64
	if err := viewsQ.Select("COUNT(DISTINCT page_visits.visitor_id)").Row().Scan(&views); err != nil {
		RespondError(c, http.StatusInternalServerError, "Failed to count views", err)
		return
	}

	var orders int64
	if pageType == "product" {
		ordersQ := initializers.DB.Table("order_items").
			Joins("JOIN orders ON orders.id = order_items.order_id").
			Joins("JOIN products ON products.id = order_items.product_id").
			Where("order_items.product_id = ? AND products.shop_id = ? AND orders.deleted_at IS NULL AND orders.landing_page_id IS NULL AND "+directOrdersSinceTracking, entityID, shopID)
		if hasDateFilter {
			ordersQ = ordersQ.Where("orders.created_at >= ? AND orders.created_at < ?", fromTime, toTime)
		}
		if err := ordersQ.Scopes(sinceSourced).Select("COUNT(DISTINCT order_items.order_id)").Row().Scan(&orders); err != nil {
			RespondError(c, http.StatusInternalServerError, "Failed to count orders", err)
			return
		}
	} else {
		ordersQ := initializers.DB.Table("orders").
			Joins("JOIN landing_pages ON landing_pages.id = orders.landing_page_id").
			Where("orders.landing_page_id = ? AND landing_pages.shop_id = ? AND orders.deleted_at IS NULL", entityID, shopID)
		if hasDateFilter {
			ordersQ = ordersQ.Where("orders.created_at >= ? AND orders.created_at < ?", fromTime, toTime)
		}
		if err := ordersQ.Scopes(sinceSourced).Select("COUNT(*)").Row().Scan(&orders); err != nil {
			RespondError(c, http.StatusInternalServerError, "Failed to count orders", err)
			return
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"views":          views,
			"orders":         orders,
			"conversionRate": conversionRate(orders, views),
		},
	})
}

type HourCount struct {
	Hour  int   `json:"hour"`
	Count int64 `json:"count"`
}

// GetOrdersByHour returns order counts grouped by hour-of-day (0-23, Postgres
// Algerian local time, like the rest of
// this file). Pro-plan gated via services.HasOrderHourlyStats.
func GetOrdersByHour(c *gin.Context) {
	shopID, err := uuid.Parse(c.Param("shopId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid shop ID"})
		return
	}

	allowed, err := services.HasOrderHourlyStats(shopID)
	if err != nil {
		RespondError(c, http.StatusInternalServerError, "Database error", err)
		return
	}
	if !allowed {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "Upgrade your plan to see orders by hour.", "code": "PLAN_LIMIT_REACHED"})
		return
	}

	fromStr := c.Query("from")
	toStr := c.Query("to")
	var fromTime, toTime time.Time
	hasDateFilter := fromStr != "" && toStr != ""
	if hasDateFilter {
		fromTime, err = utils.ParseDay(fromStr)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid from date"})
			return
		}
		toTime, err = utils.ParseDay(toStr)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid to date"})
			return
		}
		toTime = toTime.Add(24 * time.Hour) // make end date inclusive
	}

	var productID uuid.UUID
	if v := c.Query("productId"); v != "" {
		productID, err = uuid.Parse(v)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid product ID"})
			return
		}
	}
	hasProduct := productID != uuid.Nil
	platform := c.Query("platform")

	byHour := []HourCount{}
	q := initializers.DB.Table("orders").Where("shop_id = ? AND deleted_at IS NULL AND is_hidden = false AND status <> 'Abandonné'", shopID)
	if hasDateFilter {
		q = q.Where("created_at >= ? AND created_at < ?", fromTime, toTime)
	}
	if hasProduct {
		q = q.Where(orderContainsProductSQL, productID)
	}
	q = q.Scopes(platformScope(platform))
	if err := q.Select("EXTRACT(HOUR FROM created_at AT TIME ZONE 'Africa/Algiers')::int AS hour, COUNT(*) AS count").
		Group("EXTRACT(HOUR FROM created_at AT TIME ZONE 'Africa/Algiers')").Order("hour ASC").Scan(&byHour).Error; err != nil {
		RespondError(c, http.StatusInternalServerError, "Error fetching hourly stats", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "data": byHour})
}

// "was ever confirmed" per the order.status_changed audit trail — same
// definition as confirmationRatesByProductIDs in productsController.go, not
// the current order.status (which would miss orders that moved past Confirmé).
// status IN (...) catches carrier-shipped orders: Osen/ZR/Leopard write
// status = 'Expedié' directly (bypass LogAudit) when shipping, and a
// shipped/delivered/returned order was necessarily confirmed first even
// with no audit row. EXISTS alone missed all of those.
const wasEverConfirmed = `(
		orders.status IN ('Confirmé', 'Expedié', 'Livré', 'Retour') OR EXISTS (
			SELECT 1 FROM audit_logs al
			WHERE al.target_type = 'Order' AND al.target_id = orders.id
				AND al.action = 'order.status_changed' AND al.metadata::json->>'to' = 'Confirmé'
		)
	)`

type WilayaDeliveryRateStat struct {
	Wilaya            string  `json:"wilaya"`
	ResolvedShipped   int64   `json:"resolvedShipped"`
	ResolvedDelivered int64   `json:"resolvedDelivered"`
	DeliveryRate      float64 `json:"deliveryRate"`
}

// GetWilayaDeliveryRates returns, per wilaya, how many shipments reached a
// terminal state (Livré/Retour) and what fraction of those were delivered —
// same resolvedShipped/resolvedDelivered definition as GetOrdersDashboard,
// just broken out by wilaya instead of shop-wide.
func GetWilayaDeliveryRates(c *gin.Context) {
	shopID, err := uuid.Parse(c.Param("shopId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid shop ID"})
		return
	}

	fromStr := c.Query("from")
	toStr := c.Query("to")

	var fromTime, toTime time.Time
	hasDateFilter := fromStr != "" && toStr != ""
	if hasDateFilter {
		fromTime, err = utils.ParseDay(fromStr)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid from date"})
			return
		}
		toTime, err = utils.ParseDay(toStr)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid to date"})
			return
		}
		toTime = toTime.Add(24 * time.Hour) // make end date inclusive
	}

	var productID uuid.UUID
	if v := c.Query("productId"); v != "" {
		productID, err = uuid.Parse(v)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid product ID"})
			return
		}
	}
	hasProduct := productID != uuid.Nil

	var deliveryCompanyID uuid.UUID
	if v := c.Query("deliveryCompanyId"); v != "" {
		deliveryCompanyID, err = uuid.Parse(v)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid delivery company ID"})
			return
		}
	}
	hasDeliveryCompany := deliveryCompanyID != uuid.Nil

	rows := []WilayaDeliveryRateStat{}
	q := initializers.DB.Table("orders").
		Where("orders.shop_id = ? AND orders.deleted_at IS NULL AND orders.is_hidden = false AND orders.status <> 'Abandonné' AND orders.state != '' AND (orders.is_shipped = true OR orders.status IN ('Livré','Retour'))", shopID)
	if hasDateFilter {
		q = q.Where("orders.created_at >= ? AND orders.created_at < ?", fromTime, toTime)
	}
	if hasProduct {
		q = q.Where(orderContainsProductSQL, productID)
	}
	if hasDeliveryCompany {
		q = q.Where("orders.shipped_via_id = ?", deliveryCompanyID)
	}
	if err := q.Select(`
			orders.state AS wilaya,
			COUNT(*) FILTER (WHERE orders.status IN ('Livré','Retour')) AS resolved_shipped,
			COUNT(*) FILTER (WHERE orders.status = 'Livré') AS resolved_delivered
		`).Group("orders.state").Order("resolved_shipped DESC").Scan(&rows).Error; err != nil {
		RespondError(c, http.StatusInternalServerError, "Error fetching wilaya delivery rates", err)
		return
	}

	for i := range rows {
		if rows[i].ResolvedShipped > 0 {
			rows[i].DeliveryRate = float64(rows[i].ResolvedDelivered) * 100.0 / float64(rows[i].ResolvedShipped)
		}
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "data": rows})
}

// entityShopJoin scopes page_visits to the requesting shop via the underlying product/landing_page
// row, since page_visits itself has no shop_id column.
func entityShopJoin(pageType string) string {
	if pageType == "product" {
		return "JOIN products entity ON entity.id = page_visits.entity_id"
	}
	return "JOIN landing_pages entity ON entity.id = page_visits.entity_id"
}
