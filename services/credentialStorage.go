package services

import "strings"

// Encrypt-on-write helpers for third-party API credentials, so controllers
// never write plaintext Pixel.AccessToken / DeliveryCompany.Token/MerchantID
// to the DB directly (see server/services/encryption.go for the cipher).
// These stay DB-agnostic (no *gorm.DB) so callers can use them inside an
// existing transaction rather than being forced onto a fresh connection.

// EncryptPixelAccessToken encrypts a non-empty access token for storage.
// Empty input (no token / clearing the token) passes through unchanged.
func EncryptPixelAccessToken(rawAccessToken string) (string, error) {
	if rawAccessToken == "" {
		return "", nil
	}
	return EncryptField(rawAccessToken)
}

// DecryptPixelAccessToken also accepts tokens stored before encryption existed
// (raw Meta tokens start with "EAA"); without this their CAPI sends silently stop.
func DecryptPixelAccessToken(stored string) (string, error) {
	plain, err := DecryptField(stored)
	if err != nil && strings.HasPrefix(stored, "EAA") {
		return stored, nil
	}
	return plain, err
}

// EncryptDeliveryCredentials encrypts a non-empty carrier token/merchant ID
// pair for storage. Empty input passes through unchanged.
func EncryptDeliveryCredentials(rawToken, rawMerchantID string) (token string, merchantID string, err error) {
	token, err = EncryptField(rawToken)
	if err != nil {
		return "", "", err
	}
	merchantID, err = EncryptField(rawMerchantID)
	if err != nil {
		return "", "", err
	}
	return token, merchantID, nil
}
