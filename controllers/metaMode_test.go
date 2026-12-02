package controllers

import "testing"

func TestMetaModeAllows(t *testing.T) {
	cases := []struct {
		mode, status string
		want         bool
	}{
		{"all", "En attente", true}, {"", "En attente", true},
		{"confirmed", "En attente", false}, {"confirmed", "Confirmé", true},
		{"confirmed", "Expedié", true}, {"confirmed", "Livré", true},
		{"confirmed", "Annulé", false}, {"confirmed", "Retour", false},
		{"delivered", "Confirmé", false}, {"delivered", "Livré", true},
	}
	for _, c := range cases {
		if got := metaModeAllows(c.mode, c.status); got != c.want {
			t.Errorf("%s/%s = %v, want %v", c.mode, c.status, got, c.want)
		}
	}
}
