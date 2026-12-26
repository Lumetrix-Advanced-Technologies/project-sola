// Owned by module connect. Consumers must not edit; request changes from the owner.

package contracts

import (
	"time"

	"github.com/google/uuid"
)

// owletly connect (ADR-0025): connections to the stores, marketplaces and catalogs a business sells on. The
// module emits the events below (payloads: kb/architecture/event-catalog.md and modules/connect.md §6). Tokens and
// buyer PII never appear in any of them.
//
// contracts.Connect (ListConnections, ListingsForProduct) was REMOVED on 2026-12-05: no other module ever called it.
// owlKEEPER's agent quotes owletly's own stock and price whatever channel the buyer uses (one stock pool) and sends
// buyers to owletly's checkout, so "where else is this listed" is not a fact it should offer (it would send a chat
// buyer to a marketplace that charges the shop a commission, and connect holds only the channels' listing ids, not
// buyer-facing URLs). Where a product is listed stays available to the owner (Apps & channels, the product editor's
// Channels tab) and to the owner's own assistant (MCP tool list_product_listings), both inside connect. A future
// caller asks the connect owner for a port shaped to its need.

// Event types published by connect.
const (
	EventConnectConnected    = "connect.connection.connected"    // ConnectionEvent
	EventConnectDisconnected = "connect.connection.disconnected" // ConnectionEvent
	EventConnectPaused       = "connect.connection.paused"       // ConnectionEvent (owner pause, ops kill switch)
	EventConnectResumed      = "connect.connection.resumed"      // ConnectionEvent
	EventConnectErrored      = "connect.connection.errored"      // ConnectionEvent (reconnect needed / too many failures)
	EventConnectOrderImport  = "connect.order.imported"          // OrderImportedEvent
	EventConnectListingLink  = "connect.listing.linked"          // ListingEvent
	EventConnectListingPause = "connect.listing.paused"          // ListingEvent (oversell guard or owner)
	EventConnectListingResum = "connect.listing.resumed"         // ListingEvent
	EventConnectOversell     = "connect.oversell.detected"       // OversellEvent
	EventConnectSyncFailed   = "connect.sync.failed"             // SyncFailedEvent
	EventConnectPayout       = "connect.payout.recorded"         // PayoutRecordedEvent
	// Added 2026-12-04 (run 2, additive).
	EventConnectPayoutReversed = "connect.payout.reversed"        // PayoutRecordedEvent (the reversed posting; JournalEntryID = the reversal)
	EventConnectPushFailed     = "connect.listing.push_failed"    // ListingEvent (the channel refused the stock push for good: that listing is paused alone)
	EventConnectPrivacy        = "connect.privacy.completed"      // PrivacyEvent
	EventConnectSourcing       = "connect.sourcing.order_updated" // SourcingOrderEvent
	EventConnectShipmentReady  = "connect.order.ready_to_ship"    // ReadyToShipEvent (channel logistics allocated carrier + tracking)
	// Added 2026-12-25 by connect for pilot (public beta, track C4; additive): the autopilot's rule publish_approved_draft.
	EventConnectListingDraftApproved = "connect.listing_draft.approved" // ListingDraftEvent (a person approved an AI listing draft)
)

// ListingDraftEvent is the payload of connect.listing_draft.approved: ids and the draft's language only (never its
// text). Added 2026-12-25 (public beta, track C4).
type ListingDraftEvent struct {
	DraftID      uuid.UUID `json:"draft_id"`
	ConnectionID uuid.UUID `json:"connection_id"`
	Platform     string    `json:"platform"`
	ProductID    uuid.UUID `json:"product_id"`
	Language     string    `json:"language"`
}

// PrivacyEvent is the payload of connect.privacy.completed (ids and counts only; never contact details).
type PrivacyEvent struct {
	RequestID      uuid.UUID `json:"request_id"`
	ConnectionID   uuid.UUID `json:"connection_id"`
	Platform       string    `json:"platform"`
	Kind           string    `json:"kind"` // customer_redact | shop_redact | customer_data_request | disconnect_erasure
	OrdersRedacted int       `json:"orders_redacted"`
	ContactsErased int       `json:"contacts_erased"`
	ContactsKept   int       `json:"contacts_kept"`
}

