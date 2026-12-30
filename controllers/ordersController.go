package controllers

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/chtiwa/dzbazar-server/dto"
	"github.com/chtiwa/dzbazar-server/initializers"
	"github.com/chtiwa/dzbazar-server/middleware"
	"github.com/chtiwa/dzbazar-server/models"
	"github.com/chtiwa/dzbazar-server/services"
	"github.com/chtiwa/dzbazar-server/utils"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Replace your old CreateOrderInput with this:
type CreateOrderInput struct {
	ShopID         string  `json:"shopId" binding:"required"`
	ShippingMethod string  `json:"shippingMethod" binding:"required"`
	ShippingPrice  float64 `json:"shippingPrice"`
	TotalPrice     float64 `json:"totalPrice"`
	// Staff-only manual total override (see IsStaffOrder). Ignored for
	// anonymous checkout — total there always stays server-calculated.
	OverrideTotalPrice *float64 `json:"overrideTotalPrice"`
	Note               string   `json:"note"`
	// Staff-only: the abandoned lead being converted. Attribution is copied from it.
	AbandonedLeadID    string   `json:"abandonedLeadId"`
	Ouvrable           bool     `json:"ouvrable"`
	Fragile            bool     `json:"fragile"`
	Essayable          bool     `json:"essayable"`
	ConversionSource   string   `json:"conversionSource"`
	FBclid             string   `json:"fbclid"`
	FBc                string   `json:"fbc"`
	FBp                string   `json:"fbp"`
	TTclid             string   `json:"ttclid"`
	TTp                string   `json:"ttp"`
	models.AdAttribution
	// The customer's browser URL at checkout (window.location.href),
	// forwarded as event_source_url/page.url on the Meta/TikTok CAPI Purchase
	// sends (see orderEvents.go) instead of a hardcoded domain literal.
	// Attribution/display only — never blocks checkout if missing.
	PageURL    string `json:"pageUrl"`
	CouponCode string `json:"couponCode"`
	// Landing page this order originated from, if any. Optional, attribution-only.
	LandingPageID string `json:"landingPageId"`

	// Honeypot: hidden "Email" field no real customer sees or fills (this
	// form has no genuine email field). Bot autofillers populate it; any
	// non-empty value here means the request is spam.
	Email string `json:"email"`

	// Client-submitted best-effort private-browsing guess (see
	// client/src/utils/incognito.ts). Untrusted — a determined fraudster just
	// omits it — but catches casual repeat-order abuse when the shop's
	// ban_incognito_enabled toggle is on. Never blocks checkout on its own.
	Incognito bool `json:"incognito"`

	// Nested client object matches your new JSON payload
	Client OrderClientInput `json:"client" binding:"required"`

	// Dive validates the nested slice
	Items []OrderItemInput `json:"items" binding:"required,min=1,dive"`
}

// Add this new struct for the client
type OrderClientInput struct {
	FullName      string `json:"fullName" binding:"required"`
	PhoneNumber   string `json:"phoneNumber" binding:"required"`
	PhoneNumber2  string `json:"phoneNumber2"`
	State         string `json:"state" binding:"required"`
	StateCode     string `json:"stateCode"`
	City          string `json:"city"`
	StopdeskPoint string `json:"stopdeskPoint"`
}

// Replace your old item struct with this
type OrderItemInput struct {
	ProductID                   string  `json:"productId" binding:"required"`
	ProductVariantCombinationID string  `json:"productVariantCombinationID" binding:"required"` // Match JSON exactly
	Quantity                    uint    `json:"quantity" binding:"required,min=1"`
	Price                       float64 `json:"price"`
	// OfferID is optional and only ever used to look up which published offer's
	// discount rule applies — the resulting price is always recomputed
	// server-side (see priceForOrderItem in ordersController.go). Price above
	// is never trusted, same as everywhere else in this handler.
	OfferID *string `json:"offerId"`
}

// validOrderStatuses mirrors admin/src/pages/orders/statusConfig.ts
// STATUS_OPTIONS. The dashboard maths filter on these exact strings, so an
// arbitrary value written through the order endpoints would silently corrupt
// the KPIs.
var validOrderStatuses = map[string]bool{
	"En attente": true, "Confirmé": true, "Livré": true, "Annulé": true,
	"Retour": true, "Expedié": true, "Reporté": true,
	"Ne répond pas 1": true, "Ne répond pas 2": true, "Ne répond pas 3": true,
}

type UpdateOrderInput struct {
	ShippingMethod *string           `json:"shippingMethod"`
	ShippingPrice  *float64          `json:"shippingPrice"`
	Note           *string           `json:"note"`
	Status         string            `json:"status"`
	ReportedDate   *string           `json:"reportedDate"`
	Ouvrable       *bool             `json:"ouvrable"`
	Fragile        *bool             `json:"fragile"`
	Essayable      *bool             `json:"essayable"`
	IsShipped      *bool             `json:"isShipped"`
	ShippedViaID   *string           `json:"shippedViaId"`
	Client         *OrderClientInput `json:"client"`
	Items          []OrderItemInput  `json:"items"`
	// Merchant manual override of the recalculated total (e.g. a verbal
	// discount). Route is already shop-member gated, same trust boundary as
	// CreateOrderInput.OverrideTotalPrice.
	OverrideTotalPrice *float64 `json:"overrideTotalPrice"`
}

// Only the unfiltered first page gets cached — any status/search/date filter
// hits the DB directly. That's the view merchants have open by default and
// poll/refresh most; filtered views are one-off lookups not worth a cache key.
const ordersListCacheTTL = 15 * time.Minute

func ordersListCacheKey(shopID uuid.UUID) string {
	return fmt.Sprintf("orders:list:default:%s", shopID)
}

// invalidateOrdersListCache must be called after ANY write to an order row
// (create/update/delete/status change/ship), from any file — the cached page
// renders order fields (status, tracking, etc), not just row presence.
func invalidateOrdersListCache(shopID uuid.UUID) {
	initializers.RClient.Del(initializers.Ctx, ordersListCacheKey(shopID))
}

// orderContainsProductSQL matches orders having a live line item for the given product.
// deleted_at guard matters: editing an order's items soft-deletes the old rows
// (see UpdateOrderByShopID's tx.Delete on order_items), so without it an order still
// matches a product it no longer contains.
const orderContainsProductSQL = `EXISTS (SELECT 1 FROM order_items oi WHERE oi.order_id = orders.id AND oi.deleted_at IS NULL AND oi.product_id = ?)`

// scopeToAssignee limits a `confirmation`-role member to orders assigned to
// them; every other role (incl. an impersonating super-admin) is unscoped.
func scopeToAssignee(c *gin.Context, q *gorm.DB) *gorm.DB {
	if role, _ := c.Get("userShopRole"); role == "confirmation" {
		memberID, _ := c.Get("shopMemberID")
		return q.Where("orders.assigned_member_id = ?", memberID)
	}
	return q
}

