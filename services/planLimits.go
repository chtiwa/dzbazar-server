package services

import (
	"errors"
	"fmt"
	"time"

	"github.com/chtiwa/dzbazar-server/initializers"
	"github.com/chtiwa/dzbazar-server/models"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ErrPlanLimitReached is returned by the Check* functions below when a shop
// has hit its plan's cap for a resource. Controllers map it to a 403 response.
var ErrPlanLimitReached = errors.New("plan limit reached")

// ErrShopContactTaken: a free owner's email/phone is already tied to another account's shop.
var ErrShopContactTaken = errors.New("shop contact already used")

// expiredPlan locks a shop out entirely once its trial or paid period has
// lapsed (ExpiresAt in the past), or once it has no ShopSubscription row at
// all (there is no more merchant-facing way to end up with no row — see
// migration 00048 — so ErrRecordNotFound is treated the same as expired
// rather than given its own generous free tier). Every cap is 0 until the
// shop renews via an approved invoice, which resets StartedAt/ExpiresAt.
var expiredPlan = models.Plan{}

// shopSubscription resolves the plan a shop is effectively on. A shop with its
// own active paid plan uses it; otherwise (Trial, lapsed, no row) it inherits
// the owner's best active paid plan from another shop, as long as the shop is
// within that plan's MaxShops (oldest shops first). So a Pro owner's extra
// shops need no invoice of their own, and when Pro lapses or drops to a plan
// with fewer shops, the overflow shops fall back to expired/locked.
func shopSubscription(shopID uuid.UUID) (models.ShopSubscription, error) {
	sub, err := ownSubscription(shopID)
	if err != nil || sub.Plan.Price > 0 {
		return sub, err
	}
	inherited, ok, err := inheritedSubscription(shopID)
	if err != nil {
		return sub, err
	}
	if ok {
		return inherited, nil
	}
	return sub, nil
}

// CoveringSubscription returns the owner's paid subscription (on another shop)
// that covers this shop, if its own plan is not already paid. UIs show it so a
// covered shop reads "Pro", not its raw expired/trial row.
func CoveringSubscription(shopID uuid.UUID) (models.ShopSubscription, bool, error) {
	own, err := ownSubscription(shopID)
	if err != nil || own.Plan.Price > 0 {
		return own, false, err
	}
	return inheritedSubscription(shopID)
}

func inheritedSubscription(shopID uuid.UUID) (models.ShopSubscription, bool, error) {
	var sub models.ShopSubscription
	err := initializers.DB.Preload("Plan").
		Select("shop_subscriptions.*").
		Joins("JOIN plans ON plans.id = shop_subscriptions.plan_id").
		Joins("JOIN shops ON shops.id = shop_subscriptions.shop_id").
		Where("shops.deleted_at IS NULL AND shops.owner_id = (SELECT owner_id FROM shops WHERE id = ?)", shopID).
		Where("plans.price > 0 AND (shop_subscriptions.expires_at IS NULL OR shop_subscriptions.expires_at > now())").
		Order("plans.price DESC").First(&sub).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return sub, false, nil
	}
	if err != nil {
		return sub, false, err
	}

	var older int64
	if err := initializers.DB.Model(&models.Shop{}).
		Where("deleted_at IS NULL AND owner_id = (SELECT owner_id FROM shops WHERE id = ?)", shopID).
		Where("(created_at, id) < (SELECT created_at, id FROM shops WHERE id = ?)", shopID).
		Count(&older).Error; err != nil {
		return sub, false, err
	}
	return sub, checkCap(sub.Plan.MaxShops, older) == nil, nil
}

func ownSubscription(shopID uuid.UUID) (models.ShopSubscription, error) {
	var sub models.ShopSubscription
	err := initializers.DB.Preload("Plan").Where("shop_id = ?", shopID).First(&sub).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return models.ShopSubscription{Plan: expiredPlan}, nil
	}
	if err != nil {
		return sub, err
	}
	if sub.ExpiresAt != nil && sub.ExpiresAt.Before(time.Now()) {
		sub.Plan = expiredPlan
	}
	return sub, nil
}

