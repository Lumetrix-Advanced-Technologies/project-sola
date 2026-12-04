// Package courier is the courier integration kind (contract §8).
//
// Owned by module shield. Consumers must not edit; request changes from the owner.
// Live adapters (steadfast, pathao, redx) live in this package as one file per
// provider and call Register in init(). The simulator is the default in
// dev/test (OWLETLY_INTEGRATIONS_MODE=simulator) and is deterministic.
package courier

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
)

// Parcel statuses (normalised across couriers).
const (
	StatusPending          = "pending"           // booked, awaiting pickup
	StatusPickedUp         = "picked_up"         // courier collected the parcel
	StatusInTransit        = "in_transit"        // on the way / out for delivery
	StatusDelivered        = "delivered"         // COD collected
	StatusPartialDelivered = "partial_delivered" // some items returned
	StatusReturned         = "returned"          // refused at the door / undeliverable, back to merchant
	StatusCancelled        = "cancelled"         // cancelled before pickup
	StatusHold             = "hold"              // on hold at hub
)

// Return reasons (Tracking.Reason / StatusUpdate.Reason when Status = returned).
const (
	ReasonRefused       = "refused"       // customer refused at the door
	ReasonUndeliverable = "undeliverable" // unreachable, wrong address, ...
)

// Final reports whether a status is terminal.
func Final(status string) bool {
	switch status {
	case StatusDelivered, StatusPartialDelivered, StatusReturned, StatusCancelled:
		return true
	}
	return false
}

// ErrUnsupported is returned by adapters for operations the provider's API does
// not offer (e.g. RedX has no customer-history endpoint). Callers treat it as
// "no data", not as an outage.
var ErrUnsupported = errors.New("courier: operation not supported by this provider")

// ParcelRequest books a parcel. MerchantRef (usually the order number) makes the
// call idempotent: booking the same ref twice returns the same parcel.
type ParcelRequest struct {
	MerchantRef     string `json:"merchant_ref"`
	RecipientName   string `json:"recipient_name"`
	RecipientPhone  string `json:"recipient_phone"` // E.164
	Address         string `json:"address"`         // full single-line address
	Area            string `json:"area,omitempty"`
	District        string `json:"district,omitempty"`
	CODAmountMinor  int64  `json:"cod_amount_minor"` // 0 for prepaid
	Currency        string `json:"currency"`
	WeightGrams     int    `json:"weight_grams,omitempty"`
	ItemDescription string `json:"item_description,omitempty"`
	ItemQuantity    int    `json:"item_quantity,omitempty"`
	Note            string `json:"note,omitempty"`
}

// Parcel is a booked consignment.
type Parcel struct {
	Provider       string    `json:"provider"`
	MerchantRef    string    `json:"merchant_ref"`
	TrackingID     string    `json:"tracking_id"`
	ConsignmentID  string    `json:"consignment_id"`
	Status         string    `json:"status"`
	FeeMinor       int64     `json:"fee_minor"`        // delivery charge billed to the merchant
	ReturnFeeMinor int64     `json:"return_fee_minor"` // charged if the parcel comes back (0 = unknown until returned)
	Currency       string    `json:"currency"`
	CreatedAt      time.Time `json:"created_at"`
}

// TrackEvent is one status change.
type TrackEvent struct {
	Status string    `json:"status"`
	At     time.Time `json:"at"`
	Note   string    `json:"note,omitempty"`
}

// Tracking is the current state of a parcel.
type Tracking struct {
	TrackingID        string       `json:"tracking_id"`
	Status            string       `json:"status"`
	UpdatedAt         time.Time    `json:"updated_at"`
	Events            []TrackEvent `json:"events"`
	Reason            string       `json:"reason,omitempty"`              // ReasonRefused | ReasonUndeliverable when returned
	CODCollectedMinor int64        `json:"cod_collected_minor,omitempty"` // when delivered
	DeliveryFeeMinor  int64        `json:"delivery_fee_minor,omitempty"`  // as finally billed (0 = unknown)
	ReturnFeeMinor    int64        `json:"return_fee_minor,omitempty"`    // when returned (0 = unknown)
}

// History is a phone number's delivery record at one courier (fraud signal).
type History struct {
	Provider  string    `json:"provider"`
	Phone     string    `json:"phone"` // E.164 (never persisted cross-tenant; shield hashes it)
	Total     int       `json:"total"`
	Delivered int       `json:"delivered"`
	Returned  int       `json:"returned"` // refused / returned
	Cancelled int       `json:"cancelled"`
	FetchedAt time.Time `json:"fetched_at"`
}

// StatusUpdate is a parsed status webhook.
type StatusUpdate struct {
	TrackingID        string    `json:"tracking_id"`
	MerchantRef       string    `json:"merchant_ref"`
	Status            string    `json:"status"`
	At                time.Time `json:"at"`
	CODCollectedMinor int64     `json:"cod_collected_minor,omitempty"`
	Reason            string    `json:"reason,omitempty"`
	// Signed is true when the adapter verified a cryptographic signature (HMAC)
	// over the body. Unsigned (token-only or unauthenticated) updates that move
	// money or stock must be confirmed with Track before acting (D-057).
	Signed bool `json:"-"`
}

// Provider is implemented by every courier adapter.
type Provider interface {
	Name() string
	CreateParcel(ctx context.Context, req ParcelRequest) (Parcel, error)
	Track(ctx context.Context, trackingID string) (Tracking, error)
	// CancelParcel cancels a parcel before pickup (422 parcel_not_cancellable
	// afterwards; ErrUnsupported when the provider has no cancel API).
	CancelParcel(ctx context.Context, trackingID string) (Tracking, error)
	CustomerHistory(ctx context.Context, phoneE164 string) (History, error)
	// ParseStatusWebhook verifies and parses a status webhook body.
	ParseStatusWebhook(body []byte, h http.Header) (StatusUpdate, error)
}

// Factory builds an adapter.
type Factory func(cfg ikit.Config) (Provider, error)

var registry ikit.Registry[Factory]

// Register adds a live adapter factory (call from init in the adapter file).
func Register(name string, f Factory) { registry.Register(name, f) }

// Lookup finds an adapter factory.
func Lookup(name string) (Factory, bool) { return registry.Lookup(name) }

// Names lists registered adapters (the simulator included).
func Names() []string { return registry.Names() }

func init() {
	Register(ikit.SimulatorName, func(cfg ikit.Config) (Provider, error) { return NewSimulator(cfg), nil })
}
