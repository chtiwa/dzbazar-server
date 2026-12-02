package services

import (
	"testing"

	"github.com/chtiwa/dzbazar-server/models"
	"github.com/google/uuid"
)

func TestPricedOrderItem(t *testing.T) {
	combo := models.ProductVariantCombination{Price: 2900}

	t.Run("no offerId falls back to combo price", func(t *testing.T) {
		unitPrice, lineTotal := PricedOrderItem(combo, 1, 1, nil, map[uuid.UUID]models.Offer{})
		if unitPrice != 2900 || lineTotal != 2900 {
			t.Errorf("got (%v, %v), want (2900, 2900)", unitPrice, lineTotal)
		}
	})

	t.Run("unresolvable offerId falls back to combo price", func(t *testing.T) {
		id := uuid.New().String()
		unitPrice, lineTotal := PricedOrderItem(combo, 1, 1, &id, map[uuid.UUID]models.Offer{})
		if unitPrice != 2900 || lineTotal != 2900 {
			t.Errorf("got (%v, %v), want (2900, 2900) — unresolved offer must never change price", unitPrice, lineTotal)
		}
	})

	t.Run("percent discount offer recomputed server-side", func(t *testing.T) {
		offerID := uuid.New()
		idStr := offerID.String()
		offers := map[uuid.UUID]models.Offer{
			offerID: {DiscountType: "percent", DiscountValue: 10},
		}
		unitPrice, lineTotal := PricedOrderItem(combo, 3, 3, &idStr, offers)
		if unitPrice != 2610 || lineTotal != 7830 {
			t.Errorf("got (%v, %v), want (2610, 7830) — 10%% off 2900, client-sent price must be ignored", unitPrice, lineTotal)
		}
	})

	t.Run("quantity package priced by exact quantity match, unit price rounded", func(t *testing.T) {
		offerID := uuid.New()
		idStr := offerID.String()
		quantityUpsell := "quantity_upsell"
		offers := map[uuid.UUID]models.Offer{
			offerID: {
				OfferType: &quantityUpsell,
				QuantityPackages: []models.OfferQuantityPackage{
					{Quantity: 1, TotalPrice: 2900},
					{Quantity: 2, TotalPrice: 5300},
					{Quantity: 3, TotalPrice: 7500},
				},
			},
		}
		unitPrice, lineTotal := PricedOrderItem(combo, 2, 2, &idStr, offers)
		if unitPrice != 2650 || lineTotal != 5300 {
			t.Errorf("got (%v, %v), want (2650, 5300) — 5300/2 per-unit for the 2-pack tier, exact total", unitPrice, lineTotal)
		}
	})

	t.Run("non-divisible tier: line total stays exact even though unit price rounds", func(t *testing.T) {
		offerID := uuid.New()
		idStr := offerID.String()
		quantityUpsell := "quantity_upsell"
		offers := map[uuid.UUID]models.Offer{
			offerID: {
				OfferType:        &quantityUpsell,
				QuantityPackages: []models.OfferQuantityPackage{{Quantity: 3, TotalPrice: 7700}},
			},
		}
		unitPrice, lineTotal := PricedOrderItem(combo, 3, 3, &idStr, offers)
		// 7700/3 = 2566.67 -> rounds to 2567 for display, but the charged
		// total must stay exactly 7700, not 2567*3=7701 (the regression this
		// test guards: reported as "8501 instead of 8500" with an 800 DA
		// shipping charge added on top of a 7700 DA / 3-unit tier).
		if unitPrice != 2567 {
			t.Errorf("unitPrice = %v, want 2567 (rounded display value)", unitPrice)
		}
		if lineTotal != 7700 {
			t.Errorf("lineTotal = %v, want exactly 7700 (merchant's configured total, no rounding drift)", lineTotal)
		}
	})

	t.Run("quantity mismatching any tier falls back to combo price", func(t *testing.T) {
		offerID := uuid.New()
		idStr := offerID.String()
		quantityUpsell := "quantity_upsell"
		offers := map[uuid.UUID]models.Offer{
			offerID: {
				OfferType:        &quantityUpsell,
				QuantityPackages: []models.OfferQuantityPackage{{Quantity: 1, TotalPrice: 2900}},
			},
		}
		unitPrice, lineTotal := PricedOrderItem(combo, 5, 5, &idStr, offers)
		if unitPrice != 2900 || lineTotal != 14500 {
			t.Errorf("got (%v, %v), want (2900, 14500) — tampered quantity with no matching tier must not get a discount", unitPrice, lineTotal)
		}
	})

	t.Run("multi-variant package split across lines still matches the full-package tier", func(t *testing.T) {
		// e.g. a 3-pack where the customer picked 2 of one variant and 1 of
		// another — checkout sends two OrderItems for the same offerId, each
		// with its own partial quantity (2 and 1), but the tier is keyed on 3.
		offerID := uuid.New()
		idStr := offerID.String()
		quantityUpsell := "quantity_upsell"
		offers := map[uuid.UUID]models.Offer{
			offerID: {
				OfferType:        &quantityUpsell,
				QuantityPackages: []models.OfferQuantityPackage{{Quantity: 3, TotalPrice: 7500}},
			},
		}
		unitPrice, lineTotal := PricedOrderItem(combo, 2, 3, &idStr, offers)
		if unitPrice != 2500 || lineTotal != 5000 {
			t.Errorf("got (%v, %v), want (2500, 5000) — 7500/3 per-unit applied to this line's 2 units", unitPrice, lineTotal)
		}
		unitPrice2, lineTotal2 := PricedOrderItem(combo, 1, 3, &idStr, offers)
		if unitPrice2 != 2500 || lineTotal2 != 2500 {
			t.Errorf("got (%v, %v), want (2500, 2500) — same tier, this line's remaining 1 unit", unitPrice2, lineTotal2)
		}
	})
}