func GetOrdersByShopID(c *gin.Context) {
	shopIDStr := c.Param("shopId")
	shopID, err := uuid.Parse(shopIDStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Invalid or missing Shop ID",
		})
		return
	}

	page := 1
	perPage := 10

	if pageString := c.Query("page"); pageString != "" {
		if parsedPage, err := strconv.Atoi(pageString); err == nil && parsedPage > 0 {
			page = parsedPage
		}
	}

	if perPageString := c.Query("perPage"); perPageString != "" {
		if parsedPerPage, err := strconv.Atoi(perPageString); err == nil && parsedPerPage > 0 {
			perPage = min(parsedPerPage, 100)
		}
	}

	status := c.Query("status")
	search := strings.TrimSpace(c.Query("search"))
	dateFrom := c.Query("dateFrom")
	dateTo := c.Query("dateTo")
	flaggedOnly := c.Query("flagged") == "true"
	productID := strings.TrimSpace(c.Query("productId"))
	platform := c.Query("platform")
	deliveryCompanyID := strings.TrimSpace(c.Query("deliveryCompanyId"))

	// A confirmatrice only ever sees orders assigned to her — never the
	// shop's shared default-view cache, which isn't scoped per-member.
	role, _ := c.Get("userShopRole")
	isConfirmatrice := role == "confirmation"

	isDefaultView := !isConfirmatrice && page == 1 && perPage == 10 && (status == "" || status == "Tous") &&
		search == "" && dateFrom == "" && dateTo == "" && !flaggedOnly && productID == "" && platform == "" &&
		deliveryCompanyID == ""

	if isDefaultView {
		if cached, err := initializers.RClient.Get(initializers.Ctx, ordersListCacheKey(shopID)).Bytes(); err == nil {
			c.Data(http.StatusOK, "application/json", cached)
			return
		}
	}

	baseQuery := initializers.DB.Model(&models.Order{}).Where("orders.shop_id = ? AND orders.is_hidden = ?", shopID, flaggedOnly)

	baseQuery = scopeToAssignee(c, baseQuery)

	if status != "" && status != "Tous" {
		baseQuery = baseQuery.Where("status IN ?", strings.Split(status, ",")) // comma-separated = multi-select
	}

	// A start date with no end date means "that single day only".
	if dateTo == "" {
		dateTo = dateFrom
	}

	if dateFrom != "" {
		if parsed, err := utils.ParseDay(dateFrom); err == nil {
			baseQuery = baseQuery.Where("orders.created_at >= ?", parsed)
		}
	}

	if dateTo != "" {
		if parsed, err := utils.ParseDay(dateTo); err == nil {
			baseQuery = baseQuery.Where("orders.created_at < ?", parsed.AddDate(0, 0, 1))
		}
	}

	if search != "" {
		likeSearch := "%" + search + "%"
		baseQuery = baseQuery.
			Joins("JOIN clients client ON client.id = orders.client_id").
			Where("client.full_name ILIKE ? OR client.phone_number LIKE ?", likeSearch, likeSearch)
	}

	if productID != "" {
		if parsedProductID, err := uuid.Parse(productID); err == nil {
			baseQuery = baseQuery.Where(orderContainsProductSQL, parsedProductID)
		}
	}

	// "organic" also covers the empty string — manually-created (admin
	// panel) orders never set ConversionSource, and the UI already renders
	// that the same as "organic" (see getSourceIcon).
	switch platform {
	case "organic":
		baseQuery = baseQuery.Where("COALESCE(orders.conversion_source, '') = '' OR orders.conversion_source = ?", platform)
	case "facebook", "tiktok":
		baseQuery = baseQuery.Where("orders.conversion_source = ?", platform)
	}

	if deliveryCompanyID != "" {
		if parsedDeliveryCompanyID, err := uuid.Parse(deliveryCompanyID); err == nil {
			baseQuery = baseQuery.Where("orders.shipped_via_id = ?", parsedDeliveryCompanyID)
		}
	}

	var totalRows int64
	if err := baseQuery.Count(&totalRows).Error; err != nil {
		RespondError(c, http.StatusInternalServerError, "Error while counting the orders", err)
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

	var orders []models.Order
	if err := baseQuery.
		Preload("Client").
		Preload("Items").
		Preload("Items.Product").
		Preload("Items.ProductVariantCombination").
		Preload("ShippedVia").
		Preload("ShippedVia.Image").
		Preload("AssignedMember").
		Preload("AssignedMember.User").
		Order("created_at DESC").
		Limit(perPage).
		Offset(offset).
		Find(&orders).Error; err != nil {
		RespondError(c, http.StatusInternalServerError, "Error retrieving the orders", err)
		return
	}

	pagination := utils.GetPaginationData(page, totalPages, "/orders")
	pagination.TotalRows = totalRows

	resp := dto.ToOrderResponses(orders)
	phones := make([]string, 0, len(orders))
	for _, o := range orders {
		phones = append(phones, o.Client.PhoneNumber)
	}
	// Meter is advisory: on error, log and serve the list without it.
	// Attached before the default-view cache write, so cached bodies carry it
	// (it can lag up to ordersListCacheTTL).
	if records, err := services.TrackRecordsByPhones(phones); err != nil {
		fmt.Println("GetOrdersByShopID: track records:", err)
	} else {
		for i := range resp {
			if r, ok := records[resp[i].Client.PhoneNumber]; ok {
				resp[i].ReturnMeter = &r
			}
		}
	}

	body, err := json.Marshal(gin.H{
		"success":    true,
		"message":    "Orders were retrieved successfully",
		"data":       resp,
		"pagination": pagination,
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "Failed to encode orders response"})
		return
	}

	if isDefaultView {
		initializers.RClient.Set(initializers.Ctx, ordersListCacheKey(shopID), body, ordersListCacheTTL)
	}

	c.Data(http.StatusOK, "application/json", body)
}

const (
	phoneOrderWindow = 30 * time.Minute
)

func phoneOrderKey(shopID uuid.UUID, phone string) string {
	return fmt.Sprintf("ratelimit:order:phone:%s:%s", shopID, phone)
}

// shopCooldownHours: 0 disables the cooldown. Falls back to the old 24h
// default if the lookup fails so a DB blip never silently turns it off.
func shopCooldownHours(shopID uuid.UUID) int {
	var h int
	if err := initializers.DB.Model(&models.Shop{}).Where("id = ?", shopID).Select("order_cooldown_hours").Scan(&h).Error; err != nil {
		return 24
	}
	return h
}

func orderCooldownCookie(shopID uuid.UUID) string {
	return "order_cd_" + shopID.String()
}

// shipLockTTL bounds how long a single "ship this order to a carrier" attempt
// (HTTP call + local status update) is allowed to hold shipLockKey — used by
// osenController.go/zrController.go/leopardController.go to close the
// double-ship race between reading order.IsShipped and writing it back true.
const shipLockTTL = 60 * time.Second

// tryShipLock takes the per-order ship lock, then re-reads is_shipped under it:
// the caller's earlier read may predate a concurrent ship that just finished.
// Not released on success (is_shipped now blocks re-ship); on failure it expires.
// ponytail: 60s must outlast the slowest carrier flow (several 10-15s calls).
func tryShipLock(orderID uuid.UUID) bool {
	if !utils.TryAcquireTickLock(shipLockKey(orderID), shipLockTTL) {
		return false
	}
	var shipped bool
	if err := initializers.DB.Model(&models.Order{}).Select("is_shipped").Where("id = ?", orderID).Scan(&shipped).Error; err != nil || shipped {
		initializers.RClient.Del(initializers.Ctx, shipLockKey(orderID))
		return false
	}
	return true
}

func shipLockKey(orderID uuid.UUID) string {
	return "ship-lock:" + orderID.String()
}

var errInsufficientStock = errors.New("insufficient stock for combination")

// errCheckoutConflict marks a checkout that failed because the cart no longer
// matches the shop's data (retired SKU, wilaya without a rate...). Client
// problem, not a server fault -> 409, never 500.
var errCheckoutConflict = errors.New("checkout conflict")

// Staff must not get the shopper's silent success: the admin would delete the
// abandoned lead it was converting while no order was saved.
func respondClientBanned(c *gin.Context) {
	c.JSON(http.StatusConflict, gin.H{"success": false, "code": "CLIENT_BANNED", "message": "This client is banned. Unban them before creating an order."})
}