// IsFreeTier reports whether the shop is on a zero-price plan — Trial, no
// subscription at all, or a lapsed one. Free tiers get metered help chat;
// paid tiers are unlimited.
func IsFreeTier(shopID uuid.UUID) (bool, error) {
	sub, err := shopSubscription(shopID)
	if err != nil {
		return false, err
	}
	return sub.Plan.Price == 0, nil
}

// HasAssistantActions reports whether the shop's plan lets the help chat read
// live shop data (Pro tier). Without it the chat is guide-only.
func HasAssistantActions(shopID uuid.UUID) (bool, error) {
	sub, err := shopSubscription(shopID)
	if err != nil {
		return false, err
	}
	return sub.Plan.HasAssistantActions, nil
}

// HasPlanFeature reports whether the shop's effective plan grants a boolean
// feature flag. flag is one of "abandoned", "tracking", "clients".
func HasPlanFeature(shopID uuid.UUID, flag string) (bool, error) {
	sub, err := shopSubscription(shopID)
	if err != nil {
		return false, err
	}
	switch flag {
	case "abandoned":
		return sub.Plan.HasAbandonedOrders, nil
	case "tracking":
		return sub.Plan.HasOrderTracking, nil
	case "clients":
		return sub.Plan.HasClientTracking, nil
	}
	return false, fmt.Errorf("unknown plan feature %q", flag)
}

// HasOrderHourlyStats reports whether the shop's plan includes the
// "orders by hour of day" dashboard chart.
func HasOrderHourlyStats(shopID uuid.UUID) (bool, error) {
	sub, err := shopSubscription(shopID)
	if err != nil {
		return false, err
	}
	return sub.Plan.HasOrderHourlyStats, nil
}

// checkCap and every Check*Limit function below are check-then-act with no
// row lock or unique constraint behind the count. A shop parked at exactly
// its cap can be overshot by a handful of rows under a concurrent burst
// (multiple requests all pass the count check before any insert commits).
// Accepted as a soft business-rule race, not a security or money-correctness
// issue — fixing it properly means an advisory lock keyed by shop_id around
// every caller's check-then-create sequence (CreateOrder, CreateProduct,
// CreateLandingPage, CreateUser, CreatePixel), which isn't worth the
// cross-controller change for a cap that's occasionally off by a few rows.
func checkCap(max int, count int64) error {
	if max == -1 || count < int64(max) {
		return nil
	}
	return ErrPlanLimitReached
}

func countCap(query *gorm.DB, max int) error {
	var count int64
	if err := query.Count(&count).Error; err != nil {
		return err
	}
	return checkCap(max, count)
}

func CheckProductLimit(shopID uuid.UUID) error {
	sub, err := shopSubscription(shopID)
	if err != nil {
		return err
	}
	return countCap(productCountQuery(shopID), sub.Plan.MaxProducts)
}

// *CountQuery builders are shared by the Check* enforcement and GetUsageSummary
// so the usage view can never drift from what is actually enforced.
func productCountQuery(shopID uuid.UUID) *gorm.DB {
	return initializers.DB.Model(&models.Product{}).Where("shop_id = ? AND deleted_at IS NULL", shopID)
}

func orderCountQuery(shopID uuid.UUID, sub models.ShopSubscription) *gorm.DB {
	// Hidden (spam / rate-limited / flagged) orders never count toward the quota.
	query := initializers.DB.Model(&models.Order{}).Where("shop_id = ? AND deleted_at IS NULL AND is_hidden = false", shopID)
	if !sub.StartedAt.IsZero() {
		query = query.Where("created_at >= ?", sub.StartedAt)
	}
	return query
}

func landingPageCountQuery(shopID uuid.UUID) *gorm.DB {
	return initializers.DB.Model(&models.LandingPage{}).Where("shop_id = ? AND deleted_at IS NULL", shopID)
}

func userCountQuery(shopID uuid.UUID) *gorm.DB {
	return initializers.DB.Model(&models.ShopMember{}).Where("shop_id = ?", shopID)
}

func pixelCountQuery(shopID uuid.UUID, platform string) *gorm.DB {
	return initializers.DB.Model(&models.Pixel{}).Where("shop_id = ? AND platform = ?", shopID, platform)
}

