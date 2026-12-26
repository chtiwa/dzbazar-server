package controllers

import "testing"

func TestVisitSource(t *testing.T) {
	for _, s := range []string{"facebook", "tiktok", "organic"} {
		if got := visitSource(s); got == nil || *got != s {
			t.Errorf("visitSource(%q) = %v", s, got)
		}
	}
	for _, s := range []string{"", "Facebook", "x"} {
		if got := visitSource(s); got != nil {
			t.Errorf("visitSource(%q) = %q, want nil", s, *got)
		}
	}
}