func CreateOrderByShopID(c *gin.Context) {
	start := time.Now()
	defer func() {
		outcome := "success"
		if c.Writer.Status() >= 400 {
			outcome = "error"
		}
		services.OrderCreationDuration.WithLabelValues(outcome).Observe(time.Since(start).Seconds())
	}()

	var body CreateOrderInput
	if err := c.ShouldBindJSON(&body); err != nil {
		RespondError(c, http.StatusBadRequest, "Error while binding JSON request context", err)
		return
	}

	// The shop is always the path segment — never body.ShopID. Without this,
	// staff of shop A could POST {"shopId":"B",...} to /shops/A/orders and
	// inject an order into shop B (wrong fraud screening, wrong quota, fires
	// B's CAPI Purchase event). See important.todo LAUNCH BLOCKER 5.
	parsedShopID, err := uuid.Parse(c.Param("shopId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid Shop ID format"})
		return
	}
	if body.ShopID != "" && body.ShopID != parsedShopID.String() {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Shop ID mismatch"})
		return
	}

	// Honeypot short-circuit: as early as possible, before any DB round trip.
	// A real customer never sees this field; a bot autofiller that populates
	// it gets the same silent-success response as the banned-client paths.
	if strings.TrimSpace(body.Email) != "" {
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"message": "Order received successfully",
		})
		return
	}

	// A suspended shop's storefront/landing pages must stop accepting orders
	// too, not just stop rendering — a customer who already has the checkout
	// page open (or hits this endpoint directly) could otherwise still order
	// from a suspended shop. See important.todo LAUNCH BLOCKER 6.
	if active, err := services.IsShopActive(parsedShopID); err != nil || !active {
		c.JSON(http.StatusForbidden, gin.H{
			"success": false,
			"message": "This store is not currently accepting orders.",
			"code":    "SHOP_UNAVAILABLE",
		})
		return
	}

	if err := services.CheckOrderLimit(parsedShopID); err != nil {
		if errors.Is(err, services.ErrPlanLimitReached) {
			c.JSON(http.StatusForbidden, gin.H{
				"success": false,
				"message": "This store has reached its order limit for the current plan and cannot accept new orders right now.",
				"code":    "PLAN_LIMIT_REACHED",
			})
			return
		}
		RespondError(c, http.StatusInternalServerError, "Failed to verify plan limits", err)
		return
	}

	isStaffOrder := middleware.IsStaffOrder(c)

	// Per-browser, per-shop 24h cooldown. Unlike the guards below, this is an
	// honest UX rule — tell the customer, don't fake success. Staff placing
	// orders from the dashboard aren't the customer this guards against.
	cooldownHours := shopCooldownHours(parsedShopID)
	if !isStaffOrder && cooldownHours > 0 {
		if _, err := c.Cookie(orderCooldownCookie(parsedShopID)); err == nil {
			c.JSON(http.StatusTooManyRequests, gin.H{
				"success": false,
				"message": "لقد قمت بطلب من هذا المتجر مؤخراً. يرجى الانتظار قبل إرسال طلب آخر.",
				"code":    "ORDER_COOLDOWN",
			})
			return
		}
	}

	// Server-side enforcement of the same 05/06/07 + 8-digit rule the client
	// checks in OrderForm.tsx — hitting this endpoint directly bypasses the
	// client entirely, so it must be re-checked here.
	body.Client.PhoneNumber = services.NormalizePhone(body.Client.PhoneNumber)
	if body.Client.PhoneNumber2 != "" {
		body.Client.PhoneNumber2 = services.NormalizePhone(body.Client.PhoneNumber2)
	}
	if !services.IsValidPhoneNumber(body.Client.PhoneNumber) {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Invalid phone number format",
		})
		return
	}

	// Banned-client short circuit: a client id banned by the owner (via
	// BanOrderClient) never touches the DB again — no client row, no order
	// row, nothing to review or clean up. Same silent-success response as
	// the phone rate limit below, so the troll sees an ordinary success page.
	banPlatform, banClientID := "", ""
	switch body.ConversionSource {
	case "facebook":
		banPlatform, banClientID = "facebook", body.FBp
	case "tiktok":
		banPlatform, banClientID = "tiktok", body.TTp
	}

	if banClientID != "" {
		// Owner master switch per platform; lookup error keeps the ban enforced.
		col := "ban_facebook_id_enabled"
		if banPlatform == "tiktok" {
			col = "ban_tiktok_id_enabled"
		}
		enabled := true
		initializers.DB.Model(&models.Shop{}).Where("id = ?", parsedShopID).Pluck(col, &enabled)
		if !enabled {
			banClientID = ""
		}
	}

	if banClientID != "" {
		var banned models.FlaggedClient
		// resolved_at IS NULL: a flag a super admin/support agent dismissed
		// as a false positive (super-admin fraud review page) must stop
		// blocking this client's orders — see FlaggedClient.ResolvedAt.
		isBanned := initializers.DB.
			Where("shop_id = ? AND platform = ? AND client_id = ? AND resolved_at IS NULL", parsedShopID, banPlatform, banClientID).
			First(&banned).Error == nil

		if isBanned {
			fmt.Println("CreateOrderByShopID: dropped order, banned platform client:", parsedShopID, banPlatform, banClientID)
			if isStaffOrder {
				respondClientBanned(c)
				return
			}
			c.JSON(http.StatusOK, gin.H{
				"success": true,
				"message": "Order received successfully",
			})
			return
		}
	}

	// Phone-based ban short circuit: complementary to the fbp/ttp mechanism
	// above — catches clients banned via BanOrderClient's organic fallback
	// (see BanOrderClient), who never had a platform click-id to ban by.
	var banCheckClient models.Client
	if initializers.DB.
		Where("phone_number = ? AND shop_id = ?", body.Client.PhoneNumber, parsedShopID).
		First(&banCheckClient).Error == nil && banCheckClient.Banned {
		fmt.Println("CreateOrderByShopID: dropped order, banned client phone:", parsedShopID, body.Client.PhoneNumber)
		if isStaffOrder {
			respondClientBanned(c)
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"message": "Order received successfully",
		})
		return
	}

	// Phone-per-shop rate limit: 1 order per 30 min. A repeat hit within the
	// window still creates the order (nothing is lost — a double-click or a
	// genuine second purchase both keep their row), just shadow-hidden like
	// any other fraud signal below, so the merchant can review and unhide it.
	phoneKey := phoneOrderKey(parsedShopID, body.Client.PhoneNumber)
	set, redisErr := initializers.RClient.SetNX(initializers.Ctx, phoneKey, 1, phoneOrderWindow).Result()
	rateLimited := !isStaffOrder && (redisErr == nil && !set)

	var order models.Order
	clientUserAgent := c.Request.UserAgent()
	clientIP := c.ClientIP()

	// Fraud-signal evaluation (incognito/vpn/datacenter shadow-ban, see
	// services.FraudHiddenReason). Staff-placed orders are exempt — same
	// reasoning as the rate limits above, and this is a network call, so it
	// must run before the transaction opens, never inside it.
	fraudHiddenReason := ""
	if rateLimited {
		fraudHiddenReason = services.HiddenReasonRateLimited
	}
	if !isStaffOrder {
		var shopFraudSettings models.Shop
		hasSettings := initializers.DB.
			Select("ban_incognito_enabled", "ban_vpn_enabled", "ban_datacenter_enabled").
			First(&shopFraudSettings, "id = ?", parsedShopID).Error == nil

		if hasSettings && (shopFraudSettings.BanIncognitoEnabled || shopFraudSettings.BanVpnEnabled || shopFraudSettings.BanDatacenterEnabled) {
			var priv utils.IPPrivacy
			if shopFraudSettings.BanVpnEnabled || shopFraudSettings.BanDatacenterEnabled {
				// Fail open: a lookup error leaves priv zero-valued, so
				// FraudHiddenReason can never flag on it.
				priv, _ = services.ClassifyIP(clientIP)
			}
			if reason := services.FraudHiddenReason(shopFraudSettings, body.Incognito, priv); reason != "" {
				fraudHiddenReason = reason
			}
		}
	}

	// 1. ACID Transaction block to securely update tables together
	err = initializers.DB.Transaction(func(tx *gorm.DB) error {
		var client models.Client
		// FIX 1: Search for the client by phone number AND the specific Shop ID
		err := tx.Where("phone_number = ? AND shop_id = ?", body.Client.PhoneNumber, parsedShopID).First(&client).Error
		if err != nil {
			if err == gorm.ErrRecordNotFound {
				client = models.Client{
					ShopID:        parsedShopID,
					FullName:      body.Client.FullName,
					PhoneNumber:   body.Client.PhoneNumber,
					PhoneNumber2:  body.Client.PhoneNumber2,
					State:         body.Client.State,
					StateCode:     body.Client.StateCode,
					City:          body.Client.City,
					StopdeskPoint: body.Client.StopdeskPoint,
				}
				// Concurrent first orders from one new phone race on idx_shop_phone:
				// DoNothing then re-select so the loser reuses the winner's row.
				if createErr := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&client).Error; createErr != nil {
					return createErr
				}
				if client.ID == uuid.Nil {
					if selErr := tx.Where("phone_number = ? AND shop_id = ?", body.Client.PhoneNumber, parsedShopID).First(&client).Error; selErr != nil {
						return selErr
					}
				}
			} else {
				return err
			}
		} else {
			// Existing client: refresh their stored info so it reflects this latest
			// order rather than staying frozen on whatever their first order had.
			updates := map[string]any{
				"full_name":      body.Client.FullName,
				"phone_number2":  body.Client.PhoneNumber2,
				"state":          body.Client.State,
				"state_code":     body.Client.StateCode,
				"city":           body.Client.City,
				"stopdesk_point": body.Client.StopdeskPoint,
			}
			if updErr := tx.Model(&models.Client{}).
				Where("id = ? AND shop_id = ?", client.ID, parsedShopID).
				Updates(updates).Error; updErr != nil {
				return updErr
			}
			client.FullName = body.Client.FullName
			client.PhoneNumber2 = body.Client.PhoneNumber2
			client.State = body.Client.State
			client.StateCode = body.Client.StateCode
			client.City = body.Client.City
			client.StopdeskPoint = body.Client.StopdeskPoint
		}

		var orderItems []models.OrderItem
		var calculatedTotalPrice float64

		// 2. Loop and map checkout lines into database OrderItems structures.
		// Price and ProductID are never taken from the client — both are looked
		// up from the combination's own DB row inside this tx, scoped to this
		// shop, so a tampered checkout payload can't set an arbitrary price or
		// attach an item to a product it doesn't belong to.
		comboIDs := make([]uuid.UUID, 0, len(body.Items))
		for _, item := range body.Items {
			comboID, parseErr := uuid.Parse(item.ProductVariantCombinationID)
			if parseErr != nil {
				return fmt.Errorf("invalid combination uuid provided: %s", item.ProductVariantCombinationID)
			}
			comboIDs = append(comboIDs, comboID)
		}

		comboByID, err := services.FetchCombinationsForShop(tx, parsedShopID, comboIDs)
		if err != nil {
			return err
		}

		// Offer-linked items (offerId set) get their price recomputed from the
		// offer's own discount rule — never from combo.Price alone, and never
		// from the client's item.Price. An offerId that doesn't resolve to a
		// published offer owned by this shop is silently ignored and the item
		// falls back to plain combo.Price, same as an item with no offerId.
		offerIDs := make([]*string, len(body.Items))
		for i, item := range body.Items {
			offerIDs[i] = item.OfferID
		}
		offerByID, err := services.FetchPublishedOffersForShop(tx, parsedShopID, offerIDs)
		if err != nil {
			return err
		}
		// Landing-page overrides change the price the customer was shown, so
		// charge the same. Shop-scoped query: a foreign/unknown LP id just
		// yields no overrides (base offer price). Errors fall back to base too.
		if lpID, perr := uuid.Parse(strings.TrimSpace(body.LandingPageID)); perr == nil && len(offerByID) > 0 {
			var overrides []models.OfferPageOverride
			// Savepoint: a failed query would otherwise abort the whole pg tx.
			tx.SavePoint("lp_overrides")
			if tx.Where("shop_id = ? AND landing_page_id = ?", parsedShopID, lpID).Find(&overrides).Error == nil {
				services.ApplyLandingPageOverrides(offerByID, overrides)
			} else {
				tx.RollbackTo("lp_overrides")
			}
		}

		// A quantity_upsell package chosen across multiple variants arrives as
		// several OrderItems sharing one offerId, each carrying only its own
		// slice of the package. Tier lookup needs the full package size, not
		// any single line's quantity — sum per offerId up front.
		packageQtyByOffer := map[string]uint{}
		for _, item := range body.Items {
			if item.OfferID != nil {
				packageQtyByOffer[*item.OfferID] += item.Quantity
			}
		}

		for i, item := range body.Items {
			combo, ok := comboByID[comboIDs[i]]
			if !ok {
				return fmt.Errorf("%w: combination not found for this shop: %s", errCheckoutConflict, item.ProductVariantCombinationID)
			}

			// ponytail: stock is authoritative here but not row-locked — two
			// concurrent checkouts can both pass this check for the last unit.
			// Acceptable: real decrement happens at ship time (see
			// DecrementOrderItemsStock), where a merchant reviews before
			// committing. This just stops an obviously-oversold cart at
			// order time instead of silently accepting it.
			//
			// LAUNCH BLOCKER 13, OWNER DECIDED 2026-09-28: skipped entirely
			// for a product that doesn't track stock — Variant.Quantity
			// defaults to 0 and most dropshippers never set it, so enforcing
			// this unconditionally would reject every order from those shops.
			if combo.Product.TrackStock && int(item.Quantity) > combo.Quantity {
				return fmt.Errorf("%w: %s", errInsufficientStock, combo.ID)
			}

			packageQty := item.Quantity
			if item.OfferID != nil {
				packageQty = packageQtyByOffer[*item.OfferID]
			}
			unitPrice, lineTotal := services.PricedOrderItem(combo, item.Quantity, packageQty, item.OfferID, offerByID)

			orderItems = append(orderItems, models.OrderItem{
				ProductID:                   combo.ProductID,
				ProductVariantCombinationID: combo.ID,
				Quantity:                    item.Quantity,
				Price:                       unitPrice,
			})

			calculatedTotalPrice += lineTotal
		}

		// Coupon discount is recomputed server-side, never trusted from the client —
		// same trust boundary as the item-price total above. An invalid, inactive, or
		// out-of-scope code is silently ignored so checkout never fails on a stale promo.
		var couponID *uuid.UUID
		var discountAmount float64
		if code := strings.TrimSpace(body.CouponCode); code != "" {
			var coupon models.Coupon
			if err := tx.Preload("Products").Preload("LandingPages").
				Where("shop_id = ? AND UPPER(code) = ?", parsedShopID, strings.ToUpper(code)).
				First(&coupon).Error; err == nil {
				productIDs := make([]uuid.UUID, len(orderItems))
				for i, oi := range orderItems {
					productIDs[i] = oi.ProductID
				}
				// discount only the lines the coupon is scoped to, not the whole cart
				eligible := 0.0
				for _, oi := range orderItems {
					if couponScopeMatches(coupon, []uuid.UUID{oi.ProductID}) {
						eligible += oi.Price * float64(oi.Quantity)
					}
				}
				if discount, matched := couponDiscount(coupon, productIDs, eligible); matched {
					discountAmount = discount
					couponID = &coupon.ID
					calculatedTotalPrice -= discountAmount
				}
			}
		}

		// Shipping price is looked up from this shop's DeliveryRate for the
		// client's wilaya, never trusted from body.ShippingPrice.
		wilayaID, atoiErr := strconv.Atoi(body.Client.StateCode)
		if atoiErr != nil {
			return fmt.Errorf("%w: invalid or missing wilaya code: %q", errCheckoutConflict, body.Client.StateCode)
		}
		var rate models.DeliveryRate
		if err := tx.Where("shop_id = ? AND wilaya_id = ?", parsedShopID, wilayaID).First(&rate).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("%w: no delivery rate for wilaya %d", errCheckoutConflict, wilayaID)
			}
			return err
		}
		var shop models.Shop
		if err := tx.Select("free_delivery_enabled").First(&shop, "id = ?", parsedShopID).Error; err != nil {
			return err
		}
		shippingPrice, shipErr := services.ResolveShipping(rate, body.ShippingMethod, shop.FreeDeliveryEnabled)
		if shipErr != nil {
			return fmt.Errorf("%w: %v", errCheckoutConflict, shipErr)
		}
		calculatedTotalPrice += shippingPrice

		// Staff placing the order manually can override the final total (e.g.
		// a verbal discount). Only trusted when IsStaffOrder verified real
		// shop membership above — anonymous checkout can send this field too
		// but it's silently ignored, same trust boundary as item.Price.
		if middleware.IsStaffOrder(c) && body.OverrideTotalPrice != nil {
			calculatedTotalPrice = *body.OverrideTotalPrice
		}

		// A cussword name only HIDES this order for the owner to review. It must
		// not auto-ban the browser: a ban silently drops every future order from
		// that client with no row at all, so one false positive = a real
		// customer's sales vanish unseen. Bans stay a manual owner action
		// (BanOrderClient).
		containsCussword := utils.ContainsBannedWords(body.Client.FullName)

		hiddenReason := fraudHiddenReason
		if containsCussword {
			hiddenReason = services.HiddenReasonCussword
		}

		// Attribution only — an unparseable or missing landing page id just means this
		// order isn't attributed to one, never a reason to fail checkout.
		var landingPageID *uuid.UUID
		if trimmed := strings.TrimSpace(body.LandingPageID); trimmed != "" {
			if parsed, parseErr := uuid.Parse(trimmed); parseErr == nil {
				// Must be this shop's page: a deleted or foreign id would break the FK
				// (losing the order) or credit another shop's experiment.
				var n int64
				if tx.Model(&models.LandingPage{}).Where("id = ? AND shop_id = ?", parsed, parsedShopID).Count(&n).Error == nil && n > 0 {
					landingPageID = &parsed
				}
			}
		}

		// Converted lead: the order keeps the customer's ad attribution, not the
		// staff browser's. Applied after the ban checks above on purpose.
		fromAbandoned := false
		if leadID, parseErr := uuid.Parse(body.AbandonedLeadID); parseErr == nil && isStaffOrder {
			var lead models.AbandonedLead
			res := tx.Where("id = ? AND shop_id = ?", leadID, parsedShopID).Limit(1).Find(&lead)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected > 0 {
				fromAbandoned = true
				body.ConversionSource = lead.ConversionSource
				body.FBclid, body.FBc, body.FBp = lead.FBclid, lead.FBc, lead.FBp
				// A click id proves an ad click (fbp alone does not: set on any visit).
				if (body.ConversionSource == "" || body.ConversionSource == "organic") && (lead.FBclid != "" || lead.FBc != "") {
					body.ConversionSource = "facebook"
				}
				body.AdAttribution = lead.AdAttribution
				clientIP, clientUserAgent = lead.ClientIP, lead.ClientUserAgent
			}
		}

		order = models.Order{
			FromAbandoned:  fromAbandoned,
			ShopID:         parsedShopID,
			ClientID:       client.ID,
			State:          client.State,
			StateCode:      client.StateCode,
			City:           client.City,
			StopdeskPoint:  client.StopdeskPoint,
			ShippingMethod: body.ShippingMethod,
			ShippingPrice:  shippingPrice,
			TotalPrice:     calculatedTotalPrice,
			Status:         "En attente",
			Note:           body.Note,
			CouponID:       couponID,
			DiscountAmount: discountAmount,
			// FIX 3: Map the missing boolean flags from the body
			Ouvrable:         body.Ouvrable,
			Fragile:          body.Fragile,
			Essayable:        body.Essayable,
			FBclid:           body.FBclid,
			FBc:              body.FBc,
			FBp:              body.FBp,
			TTclid:           body.TTclid,
			TTp:              body.TTp,
			ConversionSource: body.ConversionSource,
			AdAttribution:    body.AdAttribution.Clean(),
			PageURL:          body.PageURL,
			LandingPageID:    landingPageID,
			IsHidden:         containsCussword || fraudHiddenReason != "",
			HiddenReason:     hiddenReason,
			ClientIP:         clientIP,
			ClientUserAgent:  clientUserAgent,
			Items:            orderItems,
		}

		if createOrderErr := tx.Omit("Client", "Items.Product", "Items.ProductVariantCombination").Create(&order).Error; createOrderErr != nil {
			return createOrderErr
		}

		// Best-effort round-robin assignment to an eligible confirmatrice — never
		// fails checkout (mirrors DecideExperimentIfReady below). Skipped for
		// shadow-hidden orders: a confirmatrice would never see it in her queue
		// anyway (flagged view is owner-only), so assigning it just burns a
		// round-robin turn she never gets credit for.
		if !order.IsHidden {
			// Savepoint: a SQL error would otherwise abort the whole pg tx.
			tx.SavePoint("auto_assign")
			if assignErr := services.AutoAssignOrder(tx, parsedShopID, &order); assignErr != nil {
				tx.RollbackTo("auto_assign")
				fmt.Println("AutoAssignOrder: failed to auto-assign order:", assignErr)
			}
		}

		// A completed order means this phone number is no longer "abandoned" —
		// soft-delete any prior abandoned lead so it stops being counted/shown as one.
		if delErr := tx.Where("shop_id = ? AND phone_number = ?", parsedShopID, body.Client.PhoneNumber).
			Delete(&models.AbandonedLead{}).Error; delErr != nil {
			return delErr
		}

		// A/B test winner check — best-effort, must never fail checkout.
		if landingPageID != nil {
			// It swallows its own errors, so probe afterwards: if a SQL error left
			// the pg tx aborted, roll back to the savepoint so commit still works.
			tx.SavePoint("decide_exp")
			services.DecideExperimentIfReady(tx, *landingPageID)
			if tx.Exec("SELECT 1").Error != nil {
				tx.RollbackTo("decide_exp")
			}
		}

		return nil
	})

	if err != nil {
		// failed checkout must not burn the 30-min phone window: the fixed retry would be shadow-hidden
		if set {
			initializers.RClient.Del(initializers.Ctx, phoneKey)
		}
		if errors.Is(err, errInsufficientStock) {
			c.JSON(http.StatusConflict, gin.H{
				"success": false,
				"message": "One or more items no longer have enough stock available",
				"code":    "INSUFFICIENT_STOCK",
			})
			return
		}
		if errors.Is(err, errCheckoutConflict) {
			c.JSON(http.StatusConflict, gin.H{"success": false, "message": "Your cart or delivery selection is no longer available, please refresh and retry"})
			return
		}
		RespondError(c, http.StatusInternalServerError, "Failed saving records inside database transactions securely", err)
		return
	}

	// 3. Async side-effects (email, Meta CAPI, live broadcast) run on the
	// bounded order-event worker pool — see controllers/orderEvents.go.
	enqueueEvent(orderEventPayload{OrderID: order.ID, IsStaffOrder: isStaffOrder})

	InvalidateDashboardCache(parsedShopID)
	InvalidateProductCaches(uuid.Nil, parsedShopID)
	invalidateOrdersListCache(parsedShopID)
	initializers.RClient.Del(initializers.Ctx, services.LandingPagesCacheKeyByShop(parsedShopID))

	isProduction := utils.SecureCookies()
	c.SetSameSite(utils.CookieSameSite())
	if cooldownHours > 0 {
		c.SetCookie(orderCooldownCookie(parsedShopID), "1", cooldownHours*60*60, "/", "", isProduction, true)
	}

	c.JSON(http.StatusOK, gin.H{
		"success":  true,
		"message":  "The order was created successfully",
		"order_id": order.ID,
		// false for shadow-hidden (fraud/duplicate) orders: the browser must not
		// fire Purchase pixels for them, same as the server-side CAPI skip.
		"track": !order.IsHidden,
	})
}

