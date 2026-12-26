// Owned by module play. Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/money"
)

// VoucherType is one of the voucher types below.
type VoucherType = string

// Voucher types.
const (
	VoucherPercentOff   VoucherType = "percent_off"   // Value = basis points (1000 = 10%)
	VoucherAmountOff    VoucherType = "amount_off"    // Value = minor units
	VoucherFreeDelivery VoucherType = "free_delivery" // waives the delivery charge
	VoucherGiftProduct  VoucherType = "gift_product"  // GiftProductID added at zero price
)

// Typed voucher failures; consumers map them to 422 problem codes.
var (
	ErrVoucherNotFound     = errors.New("voucher_not_found")
	ErrVoucherExpired      = errors.New("voucher_expired")
	ErrVoucherUsed         = errors.New("voucher_already_redeemed")
	ErrVoucherMinOrder     = errors.New("voucher_min_order_not_met")
	ErrVoucherWrongContact = errors.New("voucher_not_for_this_customer")
)

// VoucherCheck is what the caller knows about the order being priced.
type VoucherCheck struct {
	Code      string       `json:"code"`
	ContactID *uuid.UUID   `json:"contact_id,omitempty"`
	Subtotal  money.Amount `json:"subtotal"` // lines after line discounts, before delivery & tax
	Delivery  money.Amount `json:"delivery"` // delivery charge that would apply
}

// VoucherQuote is the discount the voucher grants for that order.
type VoucherQuote struct {
	Code          string       `json:"code"`
	Type          string       `json:"type"`
	Discount      money.Amount `json:"discount"`      // order-level discount (≤ subtotal)
	FreeDelivery  bool         `json:"free_delivery"` // caller zeroes the delivery charge
	GiftProductID *uuid.UUID   `json:"gift_product_id,omitempty"`
	ExpiresAt     time.Time    `json:"expires_at"`
	CampaignID    uuid.UUID    `json:"campaign_id"`
}

// Vouchers is provided by play. Sales resolves it lazily (play is not a sales
// dependency); when no provider is registered, sales rejects voucher codes.
type Vouchers interface {
	// Validate prices a voucher without consuming it.
	Validate(ctx context.Context, tenantID uuid.UUID, in VoucherCheck) (VoucherQuote, error)
	// Redeem consumes the voucher for orderID; idempotent for the same order.
	Redeem(ctx context.Context, tenantID uuid.UUID, code string, orderID uuid.UUID) error
	// Release frees a voucher redeemed by orderID (e.g. order cancelled before dispatch); idempotent.
	Release(ctx context.Context, tenantID uuid.UUID, code string, orderID uuid.UUID) error

	// Added by play (additive; fakes should embed Vouchers).

	// GetVoucher returns one voucher by id, including its code. Events never carry codes (they are bearer
	// secrets), so a consumer of play.voucher.issued (closer: deliver the code in chat) resolves it here.
	// ErrVoucherNotFound for an unknown id.
	GetVoucher(ctx context.Context, tenantID, voucherID uuid.UUID) (VoucherInfo, error)
	// ContactVouchers lists the contact's vouchers that can still be used (not redeemed, voided or expired),
	// soonest expiry first.
	ContactVouchers(ctx context.Context, tenantID, contactID uuid.UUID) ([]VoucherInfo, error)
	// IssueGameLink issues (or re-issues: the same live link is returned) a public play link for a contact, e.g.
	// to send a spin-the-wheel link in chat. The URL is the one the customer opens; it carries no PII.
	IssueGameLink(ctx context.Context, tenantID uuid.UUID, in GameLinkInput) (GameLink, error)
	// ActiveCampaigns lists the campaigns customers can play right now.
	ActiveCampaigns(ctx context.Context, tenantID uuid.UUID) ([]GameCampaign, error)
}

// Voucher statuses (VoucherInfo.Status).
const (
	VoucherStatusActive   = "active"
	VoucherStatusRedeemed = "redeemed"
	VoucherStatusExpired  = "expired"
	VoucherStatusVoided   = "voided"
)

// Game kinds (GameCampaign.Kind).
const (
	GameSpinWheel   = "spin_wheel"
	GameScratchCard = "scratch_card"
)

// VoucherInfo is a voucher as other modules see it.
type VoucherInfo struct {
	ID            uuid.UUID    `json:"id"`
	Code          string       `json:"code"`         // canonical, upper case, no separators
	DisplayCode   string       `json:"display_code"` // grouped for humans: "K7M2-9QXT"
	CampaignID    uuid.UUID    `json:"campaign_id"`
	ContactID     *uuid.UUID   `json:"contact_id,omitempty"` // nil = bearer voucher (anonymous play)
	Type          string       `json:"type"`                 // Voucher* constants
	Value         int64        `json:"value"`                // percent_off: basis points; amount_off: minor units
	MinOrder      money.Amount `json:"min_order"`
	GiftProductID *uuid.UUID   `json:"gift_product_id,omitempty"`
	ExpiresAt     time.Time    `json:"expires_at"`
	Status        string       `json:"status"` // VoucherStatus*
	OrderID       *uuid.UUID   `json:"order_id,omitempty"`
}

// GameLinkInput asks for a public play link.
type GameLinkInput struct {
	CampaignID uuid.UUID     `json:"campaign_id"`
	ContactID  *uuid.UUID    `json:"contact_id,omitempty"` // nil = shareable link (needs play setting allow_anonymous_play)
	TTL        time.Duration `json:"ttl"`                  // 0 = the play setting link_ttl_hours
}

// GameLink is an issued play link.
type GameLink struct {
	ID         uuid.UUID `json:"id"`
	CampaignID uuid.UUID `json:"campaign_id"`
	URL        string    `json:"url"`
	Token      string    `json:"token"`
	ExpiresAt  time.Time `json:"expires_at"`
}

// GameCampaign is a playable campaign.
type GameCampaign struct {
	ID     uuid.UUID  `json:"id"`
	Kind   string     `json:"kind"` // GameSpinWheel | GameScratchCard
	Name   string     `json:"name"`
	NameBN string     `json:"name_bn"`
	EndsAt *time.Time `json:"ends_at,omitempty"`
}
