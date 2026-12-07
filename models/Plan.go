package models

import (
	"math"
	"time"

	"github.com/google/uuid"
)

type Plan struct {
	BaseModel
	Name     string  `gorm:"not null;uniqueIndex" json:"name"`
	Price    float64 `gorm:"not null;default:0" json:"price"`
	IsActive bool    `gorm:"default:true" json:"isActive"`

	// ---- Caps (-1 = unlimited) ----
	MaxShops        int `gorm:"not null;default:1" json:"maxShops"`
	MaxProducts     int `gorm:"not null;default:-1" json:"maxProducts"`
	MaxOrders       int `gorm:"not null;default:-1" json:"maxOrders"`
	MaxLandingPages int `gorm:"not null;default:-1" json:"maxLandingPages"`
	MaxUsers        int `gorm:"not null;default:-1" json:"maxUsers"` // shop members

	// One unified AI credits allowance per subscription period (-1 =
	// unlimited). Spent by AI features at services.CreditCost* rates;
	// "used" is a weighted SUM over the ai_description_usages and
	// landing_page_image_gen_usages logs since ShopSubscription.StartedAt
	// (see services.CheckCreditBudget) — there is no stored balance.
	CreditsPerMonth int `gorm:"not null;default:0" json:"creditsPerMonth"`

	// ---- Pixels ----
	MaxFacebookPixels int `gorm:"not null;default:1" json:"maxFacebookPixels"`
	MaxTikTokPixels   int `gorm:"not null;default:1" json:"maxTikTokPixels"`

	// ---- Order features ----
	HasConfirmationOrders bool `gorm:"default:true" json:"hasConfirmationOrders"`
	HasAbandonedOrders    bool `gorm:"default:false" json:"hasAbandonedOrders"`
	HasOrderTracking      bool `gorm:"default:false" json:"hasOrderTracking"` // suivi
	HasOrderHourlyStats   bool `gorm:"default:false" json:"hasOrderHourlyStats"`

	// Help chat can read live shop data (KPIs, orders) via tools — Pro tier.
	HasAssistantActions bool `gorm:"default:false" json:"hasAssistantActions"`

	// ---- Client features ----
	// Saves clients on order + tracks delivery status — paid tiers only
	HasClientTracking bool `gorm:"default:false" json:"hasClientTracking"`
}

const (
	PeriodMonthly = "monthly"
	PeriodYearly  = "yearly"
	// YearlyDiscount is taken off 12x the monthly price for a yearly cycle.
	YearlyDiscount = 0.2
)

// PeriodDays is the cycle length a subscription runs per paid period.
func PeriodDays(period string) int {
	if period == PeriodYearly {
		return 365
	}
	return 30
}

// PeriodPrice is what one full cycle of a plan costs, before the transfer fee.
func PeriodPrice(monthly float64, period string) float64 {
	if period == PeriodYearly {
		return math.Round(monthly*12*(1-YearlyDiscount)*100) / 100
	}
	return monthly
}

type ShopSubscription struct {
	BaseModel
	ShopID    uuid.UUID  `gorm:"type:uuid;not null;uniqueIndex" json:"shopId"`
	PlanID    uuid.UUID  `gorm:"type:uuid;not null" json:"planId"`
	Plan      Plan       `gorm:"foreignKey:PlanID;references:ID" json:"plan"`
	StartedAt time.Time  `gorm:"not null" json:"startedAt"`
	ExpiresAt *time.Time `json:"expiresAt"` // null = no expiry
	Period    string     `gorm:"not null;default:monthly" json:"period"` // billing cycle of the current paid term

	ExpiryReminderSentAt *time.Time `json:"expiryReminderSentAt"` // set when the 3-day-before email is sent; reset to nil whenever ExpiresAt changes
}