func IndexOrderByShopID(c *gin.Context) {
	shopIDStr := c.Param("shopId")
	shopID, err := uuid.Parse(shopIDStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Invalid or missing Shop ID parameter",
		})
		return
	}

	orderIDStr := c.Param("id")
	orderID, err := uuid.Parse(orderIDStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Invalid Order ID format",
		})
		return
	}

	var order models.Order

	err = scopeToAssignee(c, initializers.DB.
		Model(&models.Order{}).
		Where("id = ? AND shop_id = ?", orderID, shopID)).
		Preload("Client").
		Preload("Items").
		Preload("Items.Product").
		Preload("Items.Product.Images").
		Preload("Items.ProductVariantCombination").
		Preload("Items.ProductVariantCombination.Option1").
		Preload("Items.ProductVariantCombination.Option2").
		Preload("Items.ProductVariantCombination.Option3").
		Preload("ShippedVia").
		Preload("ShippedVia.Image").
		First(&order).Error

	if err != nil {
		if err == gorm.ErrRecordNotFound {
			c.JSON(http.StatusNotFound, gin.H{
				"success": false,
				"message": "Order not found or does not belong to this shop",
			})
			return
		}

		RespondError(c, http.StatusInternalServerError, "Database error while fetching order details", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "Order was retrieved successfully",
		"data":    dto.ToOrderResponse(order),
	})
}