// SourcingOrderEvent is the payload of connect.sourcing.order_updated (a dropship order with a supplier).
type SourcingOrderEvent struct {
	SourcingOrderID uuid.UUID `json:"sourcing_order_id"`
	ConnectionID    uuid.UUID `json:"connection_id"`
	Platform        string    `json:"platform"`
	OrderID         uuid.UUID `json:"order_id"` // the owletly order it fulfils
	Status          string    `json:"status"`   // draft | confirmed | placed | paid | shipped | delivered | cancelled | failed
	ExternalOrderID string    `json:"external_order_id,omitempty"`
	Carrier         string    `json:"carrier,omitempty"`
	TrackingNumber  string    `json:"tracking_number,omitempty"`
}

// ReadyToShipEvent is the payload of connect.order.ready_to_ship: the owner packed a channel-fulfilled order and the
// channel's logistics allocated the carrier, tracking number and label.
type ReadyToShipEvent struct {
	ConnectionID    uuid.UUID `json:"connection_id"`
	Platform        string    `json:"platform"`
	OrderID         uuid.UUID `json:"order_id"`
	ExternalOrderID string    `json:"external_order_id"`
	Carrier         string    `json:"carrier,omitempty"`
	TrackingNumber  string    `json:"tracking_number,omitempty"`
	LabelRef        string    `json:"label_ref,omitempty"`
}

// ConnectionEvent is the payload of connect.connection.*.
type ConnectionEvent struct {
	ConnectionID uuid.UUID `json:"connection_id"`
	Platform     string    `json:"platform"`
	Mode         string    `json:"mode"` // simulator | live
	Status       string    `json:"status"`
	DisplayName  string    `json:"display_name"`
	Reason       string    `json:"reason,omitempty"`
	OccurredAt   time.Time `json:"occurred_at"`
}

// OrderImportedEvent is the payload of connect.order.imported.
type OrderImportedEvent struct {
	ConnectionID       uuid.UUID   `json:"connection_id"`
	Platform           string      `json:"platform"`
	OrderID            uuid.UUID   `json:"order_id"`
	OrderNumber        string      `json:"order_number"`
	ExternalOrderID    string      `json:"external_order_id"`
	ExternalNumber     string      `json:"external_number,omitempty"`
	TotalMinor         int64       `json:"total_minor"`
	Currency           string      `json:"currency"`
	PlatformCollected  bool        `json:"platform_collected"`
	FulfilledByChannel bool        `json:"fulfilled_by_channel"`
	Oversold           []uuid.UUID `json:"oversold,omitempty"`
}

// ListingEvent is the payload of connect.listing.*.
type ListingEvent struct {
	LinkID            uuid.UUID  `json:"link_id"`
	ConnectionID      uuid.UUID  `json:"connection_id"`
	Platform          string     `json:"platform"`
	ProductID         *uuid.UUID `json:"product_id,omitempty"`
	ExternalListingID string     `json:"external_listing_id"`
	ExternalVariantID string     `json:"external_variant_id"`
	Reason            string     `json:"reason,omitempty"`
}

// OversellEvent is the payload of connect.oversell.detected (the owner is alerted; listings paused everywhere when
// auto_pause_on_oversell is on).
type OversellEvent struct {
	AlertID      uuid.UUID  `json:"alert_id"`
	ProductID    uuid.UUID  `json:"product_id"`
	ConnectionID *uuid.UUID `json:"connection_id,omitempty"`
	OrderID      *uuid.UUID `json:"order_id,omitempty"`
	Source       string     `json:"source"` // import | push
	LinksPaused  int        `json:"links_paused"`
	Detail       string     `json:"detail"`
}

// SyncFailedEvent is the payload of connect.sync.failed.
type SyncFailedEvent struct {
	ConnectionID uuid.UUID `json:"connection_id"`
	Platform     string    `json:"platform"`
	Kind         string    `json:"kind"` // orders_pull | inventory_push | catalog_pull | catalog_push | payouts_pull | webhook | fulfillment_push | token_refresh
	ErrorCode    string    `json:"error_code"`
	Failures     int       `json:"consecutive_failures"`
}

// PayoutRecordedEvent is the payload of connect.payout.recorded (posted to books through the clearing account).
type PayoutRecordedEvent struct {
	ConnectionID     uuid.UUID  `json:"connection_id"`
	Platform         string     `json:"platform"`
	ExternalPayoutID string     `json:"external_payout_id"`
	Currency         string     `json:"currency"`
	GrossMinor       int64      `json:"gross_minor"`
	FeesMinor        int64      `json:"fees_minor"`
	ShippingMinor    int64      `json:"shipping_minor"`
	RefundsMinor     int64      `json:"refunds_minor"`
	NetMinor         int64      `json:"net_minor"`
	JournalEntryID   *uuid.UUID `json:"journal_entry_id,omitempty"`
}
