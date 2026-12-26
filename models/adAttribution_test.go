package models

import (
	"strings"
	"testing"
)

func TestAdAttributionClean(t *testing.T) {
	got := AdAttribution{UtmCampaign: strings.Repeat("ع", 500), AdID: "123"}.Clean()
	if len([]rune(got.UtmCampaign)) != 200 || got.AdID != "123" {
		t.Fatalf("got %d runes, ad %q", len([]rune(got.UtmCampaign)), got.AdID)
	}
}