type FileExportResponse struct {
	StatusCode int
	FileBytes  []byte
	FileName   string
	MimeType   string
	Error      error
}

func ExportAsExcel(c *gin.Context) {
	var body []models.Order

	err := c.ShouldBindJSON(&body)
	if err != nil {
		RespondError(c, http.StatusInternalServerError, "error while parsing the body", err)
		return
	}

	// generate excel file
	excelBytes, err := utils.GenerateExcel(body)
	var result FileExportResponse
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"success": false,
			"message": "failed to generate the excel file",
		})
		return
	}

	result = FileExportResponse{
		StatusCode: http.StatusOK,
		FileBytes:  excelBytes,
		FileName:   "orders.xlsx",
		MimeType:   "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	}

	c.Header("Content-Description", "File Transfer")
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=%s", result.FileName))
	c.Data(result.StatusCode, result.MimeType, result.FileBytes)
}

func UpdateOrderByShopID(c *gin.Context) {
	shopIDStr := c.Param("shopId")
	shopID, err := uuid.Parse(shopIDStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Invalid or missing Shop ID",
		})
		return
	}

	orderIDStr := c.Param("id")
	orderID, err := uuid.Parse(orderIDStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Invalid Order ID format",
		})
		return
	}

	var body UpdateOrderInput
	if err := c.ShouldBindJSON(&body); err != nil {
		RespondError(c, http.StatusBadRequest, "Error while binding JSON request context", err)
		return
	}
	if s := strings.TrimSpace(body.Status); s != "" && !validOrderStatuses[s] {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid order status"})
		return
	}
	if body.Client != nil {
		body.Client.PhoneNumber = services.NormalizePhone(body.Client.PhoneNumber)
		if !services.IsValidPhoneNumber(body.Client.PhoneNumber) {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid phone number"})
			return
		}
	}
	if role, _ := c.Get("userShopRole"); role == "confirmation" && (body.OverrideTotalPrice != nil || body.IsShipped != nil) {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "Not allowed for your role"})
		return
	}

	var oldStatus string

	err = initializers.DB.Transaction(func(tx *gorm.DB) error {
		var order models.Order
		if err := scopeToAssignee(c, tx.
			Preload("Client").
			Preload("Items.Product"). // DecrementOrderItemsStock reads Product.TrackStock
			Where("id = ? AND shop_id = ?", orderID, shopID)).
			First(&order).Error; err != nil {
			return err
		}
		oldStatus = order.Status

		if body.Client != nil {
			if err := tx.Model(&models.Client{}).
				Where("id = ? AND shop_id = ?", order.ClientID, shopID).
				Updates(map[string]any{
					"full_name":      body.Client.FullName,
					"phone_number":   body.Client.PhoneNumber,
					"state":          body.Client.State,
					"state_code":     body.Client.StateCode,
					"city":           body.Client.City,
					"stopdesk_point": body.Client.StopdeskPoint,
				}).Error; err != nil {
				return err
			}
			if err := tx.Model(&models.Order{}).Where("id = ?", order.ID).Updates(map[string]any{
				"state":          body.Client.State,
				"state_code":     body.Client.StateCode,
				"city":           body.Client.City,
				"stopdesk_point": body.Client.StopdeskPoint,
			}).Error; err != nil {
				return err
			}
		}

		// Shipping price is only recomputed when the caller signals intent to
		// change it (body.ShippingPrice != nil); the value stored is always
		// looked up from DeliveryRate, never taken from the client.
		shippingPrice := order.ShippingPrice
		if body.ShippingPrice != nil {
			method := order.ShippingMethod
			if body.ShippingMethod != nil {
				method = *body.ShippingMethod
			}
			stateCode := order.Client.StateCode
			if body.Client != nil {
				stateCode = body.Client.StateCode
			}

			wilayaID, atoiErr := strconv.Atoi(stateCode)
			if atoiErr != nil {
				return fmt.Errorf("%w: invalid or missing wilaya code: %q", errCheckoutConflict, stateCode)
			}
			var rate models.DeliveryRate
			if err := tx.Where("shop_id = ? AND wilaya_id = ?", shopID, wilayaID).First(&rate).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return fmt.Errorf("%w: no delivery rate for wilaya %d", errCheckoutConflict, wilayaID)
				}
				return err
			}
			var shop models.Shop
			if err := tx.Select("free_delivery_enabled").First(&shop, "id = ?", shopID).Error; err != nil {
				return err
			}
			resolved, shipErr := services.ResolveShipping(rate, method, shop.FreeDeliveryEnabled)
			if shipErr != nil {
				return fmt.Errorf("%w: %v", errCheckoutConflict, shipErr)
			}
			shippingPrice = resolved
		}
		// A status-only (or note/flag-only) PATCH must not touch the stored total
		// (coupon, staff override, offer pricing would be lost).
		repriced := len(body.Items) > 0 || body.ShippingPrice != nil || body.ShippingMethod != nil
		calculatedTotalPrice := shippingPrice
		newOrderItems := make([]models.OrderItem, 0)

		if len(body.Items) > 0 {
			if err := tx.Where("order_id = ?", order.ID).Delete(&models.OrderItem{}).Error; err != nil {
				return err
			}

			// Price and ProductID are looked up from the combination's own DB
			// row, scoped to this shop — never taken from the client body.
			comboIDs := make([]uuid.UUID, 0, len(body.Items))
			for _, item := range body.Items {
				comboID, parseErr := uuid.Parse(item.ProductVariantCombinationID)
				if parseErr != nil {
					return fmt.Errorf("invalid combination uuid provided: %s", item.ProductVariantCombinationID)
				}
				comboIDs = append(comboIDs, comboID)
			}

			comboByID, err := services.FetchCombinationsForShop(tx, shopID, comboIDs)
			if err != nil {
				return err
			}

			// Reprice through services.PricedOrderItem — same offer-aware logic
			// order creation uses — instead of combo.Price directly, so editing
			// an order's items no longer silently drops any offer discount that
			// was originally applied.
			offerIDs := make([]*string, len(body.Items))
			for i, item := range body.Items {
				offerIDs[i] = item.OfferID
			}
			offerByID, err := services.FetchPublishedOffersForShop(tx, shopID, offerIDs)
			if err != nil {
				return err
			}

			packageQtyByOffer := map[string]uint{}
			for _, item := range body.Items {
				if item.OfferID != nil {
					packageQtyByOffer[*item.OfferID] += item.Quantity
				}
			}

			for i, item := range body.Items {
				combo, ok := comboByID[comboIDs[i]]
				if !ok {
					return fmt.Errorf("%w: combination not found for this shop: %s", errCheckoutConflict, item.ProductVariantCombinationID)
				}

				packageQty := item.Quantity
				if item.OfferID != nil {
					packageQty = packageQtyByOffer[*item.OfferID]
				}
				unitPrice, lineTotal := services.PricedOrderItem(combo, item.Quantity, packageQty, item.OfferID, offerByID)

				newOrderItems = append(newOrderItems, models.OrderItem{
					OrderID:                     order.ID,
					ProductID:                   combo.ProductID,
					ProductVariantCombinationID: combo.ID,
					Quantity:                    item.Quantity,
					Price:                       unitPrice,
				})

				calculatedTotalPrice += lineTotal
			}

			if err := tx.Create(&newOrderItems).Error; err != nil {
				return err
			}
			// stock ops below must see the new lines, not the pre-edit ones
			if err := tx.Preload("Product").Where("order_id = ?", order.ID).Find(&order.Items).Error; err != nil {
				return err
			}
		} else {
			var existingItems []models.OrderItem
			if err := tx.Where("order_id = ?", order.ID).Find(&existingItems).Error; err != nil {
				return err
			}

			for _, item := range existingItems {
				calculatedTotalPrice += item.Price * float64(item.Quantity)
			}
		}

		updates := map[string]any{}
		switch {
		case body.OverrideTotalPrice != nil:
			updates["total_price"] = *body.OverrideTotalPrice
		case repriced:
			updates["total_price"] = max(calculatedTotalPrice-order.DiscountAmount, 0)
		}
		if repriced {
			updates["shipping_price"] = shippingPrice
		}

		if body.ShippingMethod != nil {
			updates["shipping_method"] = *body.ShippingMethod
		}

		if body.Note != nil {
			updates["note"] = *body.Note
		}

		if body.Ouvrable != nil {
			updates["ouvrable"] = *body.Ouvrable
		}

		if body.Fragile != nil {
			updates["fragile"] = *body.Fragile
		}

		if body.Essayable != nil {
			updates["essayable"] = *body.Essayable
		}

		if strings.TrimSpace(body.Status) != "" {
			updates["status"] = body.Status
		}

		if body.ReportedDate != nil {
			if strings.TrimSpace(*body.ReportedDate) == "" {
				updates["reported_date"] = nil
			} else if parsed, parseErr := time.Parse("2006-01-02", *body.ReportedDate); parseErr == nil {
				updates["reported_date"] = parsed
			}
		}

		if body.IsShipped != nil {
			updates["is_shipped"] = *body.IsShipped
			if *body.IsShipped && !order.IsShipped {
				if err := services.DecrementOrderItemsStock(tx, order.Items); err != nil {
					return err
				}
				updates["shipped_at"] = time.Now()
				if body.ShippedViaID != nil {
					if shippedViaID, parseErr := uuid.Parse(*body.ShippedViaID); parseErr == nil {
						updates["shipped_via_id"] = shippedViaID
					}
				}
			} else if !*body.IsShipped && order.IsShipped {
				// ponytail: mirror of the ship branch, else true->false->true double-decrements
				if err := services.RestoreOrderItemsStock(tx, order.Items); err != nil {
					return err
				}
			}
		}

		if err := tx.Model(&models.Order{}).
			Where("id = ? AND shop_id = ?", order.ID, shopID).
			Updates(updates).Error; err != nil {
			return err
		}

		return nil
	})

	if err != nil {
		if err == gorm.ErrRecordNotFound {
			c.JSON(http.StatusNotFound, gin.H{
				"success": false,
				"message": "Order not found or does not belong to this shop",
			})
			return
		}

		if errors.Is(err, errCheckoutConflict) {
			c.JSON(http.StatusConflict, gin.H{"success": false, "message": "Delivery selection or items are no longer available, please refresh and retry"})
			return
		}

		if strings.Contains(strings.ToLower(err.Error()), "duplicate key") {
			c.JSON(http.StatusConflict, gin.H{"success": false, "message": "Another client already uses this phone number"})
			return
		}

		RespondError(c, http.StatusInternalServerError, "Failed updating order securely inside database transaction", err)
		return
	}

	if strings.TrimSpace(body.Status) != "" && body.Status != oldStatus {
		utils.LogAudit(c, "order.status_changed", "Order", &orderID, map[string]string{
			"from": oldStatus,
			"to":   body.Status,
		})
		enqueueEvent(orderEventPayload{OrderID: orderID, Kind: "status"})
	}

	var updatedOrder models.Order
	if err := initializers.DB.
		Preload("Client").
		Preload("Items").
		Preload("Items.Product").
		Preload("Items.ProductVariantCombination").
		First(&updatedOrder, "id = ? AND shop_id = ?", orderID, shopID).Error; err != nil {
		RespondError(c, http.StatusInternalServerError, "Order updated but failed to reload final payload", err)
		return
	}

	InvalidateDashboardCache(shopID)
	invalidateOrdersListCache(shopID)

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "Order was updated successfully",
		"data":    dto.ToOrderResponse(updatedOrder),
	})
}

