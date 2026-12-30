package models

import "testing"

func TestOrderKeepsItsOwnAddress(t *testing.T) {
	// Client row after a later Stopdesk order wiped the commune.
	latest := Client{State: "Oran", StateCode: "31", StopdeskPoint: "Bureau Oran"}

	o := Order{State: "Alger", StateCode: "16", City: "Cheraga", Client: latest}
	_ = o.AfterFind(nil)
	if c := o.Client; c.State != "Alger" || c.StateCode != "16" || c.City != "Cheraga" || c.StopdeskPoint != "" {
		t.Fatalf("order address not kept: %+v", c)
	}

	legacy := Order{State: "Oran", Client: latest}
	_ = legacy.AfterFind(nil)
	if legacy.Client.StateCode != "31" || legacy.Client.StopdeskPoint != "Bureau Oran" {
		t.Fatalf("legacy order without snapshot must keep client address: %+v", legacy.Client)
	}
}
