package services

import "testing"

// Tokens saved before at-rest encryption are raw Meta tokens ("EAA...").
func TestDecryptPixelAccessTokenAcceptsLegacyPlaintext(t *testing.T) {
	got, err := DecryptPixelAccessToken("EAAlegacyTokenNotBase64_-")
	if err != nil || got != "EAAlegacyTokenNotBase64_-" {
		t.Fatalf("legacy token: got %q, err %v", got, err)
	}
	if _, err := DecryptPixelAccessToken("garbage"); err == nil {
		t.Fatal("non-token garbage must still error")
	}
}
