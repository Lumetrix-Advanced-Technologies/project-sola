package play

import (
	"crypto/rand"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// ------------------------------------------------------------------------------------------------
// Vouchers
// ------------------------------------------------------------------------------------------------

// codeAlphabet has no 0, 1, I, L, O or U: nothing a customer can misread over the phone or in a chat.
const codeAlphabet = "23456789ABCDEFGHJKMNPQRSTVWXYZ"

// Voucher code length bounds (setting voucher_code_length).
const (
	minCodeLen = 6
	maxCodeLen = 16
)

// NormalizeCode upper-cases a typed code and drops separators and spaces ("k7m2-9qxt" → "K7M29QXT").
func NormalizeCode(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		switch {
		case r >= 'a' && r <= 'z':
			b.WriteRune(r - 'a' + 'A')
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ValidCodeShape reports whether a normalised code could have been generated (length and alphabet).
func ValidCodeShape(code string) bool {
	if len(code) < minCodeLen || len(code) > maxCodeLen {
		return false
	}
	for i := 0; i < len(code); i++ {
		if strings.IndexByte(codeAlphabet, code[i]) < 0 {
			return false
		}
	}
	return true
}

// FormatCode groups a code in fours for humans: "K7M29QXT" → "K7M2-9QXT".
func FormatCode(code string) string {
	var b strings.Builder
	for i := 0; i < len(code); i++ {
		if i > 0 && i%4 == 0 {
			b.WriteByte('-')
		}
		b.WriteByte(code[i])
	}
	return b.String()
}

// MaskCode hides all but the first two characters ("K7••••••") for read-only roles.
func MaskCode(code string) string {
	if len(code) <= 2 {
		return strings.Repeat("•", len(code))
	}
	return code[:2] + strings.Repeat("•", len(code)-2)
}

// GenerateCode returns n random characters from codeAlphabet (crypto/rand, no modulo bias).
func GenerateCode(n int) (string, error) {
	if n < minCodeLen || n > maxCodeLen {
		return "", fmt.Errorf("play: code length %d out of range", n)
	}
	const limit = 256 - 256%len(codeAlphabet) // reject bytes ≥ 240 (30 × 8)
	out := make([]byte, 0, n)
	buf := make([]byte, n*2)
	for len(out) < n {
		if _, err := rand.Read(buf); err != nil {
			return "", fmt.Errorf("play: random source: %w", err)
		}
		for _, v := range buf {
			if int(v) >= limit {
				continue
			}
			out = append(out, codeAlphabet[int(v)%len(codeAlphabet)])
			if len(out) == n {
				break
			}
		}
	}
	return string(out), nil
}

// Voucher is an issued prize.
type Voucher struct {
	ID               uuid.UUID             `json:"id"`
	Code             string                `json:"code"`
	DisplayCode      string                `json:"display_code"`
	ContactID        *uuid.UUID            `json:"contact_id,omitempty"`
	CampaignID       uuid.UUID             `json:"campaign_id"`
	PrizeID          *uuid.UUID            `json:"prize_id,omitempty"`
	PlayID           *uuid.UUID            `json:"play_id,omitempty"`
	Type             contracts.VoucherType `json:"type"`
	Value            int64                 `json:"value"`
	MinOrderMinor    int64                 `json:"min_order_minor"`
	MaxDiscountMinor *int64                `json:"max_discount_minor"`
	GiftProductID    *uuid.UUID            `json:"gift_product_id,omitempty"`
	Currency         string                `json:"currency"`
	IssuedAt         time.Time             `json:"issued_at"`
	ExpiresAt        time.Time             `json:"expires_at"`
	RedeemedAt       *time.Time            `json:"redeemed_at"`
	OrderID          *uuid.UUID            `json:"order_id,omitempty"`
	DiscountMinor    *int64                `json:"discount_minor"`
	ReleasedCount    int                   `json:"released_count"`
	VoidedAt         *time.Time            `json:"voided_at"`
	VoidReason       string                `json:"void_reason,omitempty"`
	Status           VoucherStatus         `json:"status"`
	CreatedAt        time.Time             `json:"created_at"`

	// PrizeLabel is joined for display (list endpoints).
	PrizeLabel string `json:"prize_label,omitempty"`
}

// StatusAt derives the voucher status. Voided beats redeemed beats expired.
func (v Voucher) StatusAt(now time.Time) string {
	switch {
	case v.VoidedAt != nil:
		return VoucherVoided
	case v.RedeemedAt != nil:
		return VoucherRedeemed
	case !now.Before(v.ExpiresAt):
		return VoucherExpired
	}
	return VoucherActive
}

// CheckUsable returns the typed contract error that stops the voucher being applied by contactID to an
// order of subtotal at now (nil = usable). Order of checks: voided, already redeemed, expired, wrong
// customer, minimum order.
func (v Voucher) CheckUsable(now time.Time, contactID *uuid.UUID, subtotal money.Amount) error {
	switch v.StatusAt(now) {
	case VoucherVoided:
		return contracts.ErrVoucherNotFound
	case VoucherRedeemed:
		return contracts.ErrVoucherUsed
	case VoucherExpired:
		return contracts.ErrVoucherExpired
	}
	if v.ContactID != nil && (contactID == nil || *contactID != *v.ContactID) {
		return contracts.ErrVoucherWrongContact
	}
	if v.MinOrderMinor > 0 && subtotal.Minor < v.MinOrderMinor {
		return contracts.ErrVoucherMinOrder
	}
	return nil
}

// Quote prices the voucher for an order subtotal (minor units of the voucher's currency; a caller whose
// order currency differs sees a quote in the voucher's currency and must reject it). The discount never
// exceeds the subtotal; free_delivery and gift_product carry no order-level discount (the caller waives
// the delivery charge / adds the gift).
func (v Voucher) Quote(subtotal money.Amount) (discount money.Amount, freeDelivery bool) {
	zero := money.Zero(v.Currency)
	sub := max(subtotal.Minor, 0)
	switch v.Type {
	case contracts.VoucherPercentOff:
		d, err := money.New(sub, v.Currency).Percent(v.Value)
		if err != nil || d.Minor <= 0 {
			return zero, false
		}
		if v.MaxDiscountMinor != nil && d.Minor > *v.MaxDiscountMinor {
			d.Minor = *v.MaxDiscountMinor
		}
		return money.New(min(d.Minor, sub), v.Currency), false
	case contracts.VoucherAmountOff:
		return money.New(max(min(v.Value, sub), 0), v.Currency), false
	case contracts.VoucherFreeDelivery:
		return zero, true
	}
	return zero, false
}

func (v Voucher) info(now time.Time) contracts.VoucherInfo {
	return contracts.VoucherInfo{ID: v.ID, Code: v.Code, DisplayCode: FormatCode(v.Code), CampaignID: v.CampaignID,
		ContactID: v.ContactID, Type: v.Type, Value: v.Value, MinOrder: money.New(v.MinOrderMinor, v.Currency),
		GiftProductID: v.GiftProductID, ExpiresAt: v.ExpiresAt, Status: v.StatusAt(now), OrderID: v.OrderID}
}
