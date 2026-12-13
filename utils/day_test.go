package utils

import (
	"testing"
	"time"
)

func TestParseDayIsAlgerianMidnight(t *testing.T) {
	from, err := ParseDay("2026-12-12")
	if err != nil {
		t.Fatal(err)
	}
	to := from.AddDate(0, 0, 1)
	// 00:30 on the 13th in Algiers is 23:30 UTC on the 12th: must be outside the 12th.
	late := time.Date(2026, 12, 12, 23, 30, 0, 0, time.UTC)
	early := time.Date(2026, 12, 11, 23, 30, 0, 0, time.UTC) // 00:30 on the 12th
	if late.Before(to) {
		t.Error("order from the 13th leaked into the 12th")
	}
	if early.Before(from) {
		t.Error("early order of the 12th was excluded")
	}
}