// GetOrderStatusHistory lists who changed an order's status and when.
// Owner-only — route-gated so confirmatrices can't see who's watching them.
func GetOrderStatusHistory(c *gin.Context) {
	shopIDStr := c.Param("shopId")
	shopID, err := uuid.Parse(shopIDStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Invalid or missing Shop ID",
		})
		return
	}

	orderIDStr := c.Param("id")
	orderID, err := uuid.Parse(orderIDStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Invalid Order ID format",
		})
		return
	}

	var order models.Order
	if err := initializers.DB.
		Select("id").
		First(&order, "id = ? AND shop_id = ?", orderID, shopID).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			c.JSON(http.StatusNotFound, gin.H{
				"success": false,
				"message": "Order not found or does not belong to this shop",
			})
			return
		}

		RespondError(c, http.StatusInternalServerError, "Database error while looking up order", err)
		return
	}

	var logs []models.AuditLog
	if err := initializers.DB.
		Where("target_type = ? AND target_id = ? AND action = ?", "Order", orderID, "order.status_changed").
		Order("created_at DESC").
		Find(&logs).Error; err != nil {
		RespondError(c, http.StatusInternalServerError, "Failed to fetch order status history", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    dto.ToOrderStatusLogs(logs),
	})
}

func DeleteOrderByShopID(c *gin.Context) {
	shopIDStr := c.Param("shopId")
	shopID, err := uuid.Parse(shopIDStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Invalid or missing Shop ID",
		})
		return
	}

	orderIDStr := c.Param("id")
	orderID, err := uuid.Parse(orderIDStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Invalid Order ID format",
		})
		return
	}

	var order models.Order
	if err := initializers.DB.
		First(&order, "id = ? AND shop_id = ?", orderID, shopID).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			c.JSON(http.StatusNotFound, gin.H{
				"success": false,
				"message": "Order not found or does not belong to this shop",
			})
			return
		}

		RespondError(c, http.StatusInternalServerError, "Database error while finding order before deletion", err)
		return
	}

	if err := initializers.DB.Delete(&order).Error; err != nil {
		RespondError(c, http.StatusInternalServerError, "Failed to delete order", err)
		return
	}

	InvalidateDashboardCache(shopID)
	InvalidateProductCaches(uuid.Nil, shopID)
	invalidateOrdersListCache(shopID)
	initializers.RClient.Del(initializers.Ctx, services.LandingPagesCacheKeyByShop(shopID))

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "Order was deleted successfully",
	})
}

