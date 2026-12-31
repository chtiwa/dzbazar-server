package controllers

import (
	"encoding/json"
	"testing"
)

// The fee field names are the carriers', so a typo here would silently save nothing.
func TestCourierFeeFields(t *testing.T) {
	var zr zrParcelsListResp
	var osen osenOrdersListResp
	if err := json.Unmarshal([]byte(`{"items":[{"externalId":"a","deliveryPrice":700.0}]}`), &zr); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"data":[{"trackingId":"t","pricing":{"totalPrice":470}}]}`), &osen); err != nil {
		t.Fatal(err)
	}
	if zr.Items[0].DeliveryPrice != 700 || osen.Data[0].Pricing.TotalPrice != 470 {
		t.Fatal("fee not decoded")
	}
}
