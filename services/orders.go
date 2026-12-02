package services

import (
	"fmt"
	"math"
	"time"
	"regexp"

	"github.com/chtiwa/dzbazar-server/models"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Must match the client-side regex in client/src/components/OrderForm.tsx
// (isValidPhoneNumber) exactly — this is the server-side enforcement of the
// same rule, since hitting the API directly bypasses client JS entirely.
var phoneNumberPattern = regexp.MustCompile(`^(05|06|07)\d{8}$`)

var phoneStrip = regexp.MustCompile(`[\s\-.()]`)
var phoneIntlPrefix = regexp.MustCompile(`^(\+213|00213|213)`)

// NormalizePhone maps Arabic-Indic/Persian digits to 0-9, strips separators and
// rewrites +213/00213/213 to a leading 0. Mirror of normalizePhone in OrderForm.tsx.
func NormalizePhone(raw string) string {
	b := make([]rune, 0, len(raw))
	for _, r := range raw {
		switch {
		case r >= '٠' && r <= '٩':
			r = '0' + (r - '٠')
		case r >= '۰' && r <= '۹':
			r = '0' + (r - '۰')
		}
		b = append(b, r)
	}
	return phoneIntlPrefix.ReplaceAllString(phoneStrip.ReplaceAllString(string(b), ""), "0")
}

// IsValidPhoneNumber checks an Algerian mobile number against the standard
// 05/06/07 + 8-digit format.
func IsValidPhoneNumber(phone string) bool {
	return phoneNumberPattern.MatchString(phone)
}

// ResolveShipping picks the authoritative shipping price off a shop's
// DeliveryRate row for the wilaya being shipped to — never trust a
// client-sent shippingPrice. Fails closed if the wilaya or the requested
// method is disabled. freeDeliveryEnabled (Shop.FreeDeliveryEnabled) zeroes
// the resolved price without touching the stored per-wilaya rates.
func ResolveShipping(rate models.DeliveryRate, method string, freeDeliveryEnabled bool) (float64, error) {
	if !rate.IsActive {
		return 0, fmt.Errorf("delivery is inactive for wilaya %d", rate.WilayaID)
	}
	if method == "Domicile" {
		if !rate.HasDoorstep {
			return 0, fmt.Errorf("doorstep delivery unavailable for wilaya %d", rate.WilayaID)
		}
		if freeDeliveryEnabled {
			return 0, nil
		}
		return rate.DoorstepRate, nil
	}
	if !rate.HasStopdesk {
		return 0, fmt.Errorf("stopdesk delivery unavailable for wilaya %d", rate.WilayaID)
	}
	if freeDeliveryEnabled {
		return 0, nil
	}
	return rate.StopdeskRate, nil
}

// FetchCombinationsForShop batch-loads ProductVariantCombination rows by id,
// scoped to shopID via a join to products, so a combination id belonging to
// another shop (or one that doesn't exist) can never be used to price an
// order item. Retired combos (deleted SKUs kept for FK integrity) are
// excluded, so a stale client can't check out with a deleted SKU. Callers
// must check the returned map for each requested id — a miss means the
// request referenced an unknown/foreign/retired combination and the order
// should be rejected, not silently skipped.
func FetchCombinationsForShop(tx *gorm.DB, shopID uuid.UUID, comboIDs []uuid.UUID) (map[uuid.UUID]models.ProductVariantCombination, error) {
	var combos []models.ProductVariantCombination
	if err := tx.
		Joins("JOIN products ON products.id = product_variant_combinations.product_id").
		Where("product_variant_combinations.id IN ? AND products.shop_id = ? AND product_variant_combinations.retired = ?", comboIDs, shopID, false).
		// Preload Product so callers can read Product.TrackStock (LAUNCH
		// BLOCKER 13) without a second query.
		Preload("Product").
		Find(&combos).Error; err != nil {
		return nil, err
	}

	comboByID := make(map[uuid.UUID]models.ProductVariantCombination, len(combos))
	for _, combo := range combos {
		comboByID[combo.ID] = combo
	}
	return comboByID, nil
}

// GetOrderDetail loads a single order for the super-admin order-detail view:
// items with product + purchased variant, the client, and who it shipped
// via. Read-only, cross-tenant (super-admin scope isn't shop-scoped like the
// tenant admin API), so callers don't need to pass a shopID.
func GetOrderDetail(db *gorm.DB, orderID uuid.UUID) (models.Order, error) {
	var order models.Order
	err := db.
		Preload("Client").
		Preload("Items.Product").
		Preload("Items.ProductVariantCombination").
		Preload("ShippedVia").
		First(&order, "id = ?", orderID).Error
	return order, err
}

// DecrementOrderItemsStock reduces the stock quantity of each ordered variant
// combination by the quantity ordered. Called once, when an order transitions
// to "shipped" for the first time. Returns the first write error encountered
// so a failed decrement can never pass silently as a successful ship.
func DecrementOrderItemsStock(tx *gorm.DB, items []models.OrderItem) error {
	for _, item := range items {
		// LAUNCH BLOCKER 13, OWNER DECIDED 2026-09-28: an untracked product's
		// quantity is meaningless (never validated, usually left at 0) —
		// decrementing it would drive it negative for no reason. Every caller
		// of this function already preloads Items.Product.
		if !item.Product.TrackStock {
			continue
		}
		if err := tx.Model(&models.ProductVariantCombination{}).
			Where("id = ?", item.ProductVariantCombinationID).
			UpdateColumn("quantity", gorm.Expr("quantity - ?", item.Quantity)).Error; err != nil {
			return err
		}
	}
	return nil
}

// RestoreOrderItemsStock is the inverse of DecrementOrderItemsStock — puts
// the quantity back on each ordered variant combination. Called when a
// shipped order is unshipped (reversed), so stock isn't double-decremented
// if the owner re-ships it to another carrier afterward.
func RestoreOrderItemsStock(tx *gorm.DB, items []models.OrderItem) error {
	for _, item := range items {
		// Mirror DecrementOrderItemsStock: untracked products were never
		// decremented, so nothing to put back. Callers must preload Items.Product.
		if !item.Product.TrackStock {
			continue
		}
		if err := tx.Model(&models.ProductVariantCombination{}).
			Where("id = ?", item.ProductVariantCombinationID).
			UpdateColumn("quantity", gorm.Expr("quantity + ?", item.Quantity)).Error; err != nil {
			return err
		}
	}
	return nil
}

// FetchPublishedOffersForShop batch-fetches every offer referenced by
// offerIDs, scoped to this shop and to currently-published offers only. A
// nil/unparseable/draft/archived/foreign-shop offer id simply won't be in
// the map, so PricedOrderItem falls back to the combo's own price.
func FetchPublishedOffersForShop(tx *gorm.DB, shopID uuid.UUID, offerIDs []*string) (map[uuid.UUID]models.Offer, error) {
	ids := make([]uuid.UUID, 0, len(offerIDs))
	for _, raw := range offerIDs {
		if raw == nil {
			continue
		}
		id, err := uuid.Parse(*raw)
		if err != nil {
			continue
		}
		ids = append(ids, id)
	}
	byID := map[uuid.UUID]models.Offer{}
	if len(ids) == 0 {
		return byID, nil
	}
	now := time.Now()
	var offers []models.Offer
	if err := tx.Where("id IN ? AND shop_id = ? AND status = 'published' AND deleted_at IS NULL AND (start_at IS NULL OR start_at <= ?) AND (end_at IS NULL OR end_at >= ?)", ids, shopID, now, now).
		Find(&offers).Error; err != nil {
		return nil, err
	}
	for _, o := range offers {
		byID[o.ID] = o
	}
	return byID, nil
}

// OfferAppliesToCombo reports whether a checkout line may take this offer's
// price, mirroring what the storefront evaluate endpoint offers: quantity_upsell
// tiers apply to the trigger product's variants; other offers apply to the
// merchant-picked OfferVariantIDs, or (empty list) every variant of
// OfferProductID. Anything else is a tampered/stale line -> base price.
// ponytail: conditions (wilaya/utm/qty) are not re-checked; product binding
// already bounds the loss, and checkout lacks the storefront request context.
func OfferAppliesToCombo(offer models.Offer, combo models.ProductVariantCombination) bool {
	if offer.OfferType != nil && *offer.OfferType == "quantity_upsell" {
		return combo.ProductID == offer.TriggerProductID
	}
	if len(offer.OfferVariantIDs) > 0 {
		for _, v := range offer.OfferVariantIDs {
			if v == combo.ID {
				return true
			}
		}
		return false
	}
	return combo.ProductID == offer.OfferProductID
}

// ApplyOfferPageOverride merges non-nil override fields onto the base offer.
// Shared by the evaluate endpoint (what the customer sees) and checkout (what
// the customer pays) so the two cannot diverge.
func ApplyOfferPageOverride(offer *models.Offer, ov models.OfferPageOverride) {
	if ov.Headline != nil {
		offer.Headline = *ov.Headline
	}
	if ov.Subheadline != nil {
		offer.Subheadline = *ov.Subheadline
	}
	if ov.ButtonText != nil {
		offer.ButtonText = *ov.ButtonText
	}
	if ov.OfferProductID != nil {
		offer.OfferProductID = *ov.OfferProductID
	}
	if ov.DiscountType != nil {
		offer.DiscountType = *ov.DiscountType
	}
	if ov.DiscountValue != nil {
		offer.DiscountValue = *ov.DiscountValue
	}
	if ov.Placement != nil {
		offer.Placement = *ov.Placement
	}
}

// ApplyLandingPageOverrides rewrites offerByID in place with the overrides
// for one landing page. A disabled override hides the offer on that LP, so it
// is removed (line prices at base). Pure; no DB.
func ApplyLandingPageOverrides(offerByID map[uuid.UUID]models.Offer, overrides []models.OfferPageOverride) {
	for _, ov := range overrides {
		offer, ok := offerByID[ov.OfferID]
		if !ok {
			continue
		}
		if !ov.Enabled {
			delete(offerByID, ov.OfferID)
			continue
		}
		ApplyOfferPageOverride(&offer, ov)
		offerByID[ov.OfferID] = offer
	}
}

// PackageForQuantity finds the tier matching an exact requested quantity.
// Shared by offer evaluation (to display) and order creation (to reprice
// server-side) so the two can never compute a different price for the same
// tier.
func PackageForQuantity(pkgs []models.OfferQuantityPackage, quantity int) (models.OfferQuantityPackage, bool) {
	for _, p := range pkgs {
		if p.Quantity == quantity {
			return p, true
		}
	}
	return models.OfferQuantityPackage{}, false
}

// ComputeOfferedPrice applies an offer's discount rule to a base price.
func ComputeOfferedPrice(basePrice float64, discountType string, discountValue float64) float64 {
	switch discountType {
	case "percent":
		return math.Round(basePrice * (1 - discountValue/100))
	case "fixed":
		return math.Max(0, basePrice-discountValue)
	case "override_price":
		return discountValue
	}
	return basePrice
}

// PricedOrderItem is the single authority for what a checkout line actually
// costs. combo.Price is the always-safe default; an offerID that resolves to
// a published offer in offerByID can only lower/override it through the
// offer's own server-known rule — never from a client-sent price.
//
// It returns both the per-unit price to store on the OrderItem row and the
// exact line total to add to the order's total — these can differ for a
// quantity_upsell tier, since TotalPrice doesn't always divide evenly by
// quantity (e.g. 7700/3 = 2566.67). Charging round(unitPrice)*quantity would
// drift from the merchant's configured total (7701 instead of 7700); the
// line total must always be the exact configured amount, the per-unit price
// is a rounded display value only.
//
// packageQuantity is the tier to match against — the customer's full package
// pick, e.g. 3 for a 3-pack — which can differ from itemQuantity when a
// multi-variant package split into several OrderItems (one per chosen
// variant, same offerID, each with its own partial quantity). Matching tiers
// by itemQuantity in that case would never find the 3-pack tier and silently
// fall back to full retail price for every split line.
func PricedOrderItem(combo models.ProductVariantCombination, itemQuantity uint, packageQuantity uint, offerID *string, offerByID map[uuid.UUID]models.Offer) (unitPrice float64, lineTotal float64) {
	fallback := func() (float64, float64) { return combo.Price, combo.Price * float64(itemQuantity) }

	if offerID == nil {
		return fallback()
	}
	id, err := uuid.Parse(*offerID)
	if err != nil {
		return fallback()
	}
	offer, ok := offerByID[id]
	if !ok || !OfferAppliesToCombo(offer, combo) {
		return fallback()
	}
	if offer.OfferType != nil && *offer.OfferType == "quantity_upsell" {
		pkg, found := PackageForQuantity(offer.QuantityPackages, int(packageQuantity))
		if !found {
			return fallback()
		}
		if pkg.DiscountPercent != nil {
			unitPrice = math.Round(combo.Price * (1 - *pkg.DiscountPercent/100))
			return unitPrice, unitPrice * float64(itemQuantity)
		}
		unitPrice = math.Round(pkg.TotalPrice / float64(packageQuantity))
		if itemQuantity == packageQuantity {
			return unitPrice, pkg.TotalPrice
		}
		return unitPrice, unitPrice * float64(itemQuantity)
	}
	unitPrice = ComputeOfferedPrice(combo.Price, offer.DiscountType, offer.DiscountValue)
	return unitPrice, unitPrice * float64(itemQuantity)
}
