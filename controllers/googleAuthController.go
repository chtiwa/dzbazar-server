package controllers

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/chtiwa/dzbazar-server/initializers"
	"github.com/chtiwa/dzbazar-server/models"
	"github.com/gin-gonic/gin"
)

// googleClaims is the subset of Google's tokeninfo response we trust.
type googleClaims struct {
	Aud           string `json:"aud"`
	Email         string `json:"email"`
	EmailVerified string `json:"email_verified"`
	GivenName     string `json:"given_name"`
	FamilyName    string `json:"family_name"`
}

// verifyGoogleIDToken asks Google to validate the ID token (signature + expiry).
// ponytail: one HTTP hop per sign-in; swap for local JWKS verification if volume matters.
func verifyGoogleIDToken(idToken, clientID string) (*googleClaims, bool) {
	hc := http.Client{Timeout: 5 * time.Second}
	resp, err := hc.Get("https://oauth2.googleapis.com/tokeninfo?id_token=" + url.QueryEscape(idToken))
	if err != nil || resp.StatusCode != http.StatusOK {
		return nil, false
	}
	defer resp.Body.Close()
	var cl googleClaims
	if json.NewDecoder(resp.Body).Decode(&cl) != nil {
		return nil, false
	}
	if cl.Aud != clientID || cl.EmailVerified != "true" || cl.Email == "" {
		return nil, false
	}
	return &cl, true
}

// GoogleAuth signs in (or signs up) with a Google ID token. Disabled until
// GOOGLE_CLIENT_ID is set — the admin UI shows "coming soon" meanwhile.
func GoogleAuth(c *gin.Context) {
	clientID := os.Getenv("GOOGLE_CLIENT_ID")
	if clientID == "" {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "Google sign-in is not available yet"})
		return
	}

	var body struct {
		Credential string `json:"credential" binding:"required"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		RespondError(c, http.StatusBadRequest, "Invalid request body", err)
		return
	}

	cl, ok := verifyGoogleIDToken(body.Credential, clientID)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "message": "Invalid Google credential"})
		return
	}
	email := normalizeEmail(cl.Email)

	var user models.User
	err := initializers.DB.Preload("Memberships").Where("email = ?", email).First(&user).Error
	if err != nil {
		// New account: Google already verified the email, so skip the OTP step.
		// Phone is collected later (column is NOT NULL, empty string is allowed).
		user = models.User{
			FirstName:  cl.GivenName,
			LastName:   cl.FamilyName,
			Email:      email,
			Role:       "owner",
			IsVerified: true,
		}
		if err := initializers.DB.Create(&user).Error; err != nil {
			RespondError(c, http.StatusInternalServerError, "Failed to create account", err)
			return
		}
	} else if !user.IsVerified {
		initializers.DB.Model(&user).Updates(map[string]any{"is_verified": true, "email_otp": "", "email_otp_expires_at": nil})
		user.IsVerified = true
	}

	if user.IsSuspended {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "This account has been suspended"})
		return
	}
	if err := setAuthCookies(c, user); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "Failed to create authentication cookies"})
		return
	}
	sanitizeUser(&user)
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "Logged in successfully", "role": user.Role, "user": user})
}

// SetMyPhone lets a Google-created account (empty phone) fill in its number.
func SetMyPhone(c *gin.Context) {
	u, ok := c.Get("user")
	user, isUser := u.(models.User)
	if !ok || !isUser {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "message": "Unauthenticated user"})
		return
	}
	var body struct {
		PhoneNumber string `json:"phoneNumber" binding:"required,min=8,max=20"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		RespondError(c, http.StatusBadRequest, "Invalid phone number", err)
		return
	}
	if err := initializers.DB.Model(&models.User{}).Where("id = ?", user.ID).Update("phone_number", strings.TrimSpace(body.PhoneNumber)).Error; err != nil {
		RespondError(c, http.StatusInternalServerError, "Failed to save phone number", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}