func TestComputeOfferedPrice(t *testing.T) {
	cases := []struct {
		base, value float64
		dtype       string
		want        float64
	}{
		{2500, 10, "percent", 2250},
		{2500, 500, "fixed", 2000},
		{2500, 900, "override_price", 900},
		{2500, 0, "percent", 2500},
	}
	for _, tc := range cases {
		got := ComputeOfferedPrice(tc.base, tc.dtype, tc.value)
		if got != tc.want {
			t.Errorf("ComputeOfferedPrice(%v, %q, %v) = %v, want %v", tc.base, tc.dtype, tc.value, got, tc.want)
		}
	}
}

func TestPackageForQuantity(t *testing.T) {
	pkgs := []models.OfferQuantityPackage{
		{Quantity: 1, TotalPrice: 2900},
		{Quantity: 2, TotalPrice: 5300},
		{Quantity: 3, TotalPrice: 7500},
	}

	if pkg, ok := PackageForQuantity(pkgs, 2); !ok || pkg.TotalPrice != 5300 {
		t.Errorf("PackageForQuantity(2) = (%+v, %v), want (TotalPrice:5300, true)", pkg, ok)
	}
	if _, ok := PackageForQuantity(pkgs, 5); ok {
		t.Error("PackageForQuantity(5) should not match — no tier configured for that quantity")
	}
}

func withID(id, prod uuid.UUID) models.ProductVariantCombination {
	c := models.ProductVariantCombination{ProductID: prod}
	c.ID = id
	return c
}

func TestOfferAppliesToCombo(t *testing.T) {
	offerProd, otherProd, trigger := uuid.New(), uuid.New(), uuid.New()
	comboID := uuid.New()
	qu := "quantity_upsell"

	cases := []struct {
		name  string
		offer models.Offer
		combo models.ProductVariantCombination
		want  bool
	}{
		{"offer product variant", models.Offer{OfferProductID: offerProd}, models.ProductVariantCombination{ProductID: offerProd}, true},
		{"foreign product line", models.Offer{OfferProductID: offerProd}, models.ProductVariantCombination{ProductID: otherProd}, false},
		{"listed variant", models.Offer{OfferProductID: offerProd, OfferVariantIDs: []uuid.UUID{comboID}}, withID(comboID, offerProd), true},
		{"unlisted variant", models.Offer{OfferProductID: offerProd, OfferVariantIDs: []uuid.UUID{uuid.New()}}, withID(comboID, offerProd), false},
		{"quantity_upsell on trigger", models.Offer{OfferType: &qu, TriggerProductID: trigger}, models.ProductVariantCombination{ProductID: trigger}, true},
		{"quantity_upsell on other", models.Offer{OfferType: &qu, TriggerProductID: trigger}, models.ProductVariantCombination{ProductID: otherProd}, false},
	}
	for _, tc := range cases {
		if got := OfferAppliesToCombo(tc.offer, tc.combo); got != tc.want {
			t.Errorf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
}

func TestPricedOrderItemIgnoresOfferOnForeignLine(t *testing.T) {
	offerID := uuid.New()
	idStr := offerID.String()
	offers := map[uuid.UUID]models.Offer{
		offerID: {OfferProductID: uuid.New(), DiscountType: "override_price", DiscountValue: 1},
	}
	combo := models.ProductVariantCombination{ProductID: uuid.New(), Price: 2900}
	unit, total := PricedOrderItem(combo, 2, 2, &idStr, offers)
	if unit != 2900 || total != 5800 {
		t.Errorf("got (%v, %v), want base price (2900, 5800)", unit, total)
	}
}

func TestApplyLandingPageOverrides(t *testing.T) {
	id1, id2 := uuid.New(), uuid.New()
	offers := map[uuid.UUID]models.Offer{
		id1: {DiscountType: "percent", DiscountValue: 10},
		id2: {DiscountType: "percent", DiscountValue: 10},
	}
	dt, dv := "fixed", 500.0
	ApplyLandingPageOverrides(offers, []models.OfferPageOverride{
		{OfferID: id1, Enabled: true, DiscountType: &dt, DiscountValue: &dv},
		{OfferID: id2, Enabled: false},
	})
	if o := offers[id1]; o.DiscountType != "fixed" || o.DiscountValue != 500 {
		t.Errorf("override not applied: %+v", o)
	}
	if _, ok := offers[id2]; ok {
		t.Error("disabled override must drop the offer (base price)")
	}
	combo := models.ProductVariantCombination{Price: 2900}
	idStr := id1.String()
	if unit, _ := PricedOrderItem(combo, 1, 1, &idStr, offers); unit != 2400 {
		t.Errorf("unit = %v, want 2400 (override discount charged)", unit)
	}
}
