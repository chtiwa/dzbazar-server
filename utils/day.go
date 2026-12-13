package utils

import "time"

// Algeria is UTC+1 all year (no DST), so a fixed zone needs no tzdata.
var algiers = time.FixedZone("Africa/Algiers", 3600)

// ParseDay reads a "YYYY-MM-DD" date filter as midnight in Algeria, not UTC.
func ParseDay(s string) (time.Time, error) {
	return time.ParseInLocation("2006-01-02", s, algiers)
}
