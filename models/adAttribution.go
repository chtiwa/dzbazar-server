package models

// AdAttribution is the campaign/ad a customer clicked, from the URL parameters
// the merchant adds to their ads. Public input, optional, never validated in a
// way that can reject an order.
type AdAttribution struct {
	UtmCampaign string `json:"utmCampaign"`
	UtmContent  string `json:"utmContent"` // ad name
	CampaignID  string `json:"campaignId"`
	AdID        string `json:"adId"`
}

// Clean trims oversized values.
func (a AdAttribution) Clean() AdAttribution {
	cut := func(s string) string {
		if r := []rune(s); len(r) > 200 {
			return string(r[:200])
		}
		return s
	}
	return AdAttribution{cut(a.UtmCampaign), cut(a.UtmContent), cut(a.CampaignID), cut(a.AdID)}
}
