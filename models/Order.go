package models

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type OrderStatus string

// 1. The Main Order (The Box being shipped)
type Order struct {
	BaseModel
	ShopID uuid.UUID `gorm:"not null;index;index:idx_orders_shop_hidden_created,priority:1" json:"shopId"`

	// THE FIX: Link the order to the new Client model
	ClientID uuid.UUID `gorm:"not null;index" json:"clientId"`
	Client   Client    `gorm:"foreignKey:ClientID;references:ID" json:"client"`

	// Financials & Shipping
	ShippingMethod string  `json:"shippingMethod"`
	ShippingPrice  float64 `json:"shippingPrice"`
	TotalPrice     float64 `json:"totalPrice"` // Sum of all items + shipping
	Status         string  `gorm:"default:En attente" json:"status"`

	// Coupon applied at checkout, if any. Kept for audit/display only — discounting
	// already happened server-side before TotalPrice was computed.
	CouponID       *uuid.UUID `gorm:"type:uuid" json:"couponId"`
	DiscountAmount float64    `gorm:"default:0" json:"discountAmount"`

	// Date the order was rescheduled to, set when Status is "Reporté".
	ReportedDate *time.Time `json:"reportedDate"`

	Note string `gorm:"omitempty" json:"note"`

	// Marketing & COD Flags
	TrackingNumber   string `json:"trackingNumber"`
	Ouvrable         bool   `gorm:"default:false" json:"ouvrable"`
	Fragile          bool   `gorm:"default:false" json:"fragile"`
	Essayable        bool   `gorm:"default:false" json:"essayable"`
	FBclid           string `json:"fbclid"`
	FBc              string `json:"fbc"`
	FBp              string `json:"fbp"`
	TTclid           string `json:"ttclid"`
	TTp              string `json:"ttp"`
	ConversionSource string `json:"conversionSource"`
	AdAttribution
	// Staff converted this order from an abandoned lead.
	FromAbandoned bool `gorm:"not null;default:false" json:"fromAbandoned"`
	IsShipped        bool   `gorm:"default:false" json:"isShipped"`

	// Landing page this order was placed from, if any (nil for plain product-page orders).
	// Attribution only — never blocks checkout if missing/invalid.
	LandingPageID *uuid.UUID `gorm:"type:uuid" json:"landingPageId"`

	// Set at creation when the client's fullName contains a banned cussword,
	// or when their fbp/ttp was previously banned by the store owner. The
	// order still succeeds for the client (no different UX, no tip-off), but
	// it's excluded from the default admin order list and fires no pixel
	// event. Owners can still view these under the "flagged" list filter.
	IsHidden bool `gorm:"default:false;index:idx_orders_shop_hidden_created,priority:2" json:"isHidden"`

	// Why IsHidden was set: "cussword", "banned_client", "incognito", "vpn",
	// "datacenter", or "" for orders hidden before this column existed.
	HiddenReason string `gorm:"not null;default:''" json:"hiddenReason"`

	// IP address of the client at order time — informational only, shown to
	// the owner reviewing a flagged order. Not used to match/ban clients:
	// Algerian mobile carriers heavily NAT, so IP is too shared to be a
	// reliable identifier (unlike fbp/ttp, which are unique to the browser).
	ClientIP string `json:"clientIp"`

	// Customer's User-Agent captured at creation time — the only point the
	// real customer UA is available. Replayed into the Meta CAPI Purchase
	// call at confirmation time instead of the confirming admin's own UA.
	ClientUserAgent string `json:"clientUserAgent"`

	// Set once a Meta CAPI Purchase event has been successfully sent for
	// this order. Doubles as the idempotency claim: NULL means eligible to
	// send, non-NULL means already sent (or currently being attempted).
	MetaPurchaseSentAt *time.Time `json:"metaPurchaseSentAt"`

	// Counts every Meta CAPI Purchase send attempt for this order (success or
	// failure). StartMetaPurchaseRetrySweep stops retrying once this hits
	// metaPurchaseMaxAttempts, so a permanently-broken pixel config doesn't
	// retry forever.
	MetaPurchaseAttempts int `gorm:"not null;default:0" json:"metaPurchaseAttempts"`

	// Set once this order has been successfully appended as a row to the
	// shop's connected Google Sheet. Same idempotency-claim shape as
	// MetaPurchaseSentAt: NULL means eligible to export, non-NULL means
	// already sent (or currently being attempted).
	SheetsExportSentAt *time.Time `json:"sheetsExportSentAt"`

	// Counts every Google Sheets export attempt for this order (success or
	// failure). StartSheetsExportRetrySweep stops retrying once this hits
	// sheetsExportMaxAttempts.
	SheetsExportAttempts int `gorm:"not null;default:0" json:"sheetsExportAttempts"`

	// The actual page URL the customer's browser was on at checkout
	// (window.location.href, captured client-side). Used as the
	// event_source_url / page.url for the Meta and TikTok CAPI sends instead
	// of a hardcoded domain literal — this platform is one multi-tenant
	// client serving shops by slug, not one storefront domain per shop.
	PageURL string `json:"pageUrl"`

	// Carrier the order was actually handed to, and when — set once at
	// shipping time, independent of any later edits to the order (unlike
	// UpdatedAt, which bumps on every unrelated change).
	// Wilaya at order time (clients.state is overwritten by repeat orders).
	State string `gorm:"not null;default:''" json:"-"`
	// Rest of the delivery address, frozen for the same reason. Read it through
	// order.Client: AfterFind copies it there.
	StateCode     string `gorm:"not null;default:''" json:"-"`
	City          string `gorm:"not null;default:''" json:"-"`
	StopdeskPoint string `gorm:"not null;default:''" json:"-"`

	ShippedAt    *time.Time                `json:"shippedAt"`
	ShippedViaID *uuid.UUID                `gorm:"type:uuid" json:"shippedViaId"`
	ShippedVia   *AvailableDeliveryCompany `gorm:"foreignKey:ShippedViaID;references:ID" json:"shippedVia"`

	// Confirmatrice (ShopMember with role='confirmation') responsible for
	// calling/confirming this order. Nil until assigned (auto round-robin at
	// creation, or manual). "Was it confirmed" is answered from the
	// order.status_changed audit trail (see services.ConfirmationRates), not
	// a column here — the audit log already records that.
	AssignedMemberID *uuid.UUID  `gorm:"type:uuid" json:"assignedMemberId"`
	AssignedAt       *time.Time  `json:"assignedAt"`
	AssignedMember   *ShopMember `gorm:"foreignKey:AssignedMemberID;references:ID" json:"assignedMember,omitempty"`

	// THE FIX: One Order has Many Items
	Items []OrderItem `gorm:"foreignKey:OrderID;constraint:OnDelete:CASCADE" json:"items"`
}