type BulkUpdateOrderStatusInput struct {
	OrderIDs []string `json:"orderIds" binding:"required,min=1"`
	Status   string   `json:"status" binding:"required"`
}

// BulkUpdateOrderStatusByShopID sets the same status on a batch of orders —
// same single-field semantics as StatusSelect's per-order PATCH, just looped
// in one transaction so each order still gets its own from/to audit entry
// (bulk assignment isn't audit-logged, but status changes are, and the "from"
// differs per order so it can't be a single UPDATE like BulkAssignOrders).
func BulkUpdateOrderStatusByShopID(c *gin.Context) {
	shopID, err := uuid.Parse(c.Param("shopId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid or missing Shop ID"})
		return
	}

	var body BulkUpdateOrderStatusInput
	if err := c.ShouldBindJSON(&body); err != nil {
		RespondError(c, http.StatusBadRequest, "Error while binding JSON request context", err)
		return
	}
	if !validOrderStatuses[body.Status] {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid order status"})
		return
	}

	orderIDs := make([]uuid.UUID, 0, len(body.OrderIDs))
	for _, idStr := range body.OrderIDs {
		parsed, parseErr := uuid.Parse(idStr)
		if parseErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid order ID: " + idStr})
			return
		}
		orderIDs = append(orderIDs, parsed)
	}

	var orders []models.Order
	if err := scopeToAssignee(c, initializers.DB.Where("id IN ? AND shop_id = ?", orderIDs, shopID)).
		Find(&orders).Error; err != nil {
		RespondError(c, http.StatusInternalServerError, "Failed to load orders", err)
		return
	}

	err = initializers.DB.Transaction(func(tx *gorm.DB) error {
		// only the orders the scoped Find above returned (confirmation role = assigned only)
		ids := make([]uuid.UUID, len(orders))
		for i, o := range orders {
			ids[i] = o.ID
		}
		return tx.Model(&models.Order{}).
			Where("id IN ? AND shop_id = ?", ids, shopID).
			Update("status", body.Status).Error
	})
	if err != nil {
		RespondError(c, http.StatusInternalServerError, "Failed to update order statuses", err)
		return
	}

	for _, order := range orders {
		if order.Status != body.Status {
			orderID := order.ID
			utils.LogAudit(c, "order.status_changed", "Order", &orderID, map[string]string{
				"from": order.Status,
				"to":   body.Status,
			})
			enqueueEvent(orderEventPayload{OrderID: orderID, Kind: "status"})
		}
	}

	InvalidateDashboardCache(shopID)
	invalidateOrdersListCache(shopID)

	c.JSON(http.StatusOK, gin.H{"success": true, "message": "Order statuses updated", "updated": len(orders)})
}

type BulkDeleteOrdersInput struct {
	OrderIDs []string `json:"orderIds" binding:"required,min=1"`
}

// BulkDeleteOrdersByShopID soft-deletes a batch of orders in one request —
// same DeleteOrderByShopID semantics (scoped to shop, GORM soft delete), just
// for many orders at once instead of a loop of individual calls.
func BulkDeleteOrdersByShopID(c *gin.Context) {
	shopID, err := uuid.Parse(c.Param("shopId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid or missing Shop ID"})
		return
	}

	var body BulkDeleteOrdersInput
	if err := c.ShouldBindJSON(&body); err != nil {
		RespondError(c, http.StatusBadRequest, "Error while binding JSON request context", err)
		return
	}

	orderIDs := make([]uuid.UUID, 0, len(body.OrderIDs))
	for _, idStr := range body.OrderIDs {
		parsed, parseErr := uuid.Parse(idStr)
		if parseErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid order ID: " + idStr})
			return
		}
		orderIDs = append(orderIDs, parsed)
	}

	result := initializers.DB.Where("id IN ? AND shop_id = ?", orderIDs, shopID).Delete(&models.Order{})
	if result.Error != nil {
		RespondError(c, http.StatusInternalServerError, "Failed to delete orders", result.Error)
		return
	}

	InvalidateDashboardCache(shopID)
	InvalidateProductCaches(uuid.Nil, shopID)
	invalidateOrdersListCache(shopID)
	initializers.RClient.Del(initializers.Ctx, services.LandingPagesCacheKeyByShop(shopID))

	c.JSON(http.StatusOK, gin.H{"success": true, "message": "Orders deleted successfully", "deleted": result.RowsAffected})
}

// BanOrderClient permanently bans the fbp/ttp behind one order from ever
// placing a visible order again: every future order from that same browser
// id is auto-hidden and skips the pixel event, exactly like a cussword-flagged
// order — same silent treatment, just owner-triggered instead of automatic.
// Rejecting the request outright instead would tip the troll off to switch
// devices; silently no-op'ing keeps them ordering into a void.
func BanOrderClient(c *gin.Context) {
	shopIDStr := c.Param("shopId")
	shopID, err := uuid.Parse(shopIDStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Invalid or missing Shop ID",
		})
		return
	}

	orderIDStr := c.Param("id")
	orderID, err := uuid.Parse(orderIDStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Invalid Order ID format",
		})
		return
	}

	var order models.Order
	if err := initializers.DB.First(&order, "id = ? AND shop_id = ?", orderID, shopID).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			c.JSON(http.StatusNotFound, gin.H{
				"success": false,
				"message": "Order not found or does not belong to this shop",
			})
			return
		}

		RespondError(c, http.StatusInternalServerError, "Database error while looking up order", err)
		return
	}

	platform, clientID := "", ""
	switch order.ConversionSource {
	case "facebook":
		platform, clientID = "facebook", order.FBp
	case "tiktok":
		platform, clientID = "tiktok", order.TTp
	}

	hasPlatformID := clientID != ""
	hasResolvableClient := order.ClientID != uuid.Nil

	if !hasPlatformID && !hasResolvableClient {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "This order has no trackable browser ID (organic order) — nothing to ban",
		})
		return
	}

	err = initializers.DB.Transaction(func(tx *gorm.DB) error {
		if hasPlatformID {
			var existing models.FlaggedClient
			alreadyBanned := tx.Where("shop_id = ? AND platform = ? AND client_id = ?", shopID, platform, clientID).
				First(&existing).Error == nil

			if !alreadyBanned {
				if err := tx.Create(&models.FlaggedClient{ShopID: shopID, Platform: platform, ClientID: clientID}).Error; err != nil {
					return err
				}
			}
		}

		// Complementary, not exclusive: also ban the Client row itself, so an
		// organic order (no fbp/ttp) is no longer permanently unbannable.
		if hasResolvableClient {
			if err := tx.Model(&models.Client{}).Where("id = ?", order.ClientID).Update("banned", true).Error; err != nil {
				return err
			}
		}

		return tx.Model(&models.Order{}).Where("id = ?", order.ID).
			Updates(map[string]any{"is_hidden": true, "hidden_reason": services.HiddenReasonBannedClient}).Error
	})

	if err != nil {
		RespondError(c, http.StatusInternalServerError, "Failed to ban client", err)
		return
	}

	invalidateOrdersListCache(shopID)

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "Client banned — future orders from this browser will be silently hidden",
	})
}

