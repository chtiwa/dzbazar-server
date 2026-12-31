package dto

import "testing"

func TestSocialApp(t *testing.T) {
	for ua, want := range map[string]string{
		"Mozilla/5.0 (Linux; Android 13) Chrome/120 Mobile Safari/537.36 Instagram 312.0 Android": "instagram",
		"Mozilla/5.0 (iPhone) Mobile/15E148 [FBAN/FBIOS;FBAV/440.0]":                              "facebook",
		"Mozilla/5.0 (Linux; Android 13; wv) Chrome/120 [FB_IAB/FB4A;FBAV/440.0]":                 "facebook",
		"Mozilla/5.0 (Linux; Android 13) Chrome/120 Mobile Safari/537.36":                          "",
		"": "",
	} {
		if got := socialApp("organic", ua); got != want {
			t.Errorf("socialApp(%q) = %q, want %q", ua, got, want)
		}
	}
}