// CheckOrderLimit counts orders placed since the current subscription started,
// so the cap resets whenever the shop renews/upgrades rather than blocking forever.
func CheckOrderLimit(shopID uuid.UUID) error {
	sub, err := shopSubscription(shopID)
	if err != nil {
		return err
	}
	err = countCap(orderCountQuery(shopID, sub), sub.Plan.MaxOrders)
	// An expired plan is the zero Plan (MaxOrders 0); give it grace instead of an instant lockout.
	if errors.Is(err, ErrPlanLimitReached) && sub.Plan.ID == uuid.Nil && orderGraceActive(shopID) {
		return nil
	}
	return err
}

// orderGracePeriod keeps checkout open for a shop whose plan just lapsed.
const orderGracePeriod = 3 * 24 * time.Hour

// graceActive: a lapsed shop still takes orders for orderGracePeriod, or for as
// long as it has a pending invoice with payment proof awaiting approval.
func graceActive(expiresAt *time.Time, now time.Time, pendingProof bool) bool {
	if expiresAt == nil || expiresAt.After(now) {
		return false // not lapsed; the normal cap result stands
	}
	return pendingProof || now.Before(expiresAt.Add(orderGracePeriod))
}

func orderGraceActive(shopID uuid.UUID) bool {
	var sub models.ShopSubscription
	if initializers.DB.Where("shop_id = ?", shopID).First(&sub).Error != nil {
		return false
	}
	var n int64
	initializers.DB.Model(&models.Invoice{}).
		Where("shop_id = ? AND status = 'pending' AND proof_screenshot_url <> ''", shopID).Count(&n)
	return graceActive(sub.ExpiresAt, time.Now(), n > 0)
}

func CheckLandingPageLimit(shopID uuid.UUID) error {
	sub, err := shopSubscription(shopID)
	if err != nil {
		return err
	}
	return countCap(landingPageCountQuery(shopID), sub.Plan.MaxLandingPages)
}

func periodScopedCount(shopIDs []uuid.UUID, sub models.ShopSubscription, model any) (int64, error) {
	query := initializers.DB.Model(model).Where("shop_id IN ?", shopIDs)
	if !sub.StartedAt.IsZero() {
		query = query.Where("created_at >= ?", sub.StartedAt)
	}
	var count int64
	err := query.Count(&count).Error
	return count, err
}

// Credit cost per AI action. Descriptions take a single prompt with no
// length tiers, so one flat rate; image generation cost varies by the model
// the merchant picked (see AIImageModelCredits).
const CreditCostDescription = 5

// CreditCostChat is billed per help-chat model call (a tool-using question is
// 2+ calls). Kept small: it's a text completion, not an image.
const CreditCostChat = 1

// creditCostForModel bills an unrecognized/empty model (e.g. usage rows from
// before per-model billing existed) at the priciest known tier — fails
// closed rather than under-billing.
func creditCostForModel(model string) int {
	if cost, ok := AIImageModelCredits[AIImageModel(model)]; ok {
		return cost
	}
	max := 0
	for _, cost := range AIImageModelCredits {
		if cost > max {
			max = cost
		}
	}
	return max
}

// creditsUsed is the weighted spend for the shop's current subscription
// period: the same COUNT(*)-since-StartedAt window the old per-feature caps
// used for descriptions, plus each image row billed at its own model's cost.
// Computed on the fly rather than stored, so renewal/upgrade (which rewrites
// StartedAt) is the only reset needed — same rule as CheckOrderLimit.
//
// Credits are pooled across all of the owner's shops (one plan, one budget),
// including deleted ones so deleting a shop doesn't refund its spend.
func creditsUsed(shopID uuid.UUID, sub models.ShopSubscription) (int64, error) {
	var shopIDs []uuid.UUID
	if err := initializers.DB.Model(&models.Shop{}).Unscoped().
		Where("owner_id = (SELECT owner_id FROM shops WHERE id = ?)", shopID).
		Pluck("id", &shopIDs).Error; err != nil {
		return 0, err
	}

	descriptions, err := periodScopedCount(shopIDs, sub, &models.AiDescriptionUsage{})
	if err != nil {
		return 0, err
	}

	chats, err := periodScopedCount(shopIDs, sub, &models.AiChatUsage{})
	if err != nil {
		return 0, err
	}

	query := initializers.DB.Model(&models.AiImageToolUsage{}).Where("shop_id IN ?", shopIDs)
	if !sub.StartedAt.IsZero() {
		query = query.Where("created_at >= ?", sub.StartedAt)
	}
	var imageModels []string
	if err := query.Pluck("model", &imageModels).Error; err != nil {
		return 0, err
	}
	var imagesCost int64
	for _, m := range imageModels {
		imagesCost += int64(creditCostForModel(m))
	}

	return descriptions*CreditCostDescription + chats*CreditCostChat + imagesCost, nil
}

