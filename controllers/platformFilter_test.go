package controllers

import (
	"strings"
	"testing"
)

func TestPlatformCondition(t *testing.T) {
	if got := platformCondition(""); got != "" {
		t.Errorf("empty selection must not filter, got %q", got)
	}
	if got := platformCondition("bogus"); got != "" {
		t.Errorf("unknown value must not filter, got %q", got)
	}
	got := platformCondition("facebook,instagram")
	want := "(" + platformSQL["facebook"] + ") OR (" + platformSQL["instagram"] + ")"
	if got != want {
		t.Errorf("got %q", got)
	}
	if strings.Contains(got, "?") {
		t.Error("a ? would be read as a bind placeholder")
	}
}
