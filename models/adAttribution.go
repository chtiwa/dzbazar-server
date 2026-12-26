package models

// AdAttribution is the campaign/ad a customer clicked, from the URL parameters
// the merchant adds to their ads. Public input, optional, never validated in a
// way that can reject an order.
type AdAttribution struct {
	UtmCampaign string `json:"utmCampaign"`
	UtmContent  string `json:"utmContent"` // ad name
	CampaignID  string `json:"campaignId"`
	UtmTerm     string `json:"utmTerm"` // ad set (TikTok: ad group) name
	AdsetID     string `json:"adsetId"`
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
	return AdAttribution{
		UtmCampaign: cut(a.UtmCampaign), UtmContent: cut(a.UtmContent), CampaignID: cut(a.CampaignID),
		UtmTerm: cut(a.UtmTerm), AdsetID: cut(a.AdsetID), AdID: cut(a.AdID),
	}
}
