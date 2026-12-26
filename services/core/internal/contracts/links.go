// Owned by module checkout. Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// Link purposes.
const (
	LinkCheckout     = "checkout"      // cart → order (closer)
	LinkLiveCheckout = "live_checkout" // live-stream private checkout with a timed stock lock
	LinkAdvanceFee   = "advance_fee"   // pay the advance delivery fee (shield)
	LinkOrderStatus  = "order_status"  // read-only order tracking page
)

// CartLine is a product offered on a checkout link.
type CartLine struct {
	ProductID uuid.UUID `json:"product_id"`
	Qty       qty.Qty   `json:"qty" ts:"string | number"`
	Variant   string    `json:"variant,omitempty"` // e.g. "M / red"
}

// LinkInput describes a signed, expiring public link (contract §13).
type LinkInput struct {
	Purpose        string        `json:"purpose"`
	OrderID        *uuid.UUID    `json:"order_id,omitempty"` // advance_fee / order_status
	ContactID      *uuid.UUID    `json:"contact_id,omitempty"`
	Channel        Channel       `json:"channel,omitempty"`
	ConversationID string        `json:"conversation_id,omitempty"`
	LiveSessionID  *uuid.UUID    `json:"live_session_id,omitempty"`
	ReservationRef string        `json:"reservation_ref,omitempty"` // stock lock tied to the link
	Cart           []CartLine    `json:"cart,omitempty"`
	Amount         *money.Amount `json:"amount,omitempty"` // advance fee to collect
	TTL            time.Duration `json:"ttl"`              // 0 = checkout default setting
	// Sandbox marks a test link (closer's "Try the agent" sandbox; added 2026-12-01): checkout keeps it out of
	// its stats by default and flags it on the link and its events so funnels can ignore it.
	Sandbox bool `json:"sandbox,omitempty"`
}

// LinkInfo is a verified link as another module's public handler sees it
// (Links.ResolveLink). It never carries the token itself.
type LinkInfo struct {
	ID             uuid.UUID     `json:"id"` // the link's jti (events: checkout.link.* "jti")
	TenantID       uuid.UUID     `json:"tenant_id"`
	Purpose        string        `json:"purpose"` // LinkCheckout | LinkLiveCheckout | LinkAdvanceFee | LinkOrderStatus
	OrderID        *uuid.UUID    `json:"order_id,omitempty"`
	ContactID      *uuid.UUID    `json:"contact_id,omitempty"`
	Channel        Channel       `json:"channel,omitempty"`
	ConversationID string        `json:"conversation_id,omitempty"`
	LiveSessionID  *uuid.UUID    `json:"live_session_id,omitempty"`
	ReservationRef string        `json:"reservation_ref,omitempty"`
	Cart           []CartLine    `json:"cart,omitempty"`
	Amount         *money.Amount `json:"amount,omitempty"` // advance fee to collect
	ExpiresAt      time.Time     `json:"expires_at"`
	OpenedAt       *time.Time    `json:"opened_at,omitempty"`
	SubmittedAt    *time.Time    `json:"submitted_at,omitempty"`
}

// LinkRef selects links by what they point at (at least one field is required).
type LinkRef struct {
	OrderID        *uuid.UUID `json:"order_id,omitempty"`
	ReservationRef string     `json:"reservation_ref,omitempty"`
	Purpose        string     `json:"purpose,omitempty"` // optional narrowing
}

// Links is provided by checkout.
type Links interface {
	// IssueOrderLink returns the public URL (OWLETLY_PUBLIC_BASE_URL/...) and its opaque token.
	IssueOrderLink(ctx context.Context, tenantID uuid.UUID, in LinkInput) (url string, token string, err error)

	// Added by checkout (additive; fakes should embed Links).

	// ResolveLink verifies a token (signature, expiry, revocation, tenant enablement) and returns the link.
	// It is the one port method without a tenantID argument: the tenant is carried (opaquely) by the token,
	// which is how a public handler in another module (e.g. shield's advance-fee payment page) learns it.
	// Any invalid, expired or revoked token is a not-found-kind error (codes link_not_found, link_expired,
	// link_revoked) so callers can return it as-is (404).
	ResolveLink(ctx context.Context, token string) (LinkInfo, error)
	// RevokeLink invalidates one link (idempotent; unknown ids are a no-op).
	RevokeLink(ctx context.Context, tenantID, linkID uuid.UUID, reason string) error
	// RevokeLinksFor invalidates every still-active link pointing at ref (an order and/or a stock reservation,
	// optionally narrowed by purpose) and returns how many were revoked. Used when what the link sells is gone
	// (live lock expired, order cancelled).
	RevokeLinksFor(ctx context.Context, tenantID uuid.UUID, ref LinkRef, reason string) (int, error)
}