// CheckCreditBudget requires `need` credits to still be available this
// period. Every AI caller pre-flights its full cost (5 for a description,
// 10 for a generated image) so a call fails fast instead of burning quota
// partway through.
func CheckCreditBudget(shopID uuid.UUID, need int) error {
	sub, err := shopSubscription(shopID)
	if err != nil {
		return err
	}
	if sub.Plan.CreditsPerMonth == -1 {
		return nil
	}
	used, err := creditsUsed(shopID, sub)
	if err != nil {
		return err
	}
	if used+int64(need) > int64(sub.Plan.CreditsPerMonth) {
		return ErrPlanLimitReached
	}
	return nil
}

// CreditsSummary is the merchant-facing "X of Y credits used" figure shown in
// the navbar, Settings and the pricing page, reusing the exact same
// accounting CheckCreditBudget enforces against.
type CreditsSummary struct {
	Used  int64 `json:"used"`
	Total int   `json:"total"` // -1 = unlimited
}

func GetCreditsSummary(shopID uuid.UUID) (CreditsSummary, error) {
	sub, err := shopSubscription(shopID)
	if err != nil {
		return CreditsSummary{}, err
	}
	used, err := creditsUsed(shopID, sub)
	if err != nil {
		return CreditsSummary{}, err
	}
	return CreditsSummary{Used: used, Total: sub.Plan.CreditsPerMonth}, nil
}

// UsageItem is one "used of max" figure; Max -1 = unlimited.
type UsageItem struct {
	Used int64 `json:"used"`
	Max  int   `json:"max"`
}

type UsageSummary struct {
	Orders         UsageItem `json:"orders"`
	Products       UsageItem `json:"products"`
	LandingPages   UsageItem `json:"landingPages"`
	Users          UsageItem `json:"users"`
	FacebookPixels UsageItem `json:"facebookPixels"`
	TikTokPixels   UsageItem `json:"tiktokPixels"`
}

func GetUsageSummary(shopID uuid.UUID) (UsageSummary, error) {
	var u UsageSummary
	sub, err := shopSubscription(shopID)
	if err != nil {
		return u, err
	}
	p := sub.Plan
	for _, it := range []struct {
		dst *UsageItem
		q   *gorm.DB
		max int
	}{
		{&u.Orders, orderCountQuery(shopID, sub), p.MaxOrders},
		{&u.Products, productCountQuery(shopID), p.MaxProducts},
		{&u.LandingPages, landingPageCountQuery(shopID), p.MaxLandingPages},
		{&u.Users, userCountQuery(shopID), p.MaxUsers},
		{&u.FacebookPixels, pixelCountQuery(shopID, "facebook"), p.MaxFacebookPixels},
		{&u.TikTokPixels, pixelCountQuery(shopID, "tiktok"), p.MaxTikTokPixels},
	} {
		if err := it.q.Count(&it.dst.Used).Error; err != nil {
			return u, err
		}
		it.dst.Max = it.max
	}
	return u, nil
}

func CheckUserLimit(shopID uuid.UUID) error {
	sub, err := shopSubscription(shopID)
	if err != nil {
		return err
	}
	return countCap(userCountQuery(shopID), sub.Plan.MaxUsers)
}

func CheckPixelLimit(shopID uuid.UUID, platform string) error {
	sub, err := shopSubscription(shopID)
	if err != nil {
		return err
	}
	max := sub.Plan.MaxFacebookPixels
	if platform == "tiktok" {
		max = sub.Plan.MaxTikTokPixels
	}
	return countCap(pixelCountQuery(shopID, platform), max)
}

