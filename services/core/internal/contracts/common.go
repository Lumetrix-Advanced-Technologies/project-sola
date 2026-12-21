// Owned by Platform. Consumers must not edit; request changes from the owner.

// Package contracts holds the cross-module port interfaces and shared DTOs
// (contract §7). Modules never import each other; they call these
// interfaces, resolved at call time from Deps.Ports:
//
//	inv, err := ports.Get[contracts.Inventory](d.Ports)
//
// Each port file names its owning module; consumers must not edit it and
// request changes from the owner. This file (shared value types) is owned by
// Platform.
//
// Rules: every port method takes ctx and tenantID first; money is
// money.Amount (int64 minor units, never floats); quantities are qty.Qty;
// phones are E.164 (NormalizePhone). When a DTO is serialised to the HTTP API
// or an event payload, money fields follow the "<name>_minor" + "currency"
// convention of the owning module's API.
package contracts

import (
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// Channel is where an order or conversation came from.
type Channel string

// Channels.
const (
	ChannelMessenger  Channel = "messenger"
	ChannelInstagram  Channel = "instagram"
	ChannelWhatsApp   Channel = "whatsapp"
	ChannelLiveStream Channel = "live_stream"
	ChannelWeb        Channel = "web"
	ChannelPOS        Channel = "pos"
	ChannelManual     Channel = "manual"
	// ChannelMarketplace: an order placed on a connected store or marketplace (Shopify, Daraz, Amazon, ...) and
	// imported by owletly connect (ADR-0025 §2); OrderSource.Marketplace says which connection. Added 2026-12-04.
	ChannelMarketplace Channel = "marketplace"
)

// Channels lists every channel.
var Channels = []Channel{ChannelMessenger, ChannelInstagram, ChannelWhatsApp, ChannelLiveStream, ChannelWeb, ChannelPOS, ChannelManual,
	ChannelMarketplace}

// Valid reports whether c is a known channel.
func (c Channel) Valid() bool {
	for _, x := range Channels {
		if x == c {
			return true
		}
	}
	return false
}

// IsMessaging reports whether customers can be messaged on c.
func (c Channel) IsMessaging() bool {
	return c == ChannelMessenger || c == ChannelInstagram || c == ChannelWhatsApp
}

// OrderStatus is the sales order lifecycle state (contract §7, binding).
type OrderStatus string

// Order statuses.
const (
	StatusDraft               OrderStatus = "draft"
	StatusPendingVerification OrderStatus = "pending_verification"
	StatusVoiceConfirming     OrderStatus = "voice_confirming"
	StatusAdvanceRequired     OrderStatus = "advance_required"
	StatusReadyForDispatch    OrderStatus = "ready_for_dispatch"
	StatusDispatched          OrderStatus = "dispatched"
	StatusDelivered           OrderStatus = "delivered"
	StatusRefused             OrderStatus = "refused"
	StatusReturned            OrderStatus = "returned"
	StatusCancelled           OrderStatus = "cancelled"
)

// OrderStatuses lists every status in lifecycle order.
var OrderStatuses = []OrderStatus{StatusDraft, StatusPendingVerification, StatusVoiceConfirming, StatusAdvanceRequired,
	StatusReadyForDispatch, StatusDispatched, StatusDelivered, StatusRefused, StatusReturned, StatusCancelled}

// AllowedTransitions is the order state machine (contract §7):
//
//	draft → pending_verification → (voice_confirming | advance_required) → ready_for_dispatch
//	      → dispatched → delivered | refused | returned
//	cancelled from any pre-dispatch state; `confirmed` timestamp set on leaving draft.
//
// Clarifications folded in (ADR-0009 / decision D-044, kb/architecture/fraud-scoring.md §10):
//   - pending_verification → ready_for_dispatch: shield decision auto_approve
//     (the parenthesised verification step is skipped).
//   - voice_confirming → advance_required: voice confirmation exhausted with
//     voice_exhausted_action = advance_fee.
//
// Terminal: delivered, refused, returned, cancelled.
var AllowedTransitions = map[OrderStatus][]OrderStatus{
	StatusDraft:               {StatusPendingVerification, StatusCancelled},
	StatusPendingVerification: {StatusVoiceConfirming, StatusAdvanceRequired, StatusReadyForDispatch, StatusCancelled},
	StatusVoiceConfirming:     {StatusReadyForDispatch, StatusAdvanceRequired, StatusCancelled},
	StatusAdvanceRequired:     {StatusReadyForDispatch, StatusCancelled},
	StatusReadyForDispatch:    {StatusDispatched, StatusCancelled},
	StatusDispatched:          {StatusDelivered, StatusRefused, StatusReturned},
	StatusDelivered:           {},
	StatusRefused:             {},
	StatusReturned:            {},
	StatusCancelled:           {},
}

// Valid reports whether s is a known status.
func (s OrderStatus) Valid() bool { _, ok := AllowedTransitions[s]; return ok }

// Terminal reports whether no transition leaves s.
func (s OrderStatus) Terminal() bool { return s.Valid() && len(AllowedTransitions[s]) == 0 }

// PreDispatch reports whether s is before dispatch (cancellable).
func (s OrderStatus) PreDispatch() bool {
	switch s {
	case StatusDraft, StatusPendingVerification, StatusVoiceConfirming, StatusAdvanceRequired, StatusReadyForDispatch:
		return true
	}
	return false
}

// CanTransition reports whether from → to is allowed.
func CanTransition(from, to OrderStatus) bool {
	for _, t := range AllowedTransitions[from] {
		if t == to {
			return true
		}
	}
	return false
}

// ErrInvalidTransition is the sentinel for rejected transitions (409).
var ErrInvalidTransition = apperr.Conflict("invalid_transition", "order status transition not allowed")

// CheckTransition returns nil or ErrInvalidTransition with a helpful message.
func CheckTransition(from, to OrderStatus) error {
	if !to.Valid() {
		return apperr.Invalid("unknown status", apperr.Field("status", "invalid", fmt.Sprintf("unknown order status %q", to)))
	}
	if !CanTransition(from, to) {
		return ErrInvalidTransition.WithMessage("cannot move order from %s to %s", from, to)
	}
	return nil
}

// EventType returns the sales event emitted on entering s: "sales.order.<status>".
func (s OrderStatus) EventType() string { return "sales.order." + string(s) }

// Line is a priced line item shared by orders, invoices and quotes.
type Line struct {
	ProductID   uuid.UUID    `json:"product_id"`
	SKU         string       `json:"sku"`
	Name        string       `json:"name"`
	Qty         qty.Qty      `json:"qty"`
	UnitPrice   money.Amount `json:"unit_price"`
	Discount    money.Amount `json:"discount"`    // total discount on the line (not per unit)
	TaxRateBP   int64        `json:"tax_rate_bp"` // VAT in basis points: 1500 = 15%
	WarehouseID *uuid.UUID   `json:"warehouse_id,omitempty"`
}

// Subtotal returns UnitPrice × Qty − Discount (banker's rounding to the minor unit).
func (l Line) Subtotal() (money.Amount, error) {
	gross, err := l.UnitPrice.MulQty(l.Qty)
	if err != nil {
		return money.Amount{}, err
	}
	if l.Discount.Currency == "" && l.Discount.Minor == 0 {
		return gross, nil
	}
	return gross.Sub(l.Discount)
}

// Tax returns the VAT on the line subtotal (tax-exclusive pricing).
func (l Line) Tax() (money.Amount, error) {
	sub, err := l.Subtotal()
	if err != nil {
		return money.Amount{}, err
	}
	return sub.Percent(l.TaxRateBP)
}

// Address is a Bangladesh-first postal address. A Bangladeshi address uses Line1, Area, Upazila, District and Division;
// an address in any other country (the international address of the country packs, BUG-0490) uses Line1, Line2, City,
// Region and PostCode. Line2, City and Region are additive (2026-12-18): empty on every Bangladeshi address.
type Address struct {
	Line1    string `json:"line1"`              // house, road, building / street address
	Line2    string `json:"line2,omitempty"`    // international: apartment, suite, unit
	Area     string `json:"area,omitempty"`     // area / union / ward
	Upazila  string `json:"upazila,omitempty"`  // upazila / thana
	District string `json:"district,omitempty"` // one of the 64 districts
	Division string `json:"division,omitempty"`
	City     string `json:"city,omitempty"`   // international: city / suburb / town
	Region   string `json:"region,omitempty"` // international: state / province / region (AU: the state code, "NSW")
	PostCode string `json:"post_code,omitempty"`
	Country  string `json:"country,omitempty"` // ISO 3166-1 alpha-2, default "BD"
}

// IsBangladeshi reports whether the address is in Bangladesh (Country "BD", or none given: Bangladesh first).
func (a Address) IsBangladeshi() bool {
	c := strings.ToUpper(strings.TrimSpace(a.Country))
	return c == "" || c == "BD"
}

// IsZero reports an empty address.
func (a Address) IsZero() bool { return a == Address{} }

// String renders a single-line address (courier labels). A Bangladeshi address reads as before; an international one
// adds its second line, city and region (a non-Bangladeshi country is named last).
func (a Address) String() string {
	var parts []string
	fields := []string{a.Line1, a.Area, a.Upazila, a.District, a.PostCode}
	if !a.IsBangladeshi() {
		fields = []string{a.Line1, a.Line2, a.Area, a.City, a.Region, a.District, a.PostCode, strings.ToUpper(strings.TrimSpace(a.Country))}
	}
	for _, p := range fields {
		if p = strings.TrimSpace(p); p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, ", ")
}

// Validate requires Line1 and, in Bangladesh, District (the minimum couriers accept); an address in another country
// needs a city (a District given instead is accepted: an address typed before the international form existed).
func (a Address) Validate(field string) error {
	if field == "" {
		field = "address"
	}
	var fes []apperr.FieldError
	if strings.TrimSpace(a.Line1) == "" {
		fes = append(fes, apperr.Field(field+".line1", "required", "address line is required"))
	}
	switch {
	case a.IsBangladeshi():
		if strings.TrimSpace(a.District) == "" {
			fes = append(fes, apperr.Field(field+".district", "required", "district is required"))
		}
	case strings.TrimSpace(a.City) == "" && strings.TrimSpace(a.District) == "":
		fes = append(fes, apperr.Field(field+".city", "required", "city is required"))
	}
	if a.Country != "" && len(a.Country) != 2 {
		fes = append(fes, apperr.Field(field+".country", "invalid", "use an ISO 3166-1 alpha-2 code"))
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid address", fes...)
	}
	return nil
}

// ErrNotProvided is returned by optional port lookups in tests/tools.
var ErrNotProvided = errors.New("contracts: port not provided")
