package services

import (
	"testing"
	"time"
)

func TestPhoneKey(t *testing.T) {
	for in, want := range map[string]string{
		"0554123456":        "554123456",
		"+213 554 12 34 56": "554123456",
		"213554123456":      "554123456",
		"05-54-12-34-56":    "554123456",
		"":                  "",
		"123":               "",
	} {
		if got := phoneKey(in); got != want {
			t.Errorf("phoneKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestGraceActive(t *testing.T) {
	now := time.Now()
	past := func(d time.Duration) *time.Time { x := now.Add(-d); return &x }
	future := now.Add(time.Hour)
	for name, c := range map[string]struct {
		exp   *time.Time
		proof bool
		want  bool
	}{
		"not lapsed":       {&future, true, false},
		"nil expiry":       {nil, true, false},
		"within grace":     {past(time.Hour), false, true},
		"past grace":       {past(5 * 24 * time.Hour), false, false},
		"past grace+proof": {past(30 * 24 * time.Hour), true, true},
	} {
		if got := graceActive(c.exp, now, c.proof); got != c.want {
			t.Errorf("%s: got %v want %v", name, got, c.want)
		}
	}
}
