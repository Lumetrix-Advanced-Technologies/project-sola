// Owned by module checkout. Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/money"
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
	Qty       qty.Qty   `json:"qty"`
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