// CheckShopLimit caps how many shops one owner can hold. An owner with an
// active paid plan may hold up to the highest MaxShops among those plans. A
// free owner (no active paid plan) may hold exactly one shop, and a free owner
// with none yet is refused if another account's owner shares their email or
// phone (last 9 digits) — blocks multi-accounting for extra free shops.
// ponytail: MAX(max_shops) breaks if a plan uses -1 (unlimited) next to a finite one; no plan does today
func CheckShopLimit(owner models.User) error {
	var owned int64
	if err := initializers.DB.Model(&models.Shop{}).
		Where("owner_id = ? AND deleted_at IS NULL", owner.ID).Count(&owned).Error; err != nil {
		return err
	}

	var maxPaid int
	if err := initializers.DB.Model(&models.ShopSubscription{}).
		Joins("JOIN plans ON plans.id = shop_subscriptions.plan_id").
		Joins("JOIN shops ON shops.id = shop_subscriptions.shop_id").
		Where("shops.deleted_at IS NULL AND shops.owner_id = ?", owner.ID).
		Where("plans.price > 0 AND (shop_subscriptions.expires_at IS NULL OR shop_subscriptions.expires_at > now())").
		Select("COALESCE(MAX(plans.max_shops), 0)").
		Scan(&maxPaid).Error; err != nil {
		return err
	}
	if maxPaid != 0 {
		return checkCap(maxPaid, owned)
	}
	if err := checkCap(1, owned); err != nil {
		return err
	}

	key := phoneKey(owner.PhoneNumber)
	var taken int64
	if err := initializers.DB.Model(&models.Shop{}).
		Joins("JOIN users ON users.id = shops.owner_id").
		Where("shops.owner_id <> ?", owner.ID).
		Where("lower(users.email) = lower(?) OR (? <> '' AND right(regexp_replace(users.phone_number, '[^0-9]', '', 'g'), 9) = ?)",
			owner.Email, key, key).
		Count(&taken).Error; err != nil {
		return err
	}
	if taken > 0 {
		return ErrShopContactTaken
	}
	return nil
}

// phoneKey normalises a phone to its last 9 digits ("" if fewer than 9).
func phoneKey(p string) string {
	var d []rune
	for _, r := range p {
		if r >= '0' && r <= '9' {
			d = append(d, r)
		}
	}
	if len(d) < 9 {
		return ""
	}
	return string(d[len(d)-9:])
}

// HasOrderCapacity is CheckOrderLimit for display paths only (storefront /
// landing page "acceptingOrders" flag), cached 60s in Redis so every ad
// visit doesn't run a COUNT over orders. Order creation must keep calling
// CheckOrderLimit directly — this can be up to 60s stale.
func HasOrderCapacity(shopID uuid.UUID) bool {
	key := fmt.Sprintf("shop:order_capacity:%s", shopID)
	if cached, err := initializers.RClient.Get(initializers.Ctx, key).Result(); err == nil {
		return cached == "1"
	}
	ok := CheckOrderLimit(shopID) == nil
	val := "0"
	if ok {
		val = "1"
	}
	_ = initializers.RClient.Set(initializers.Ctx, key, val, 60*time.Second).Err()
	return ok
}

// ErrAIBusy: another AI call for this shop is still in flight.
var ErrAIBusy = errors.New("ai call in flight")

// ReserveCredits serialises a shop's AI calls (Redis lock) around the
// check-then-record window, so parallel requests can't each pass the budget
// check before any usage row exists. Release when the usage row is written.
// ponytail: one AI call per shop at a time; fails open if Redis is down.
func ReserveCredits(shopID uuid.UUID, need int) (func(), error) {
	key := "lock:ai:" + shopID.String()
	release := func() {}
	if ok, err := initializers.RClient.SetNX(initializers.Ctx, key, 1, 2*time.Minute).Result(); err == nil {
		if !ok {
			return nil, ErrAIBusy
		}
		release = func() { initializers.RClient.Del(initializers.Ctx, key) }
	}
	if err := CheckCreditBudget(shopID, need); err != nil {
		release()
		return nil, err
	}
	return release, nil
}
