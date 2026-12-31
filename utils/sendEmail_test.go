package utils

import "testing"

func TestOrderEmailSubject(t *testing.T) {
	items := []OrderEmailItem{{ProductName: "Montre"}, {ProductName: "Montre"}, {ProductName: "Sac"}}
	got := orderEmailSubject("Boutique", items, "Amine", "0550", 1)
	if want := "Boutique – Montre +1 – Amine – 0550 – 1"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