// UnbanOrderClient reverses BanOrderClient for this shop: drops the fbp/ttp
// FlaggedClient row, clears Client.Banned, and un-hides this order whatever the
// reason it was hidden (manual ban, cussword, vpn…). Idempotent. Other hidden orders from the
// same client stay hidden (owner can unban from each, or ship them as-is).
func UnbanOrderClient(c *gin.Context) {
	shopID, err := uuid.Parse(c.Param("shopId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid or missing Shop ID"})
		return
	}
	orderID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid Order ID format"})
		return
	}

	var order models.Order
	if err := initializers.DB.First(&order, "id = ? AND shop_id = ?", orderID, shopID).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "Order not found or does not belong to this shop"})
			return
		}
		RespondError(c, http.StatusInternalServerError, "Database error while looking up order", err)
		return
	}

	platform, clientID := "", ""
	switch order.ConversionSource {
	case "facebook":
		platform, clientID = "facebook", order.FBp
	case "tiktok":
		platform, clientID = "tiktok", order.TTp
	}

	err = initializers.DB.Transaction(func(tx *gorm.DB) error {
		if clientID != "" {
			if err := tx.Where("shop_id = ? AND platform = ? AND client_id = ?", shopID, platform, clientID).
				Delete(&models.FlaggedClient{}).Error; err != nil {
				return err
			}
		}
		if order.ClientID != uuid.Nil {
			if err := tx.Model(&models.Client{}).Where("id = ?", order.ClientID).Update("banned", false).Error; err != nil {
				return err
			}
		}
		if order.IsHidden {
			return tx.Model(&models.Order{}).Where("id = ?", order.ID).
				Updates(map[string]any{"is_hidden": false, "hidden_reason": ""}).Error
		}
		return nil
	})
	if err != nil {
		RespondError(c, http.StatusInternalServerError, "Failed to unban client", err)
		return
	}

	invalidateOrdersListCache(shopID)
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "Client unbanned — future orders will be visible again"})
}

// UnshipOrder reverses a previously-shipped order: restores the stock that
// was decremented at ship time, and clears shipped_at/shipped_via_id/
// tracking_number so the order shows up as unshipped again — free to be
// re-shipped to a different carrier via CreateOsenOrder/CreateZrOrder/
// CreateLeopardOrder, which already refuse to double-ship an IsShipped order.
//
// ponytail: local reversal only — none of the Osen/ZR/Leopard integrations in
// this codebase expose a cancel/delete-order endpoint, so the parcel record
// still exists at the original carrier. The owner is expected to cancel it
// there out-of-band (phone/dashboard) before or after re-shipping elsewhere.
func UnshipOrder(c *gin.Context) {
	shopID, err := uuid.Parse(c.Param("shopId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Invalid or missing Shop ID",
		})
		return
	}

	orderID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "Invalid Order ID format",
		})
		return
	}

	errNotShipped := errors.New("order not shipped")

	err = initializers.DB.Transaction(func(tx *gorm.DB) error {
		var order models.Order
		if err := tx.Preload("Items.Product").
			Where("id = ? AND shop_id = ?", orderID, shopID).
			First(&order).Error; err != nil {
			return err
		}

		if !order.IsShipped {
			return errNotShipped
		}

		if err := services.RestoreOrderItemsStock(tx, order.Items); err != nil {
			return err
		}

		return tx.Model(&models.Order{}).
			Where("id = ? AND shop_id = ?", order.ID, shopID).
			Updates(map[string]any{
				"is_shipped":      false,
				"shipped_at":      nil,
				"shipped_via_id":  nil,
				"tracking_number": "",
				"status":          "Confirmé",
			}).Error
	})

	if err != nil {
		if err == gorm.ErrRecordNotFound {
			c.JSON(http.StatusNotFound, gin.H{
				"success": false,
				"message": "Order not found or does not belong to this shop",
			})
			return
		}

		if errors.Is(err, errNotShipped) {
			c.JSON(http.StatusBadRequest, gin.H{
				"success": false,
				"message": "Cette commande n'a pas encore été expédiée",
			})
			return
		}

		RespondError(c, http.StatusInternalServerError, "Failed to reverse shipment", err)
		return
	}

	invalidateOrdersListCache(shopID)

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "Expédition annulée — la commande peut être ré-expédiée",
	})
}

type AssignOrderInput struct {
	MemberID *string `json:"memberId"`
}

// AssignOrderByShopID manually assigns/reassigns/clears which confirmatrice
// owns this order. memberID nil clears the assignment.
func AssignOrderByShopID(c *gin.Context) {
	shopIDStr := c.Param("shopId")
	shopID, err := uuid.Parse(shopIDStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid or missing Shop ID"})
		return
	}

	orderIDStr := c.Param("id")
	orderID, err := uuid.Parse(orderIDStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid Order ID format"})
		return
	}

	var body AssignOrderInput
	if err := c.ShouldBindJSON(&body); err != nil {
		RespondError(c, http.StatusBadRequest, "Error while binding JSON request context", err)
		return
	}

	var memberID *uuid.UUID
	if body.MemberID != nil && strings.TrimSpace(*body.MemberID) != "" {
		parsed, parseErr := uuid.Parse(*body.MemberID)
		if parseErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid member ID format"})
			return
		}
		memberID = &parsed
	}

	if err := services.AssignOrder(shopID, orderID, memberID); err != nil {
		if err == gorm.ErrRecordNotFound {
			c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "Order not found, or member is not a confirmatrice of this shop"})
			return
		}
		RespondError(c, http.StatusInternalServerError, "Failed to assign order", err)
		return
	}

	invalidateOrdersListCache(shopID)

	c.JSON(http.StatusOK, gin.H{"success": true, "message": "Order assignment updated"})
}

type BulkAssignOrdersInput struct {
	OrderIDs []string `json:"orderIds" binding:"required,min=1"`
	MemberID *string  `json:"memberId"`
}

// BulkAssignOrdersByShopID assigns/reassigns/clears a batch of orders in one
// request — the "worker called in sick, hand off her queue" path.
func BulkAssignOrdersByShopID(c *gin.Context) {
	shopID, err := uuid.Parse(c.Param("shopId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid or missing Shop ID"})
		return
	}

	var body BulkAssignOrdersInput
	if err := c.ShouldBindJSON(&body); err != nil {
		RespondError(c, http.StatusBadRequest, "Error while binding JSON request context", err)
		return
	}

	orderIDs := make([]uuid.UUID, 0, len(body.OrderIDs))
	for _, idStr := range body.OrderIDs {
		parsed, parseErr := uuid.Parse(idStr)
		if parseErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid order ID: " + idStr})
			return
		}
		orderIDs = append(orderIDs, parsed)
	}

	var memberID *uuid.UUID
	if body.MemberID != nil && strings.TrimSpace(*body.MemberID) != "" {
		parsed, parseErr := uuid.Parse(*body.MemberID)
		if parseErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid member ID format"})
			return
		}
		memberID = &parsed
	}

	assigned, err := services.BulkAssignOrders(shopID, orderIDs, memberID)
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "Member is not a confirmatrice of this shop"})
			return
		}
		RespondError(c, http.StatusInternalServerError, "Failed to bulk-assign orders", err)
		return
	}

	invalidateOrdersListCache(shopID)

	c.JSON(http.StatusOK, gin.H{"success": true, "message": "Orders assigned", "assigned": assigned})
}
