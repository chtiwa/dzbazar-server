package controllers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/chtiwa/dzbazar-server/initializers"
	"github.com/chtiwa/dzbazar-server/models"
	"github.com/google/uuid"
)

// courierFeeExpr is what to take off an order's total to get the money the
// merchant keeps: the courier's real fee, else the price the customer paid.
// ponytail: an order unshipped and re-shipped by hand keeps the old parcel's fee.
const courierFeeExpr = "COALESCE(orders.courier_fee, orders.shipping_price, 0)"

// saveCourierFees stores a page of parcel fees in one statement. It is reporting
// data only, so a failure is logged and never interrupts the caller.
func saveCourierFees(shopID uuid.UUID, match string, fees map[string]float64) {
	if len(fees) == 0 {
		return
	}
	payload, _ := json.Marshal(fees)
	// match is one of the two literals below, never user input.
	err := initializers.DB.Exec("UPDATE orders SET courier_fee = v.value::numeric FROM jsonb_each_text(CAST(? AS jsonb)) v "+
		"WHERE orders.shop_id = ? AND "+match+" AND orders.courier_fee IS DISTINCT FROM v.value::numeric",
		string(payload), shopID).Error
	if err != nil {
		log.Printf("courier fee: shop %s: %v", shopID, err)
	}
}

// ZR/Leopard parcels are matched on externalId, which is our order id.
func saveZrFees(shopID uuid.UUID, parcels []zrParcelListItem) {
	fees := map[string]float64{}
	for _, p := range parcels {
		// a non-uuid key would fail the whole statement
		if id, err := uuid.Parse(p.ExternalID); err == nil && p.DeliveryPrice > 0 {
			fees[id.String()] = p.DeliveryPrice
		}
	}
	saveCourierFees(shopID, "orders.id = v.key::uuid", fees)
}

func saveOsenFees(shopID uuid.UUID, orders []osenOrderListItem) {
	fees := map[string]float64{}
	for _, o := range orders {
		if o.TrackingID != "" && o.Pricing.TotalPrice > 0 {
			fees[o.TrackingID] = o.Pricing.TotalPrice
		}
	}
	saveCourierFees(shopID, "orders.tracking_number = v.key", fees)
}

// backfillCourierFees reads every parcel a shop's couriers know about and stores
// the fees, so orders delivered before the setting was switched on count too.
func backfillCourierFees(shopID uuid.UUID) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("courier fee backfill: shop %s panicked: %v", shopID, r)
		}
	}()
	client := &http.Client{Timeout: 40 * time.Second}

	for _, find := range []func(uuid.UUID) (*models.DeliveryCompany, error){findZrIntegration, findLeopardIntegration} {
		integration, err := find(shopID)
		if err != nil {
			continue
		}
		for page := 1; page <= 50; page++ {
			body, _ := json.Marshal(map[string]any{"pageSize": zrSyncPageSize, "pageNumber": page})
			req, _ := http.NewRequest("POST", zrBaseFor(integration)+"/api/v1/parcels/search", bytes.NewReader(body))
			zrAuthHeaders(req, integration)
			req.Header.Set("Content-Type", "application/json")
			var list zrParcelsListResp
			if err := fetchJSON(client, req, &list); err != nil {
				log.Printf("courier fee backfill: shop %s zr: %v", shopID, err)
				break
			}
			saveZrFees(shopID, list.Items)
			if len(list.Items) < zrSyncPageSize {
				break
			}
		}
	}

	if integration, err := findOsenIntegration(shopID); err == nil {
		for page := 0; page < 100; page++ {
			req, _ := http.NewRequest("GET", fmt.Sprintf("%s/v1/orders?skip=%d&take=%d", osenBaseURL, page*osenSyncPageSize, osenSyncPageSize), nil)
			req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(integration.Token))
			var list osenOrdersListResp
			if err := fetchJSON(client, req, &list); err != nil {
				log.Printf("courier fee backfill: shop %s osen: %v", shopID, err)
				break
			}
			saveOsenFees(shopID, list.Data)
			if len(list.Data) < osenSyncPageSize {
				break
			}
		}
	}
	InvalidateDashboardCache(shopID)
}

func fetchJSON(client *http.Client, req *http.Request, out any) error {
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(out)
}