// PublicMerchant is the seller as every shopper page presents it (D-587: the business owner is the seller): the
// header of a checkout link, a try-on page and a game page alike, so one shop shows one name, one colour and one
// footer choice wherever its shoppers land (BUG-0625).
type PublicMerchant struct {
	Name      string `json:"name"`
	Initials  string `json:"initials"`
	LogoColor string `json:"logo_color"` // the shop's colour, #RRGGBB; "" = a neutral page, never owletly's colours
	// ShowPoweredBy: render the small "Powered by owletly" footer (checkout setting show_powered_by, default on; only
	// a paid plan can turn it off, B-08).
	ShowPoweredBy bool `json:"show_powered_by" ts:"?"`
}

// MerchantBrand is an optional extension of the Links port (checkout, BUG-0625), asserted at call time (fakes of
// Links need not implement it): the seller header checkout shows on its own pages, for the other shopper pages
// (try, play). A consumer without it (or on an error) falls back to FallbackMerchant.
type MerchantBrand interface {
	PublicMerchant(ctx context.Context, tenantID uuid.UUID) (PublicMerchant, error)
}

// ShopSite is an optional extension of the Links port (checkout, BUG-0600), asserted at call time like MerchantBrand:
// the shop's own content on its shopper pages, for the advance-fee page shield serves on checkout's links. A consumer
// without it applies neither rule (fakes of Links need not implement it).
type ShopSite interface {
	// CardSiteReady reports whether the shop's pages carry everything SSLCommerz's website review lists (its details,
	// registration number and published terms, refund, privacy and delivery policies): the Bangladesh card
	// contingency's SSLCommerz card is offered only then. False when it cannot be read.
	CardSiteReady(ctx context.Context, tenantID uuid.UUID) bool
	// AdvanceConsent reports whether the payer of an order's advance fee must first agree to the shop's published
	// terms, refund and privacy policies (required: the shop published any of them), and whether it did, to the
	// versions published now (given: recorded through POST /public/v1/checkout/links/{token}/consent).
	AdvanceConsent(ctx context.Context, tenantID, orderID uuid.UUID) (required, given bool, err error)
}

// FallbackMerchant is the seller header when checkout cannot say: the workspace's name and the "Powered by owletly"
// footer shown, because only a paid plan's explicit choice may hide it (B-08), never a missing answer.
func FallbackMerchant(name string) PublicMerchant {
	name = strings.TrimSpace(name)
	return PublicMerchant{Name: name, Initials: MerchantInitials(name), ShowPoweredBy: true}
}

// MerchantOf is the seller header of a public page another module serves: checkout's (MerchantBrand), so the page
// shows the same shop and the same "Powered by owletly" choice as the checkout its order button leads to; without
// checkout, or when it fails (warn is told why), FallbackMerchant with the workspace's name.
func MerchantOf(ctx context.Context, reg *ports.Registry, tenantID uuid.UUID, warn func(error)) PublicMerchant {
	if lp, err := ports.Get[Links](reg); err == nil {
		if mb, ok := lp.(MerchantBrand); ok {
			m, err := mb.PublicMerchant(ctx, tenantID)
			if err == nil {
				return m
			}
			warn(err)
		}
	}
	name := ""
	if ws, err := ports.Get[Workspace](reg); err == nil {
		if p, err := ws.Profile(ctx, tenantID); err == nil {
			name = p.Name
		}
	}
	return FallbackMerchant(name)
}

// MerchantInitials are the avatar letters of a seller: the first letter of each of the first two words, upper-cased
// ("Dhaka Threads" → "DT").
func MerchantInitials(name string) string {
	var out []rune
	for _, w := range strings.Fields(name) {
		for _, r := range w {
			if unicode.IsLetter(r) {
				out = append(out, unicode.ToUpper(r))
				break
			}
		}
		if len(out) == 2 {
			break
		}
	}
	return string(out)
}