// AfterFind makes a preloaded Client show this order's address, not the one from
// the customer's latest order. Runs after Preload. Empty StateCode = no snapshot.
func (o *Order) AfterFind(*gorm.DB) error {
	if o.StateCode != "" {
		o.Client.State, o.Client.StateCode = o.State, o.StateCode
		o.Client.City, o.Client.StopdeskPoint = o.City, o.StopdeskPoint
	}
	return nil
}

// 2. The Contents of the Box
type OrderItem struct {
	BaseModel
	OrderID uuid.UUID `gorm:"not null;index" json:"orderId"`

	ProductID uuid.UUID `gorm:"not null" json:"productId"`
	Product   Product   `gorm:"foreignKey:ProductID;references:ID" json:"product"` // Optional: to fetch product details easily

	/// 1. The Foreign Key Column (Stores the exact ID pointing to the flattened SKU row)
	ProductVariantCombinationID uuid.UUID `gorm:"type:uuid;not null;index" json:"productVariantCombinationId"`

	// 2. The Relationship Instance (Enables GORM's Preload engine to look up the data)
	ProductVariantCombination ProductVariantCombination `gorm:"foreignKey:ProductVariantCombinationID;references:ID;constraint:OnDelete:RESTRICT" json:"productVariantCombination"`

	Quantity uint    `gorm:"not null;default:1" json:"quantity"`
	Price    float64 `gorm:"not null" json:"price"` // Price of this specific variant at the time of purchase
}
