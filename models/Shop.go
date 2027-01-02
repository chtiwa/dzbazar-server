package models

import "github.com/google/uuid"

type Shop struct {
	BaseModel

	Name         string    `gorm:"not null" json:"name"`
	Slug         string    `gorm:"uniqueIndex;not null" json:"slug"`
	Description  string    `json:"description"`
	Phone        string    `json:"phone"`
	Email        string    `json:"email"`
	Address      string    `json:"address"`
	FacebookURL  string    `json:"facebookUrl"`
	InstagramURL string    `json:"instagramUrl"`
	TiktokURL    string    `json:"tiktokUrl"`
	OwnerID      uuid.UUID `gorm:"type:uuid;not null;index" json:"ownerId"`
	Owner        User      `gorm:"foreignKey:OwnerID;references:ID" json:"owner"`
	IsActive     bool      `gorm:"default:true" json:"isActive"`
	// Operator-entered reason for the most recent suspension, shown to
	// merchant support. Cleared on reactivate.
	SuspendReason *string        `json:"suspendReason"`
	IsVerified    bool           `gorm:"default:false" json:"isVerified"`
	LogoImage     *ShopLogoImage `gorm:"foreignKey:ShopID;references:ID" json:"logoImage"`

	// Round-robin cursor for confirmatrice auto-assignment (services.AutoAssignOrder).
	ConfirmatriceCursor int64 `gorm:"not null;default:0" json:"-"`
	// Off = new orders stay unassigned for manual assignment. Defaults on to
	// preserve the behaviour shops had before this toggle existed.
	AutoAssignEnabled bool `gorm:"not null;default:true" json:"autoAssignEnabled"`

	// Auto-reassign: a still-"En attente" assigned order moves to another
	// eligible confirmatrice after this many minutes (0 = off). Optionally only
	// swept inside an Algiers-local hour window [start, end).
	ReassignAfterMinutes  int  `gorm:"not null;default:0" json:"reassignAfterMinutes"`
	ReassignWindowEnabled bool `gorm:"not null;default:false" json:"reassignWindowEnabled"`
	ReassignWindowStart   int  `gorm:"not null;default:10" json:"reassignWindowStart"`
	ReassignWindowEnd     int  `gorm:"not null;default:18" json:"reassignWindowEnd"`

	// Per-shop fraud-signal toggles (services.FraudHiddenReason). Each defaults
	// off — these are best-effort heuristics that shadow-ban real orders when
	// wrong, so an owner opts in deliberately rather than inheriting a platform
	// default.
	BanIncognitoEnabled  bool `gorm:"not null;default:false" json:"banIncognitoEnabled"`
	BanVpnEnabled        bool `gorm:"not null;default:false" json:"banVpnEnabled"`
	BanDatacenterEnabled bool `gorm:"not null;default:false" json:"banDatacenterEnabled"`

	// Master switches for the owner's per-client fbp/ttp bans (FlaggedClient).
	// Off = existing flags stay stored but stop blocking orders; on again = they
	// resume. Default on so nothing changes for existing shops.
	BanFacebookIDEnabled bool `gorm:"not null;default:true" json:"banFacebookIdEnabled"`
	BanTiktokIDEnabled   bool `gorm:"not null;default:true" json:"banTiktokIdEnabled"`

	// When on, checkout always charges 0 for shipping regardless of the
	// wilaya's DeliveryRate — see services.ResolveShipping.
	FreeDeliveryEnabled bool `gorm:"not null;default:false" json:"freeDeliveryEnabled"`
	CourierPricingEnabled bool `gorm:"not null;default:false" json:"courierPricingEnabled"`
	SimpleDashboardEnabled bool `gorm:"not null;default:false" json:"simpleDashboardEnabled"`

	// Per-browser repeat-order cooldown in hours (0 = off). See CreateOrderByShopID.
	OrderCooldownHours int `gorm:"not null;default:24" json:"orderCooldownHours"`

	Members  []ShopMember `gorm:"foreignKey:ShopID;constraint:OnDelete:CASCADE" json:"members,omitempty"`
	Products []Product    `gorm:"foreignKey:ShopID;constraint:OnDelete:CASCADE" json:"products"`
	Orders   []Order      `gorm:"foreignKey:ShopID;constraint:OnDelete:CASCADE" json:"orders"`
	Clients  []Client     `gorm:"foreignKey:ShopID;constraint:OnDelete:CASCADE" json:"clients"`
	Pixels   []Pixel      `gorm:"foreignKey:ShopID;constraint:OnDelete:CASCADE" json:"pixels"`
}

type ShopLogoImage struct {
	BaseModel
	ShopID uuid.UUID `gorm:"not null" json:"shopId"`
	URL    string    `gorm:"not null" json:"url"`
}
