package connect

import (
	"encoding/json"
	"sort"
)

// The outbound webhook event catalog: the event types an owner can subscribe an endpoint to. Only events that exist in
// kb/architecture/event-catalog.md are listed, and each one has an explicit field allowlist: the delivered payload
// is a PROJECTION of the domain event (ids, statuses, amounts, timestamps), never names, phones, emails, addresses,
// phone HMACs or free text written by staff or customers. A field added to a domain event later is not delivered
// until it is added here (and documented in kb/architecture/open-platform.md §3).

// webhookEventSpec is one subscribable event type.
type webhookEventSpec struct {
	Type        string   `json:"type"`
	Group       string   `json:"group"` // orders | returns | stock | payments | connect | inbox
	Description string   `json:"description"`
	Fields      []string `json:"fields"`                // top-level payload keys delivered
	LineFields  []string `json:"line_fields,omitempty"` // keys kept per element of "lines" (nil = lines dropped)
}

var (
	orderFields = []string{"order_id", "number", "status", "from_status", "to_status", "channel", "contact_id", "currency",
		"subtotal_minor", "discount_minor", "tax_minor", "delivery_charge_minor", "total_minor", "paid_minor", "due_minor",
		"advance_paid_minor", "payment_method", "courier", "tracking_id", "confirmed_at", "created_at", "dispatched_at",
		"delivered_at", "cod_collected_minor", "refused_at", "returned_at", "cancelled_at", "version", "order_version",
		"changed", "total_before_minor", "total_after_minor", "lines_truncated"}
	orderLineFields  = []string{"line_id", "product_id", "variant_id", "sku", "qty", "unit_price_minor", "discount_minor", "tax_minor", "line_total_minor"}
	returnFields     = []string{"return_id", "number", "order_id", "order_number", "state", "origin", "restock", "currency", "refund_minor", "contact_id", "occurred_at"}
	returnLineFields = []string{"order_line_id", "product_id", "sku", "qty", "warehouse_id", "refund_minor"}
	paymentFields    = []string{"attempt_id", "number", "purpose", "ref_type", "ref_id", "provider", "mode", "status", "amount",
		"amount_captured", "amount_refunded", "fee", "net", "failure_code", "late_capture"}
	connectionFields = []string{"connection_id", "platform", "mode", "status", "display_name", "reason", "occurred_at"}
	listingFields    = []string{"link_id", "connection_id", "platform", "product_id", "external_listing_id", "external_variant_id", "reason"}
	payoutFields     = []string{"connection_id", "platform", "external_payout_id", "currency", "gross_minor", "fees_minor",
		"shipping_minor", "refunds_minor", "net_minor"}
	productFields = []string{"product_id", "sku", "changed_fields", "parent_id", "type", "active"}
)

func orderEvent(status, desc string) webhookEventSpec {
	return webhookEventSpec{Type: "sales.order." + status, Group: "orders", Description: desc, Fields: orderFields, LineFields: orderLineFields}
}

var webhookCatalog = []webhookEventSpec{
	orderEvent("created", "An order was created (draft)."),
	orderEvent("pending_verification", "The customer confirmed the order; stock is reserved and verification starts."),
	orderEvent("ready_for_dispatch", "The order passed verification and can be shipped."),
	orderEvent("dispatched", "The parcel was handed to the courier (courier, tracking_id)."),
	orderEvent("delivered", "The courier confirmed delivery."),
	orderEvent("refused", "The customer refused the parcel at the door."),
	orderEvent("returned", "The parcel came back to the shop."),
	orderEvent("cancelled", "The order was cancelled before dispatch."),
	orderEvent("amended", "An order was edited before dispatch (changed, total_before_minor, total_after_minor)."),
	orderEvent("tracking_attached", "A courier tracking number was attached to the order."),
	{Type: "sales.return.requested", Group: "returns", Description: "A customer return was requested.", Fields: returnFields, LineFields: returnLineFields},
	{Type: "sales.return.received", Group: "returns", Description: "A returned parcel was received back.", Fields: returnFields, LineFields: returnLineFields},
	{Type: "sales.return.refunded", Group: "returns", Description: "A return was refunded.", Fields: returnFields, LineFields: returnLineFields},
	{Type: "stock.product.created", Group: "stock", Description: "A product was created.", Fields: productFields},
	{Type: "stock.product.updated", Group: "stock", Description: "A product changed (changed_fields).", Fields: productFields},
	{Type: "stock.product.archived", Group: "stock", Description: "A product was archived.", Fields: productFields},
	{Type: "stock.reorder.triggered", Group: "stock", Description: "On-hand stock fell to the reorder point (low stock).",
		Fields: []string{"product_id", "sku", "warehouse_id", "on_hand", "reserved", "available", "incoming", "reorder_point", "suggested_qty", "source", "purchase_order_id"}},
	{Type: "stock.move.completed", Group: "stock", Description: "Stock moved (receipt, outgoing, return, adjustment, transfer, write-off).",
		Fields:     []string{"move_id", "move_ids", "operation_id", "kind", "order_id", "warehouse_id", "warehouse_ids", "direction", "done_at"},
		LineFields: []string{"product_id", "variant_id", "qty"}},
	{Type: "stock.purchase_order.received", Group: "stock", Description: "A purchase order was received into stock.",
		Fields:     []string{"po_id", "number", "supplier_id", "warehouse_id", "total_minor", "currency", "received_at", "fully_received"},
		LineFields: []string{"product_id", "sku", "qty"}},
	{Type: "payments.payment.captured", Group: "payments", Description: "An online payment was captured (amounts are {minor, currency}).", Fields: paymentFields},
	{Type: "payments.payment.failed", Group: "payments", Description: "An online payment attempt failed.", Fields: paymentFields},
	{Type: "payments.payment.refunded", Group: "payments", Description: "An online payment was (partly) refunded; amounts are cumulative.", Fields: paymentFields},
	{Type: "payments.settlement.recorded", Group: "payments", Description: "A payment provider payout was recorded.",
		Fields: []string{"settlement_id", "provider", "provider_settlement_id", "status", "gross", "fees", "net", "arrival_date"}},
	{Type: "payments.dispute.opened", Group: "payments", Description: "A chargeback was opened.",
		Fields: []string{"dispute_id", "attempt_id", "purpose", "ref_type", "ref_id", "provider", "status", "outcome", "amount"}},
	{Type: "connect.connection.connected", Group: "connect", Description: "A store or marketplace was connected.", Fields: connectionFields},
	{Type: "connect.connection.disconnected", Group: "connect", Description: "A connection was disconnected.", Fields: connectionFields},
	{Type: "connect.connection.errored", Group: "connect", Description: "A connection needs attention (reconnect, repeated failures).", Fields: connectionFields},
	{Type: "connect.order.imported", Group: "connect", Description: "A channel order (Shopify, Daraz, Amazon...) became an Owletly order.",
		Fields: []string{"connection_id", "platform", "order_id", "order_number", "external_order_id", "external_number", "total_minor",
			"currency", "platform_collected", "fulfilled_by_channel", "oversold"}},
	{Type: "connect.listing.paused", Group: "connect", Description: "A channel listing was paused (oversell guard, push failure, owner).", Fields: listingFields},
	{Type: "connect.listing.resumed", Group: "connect", Description: "A channel listing was resumed.", Fields: listingFields},
	{Type: "connect.listing.push_failed", Group: "connect", Description: "A channel refused a stock push; that listing alone is paused.", Fields: listingFields},
	{Type: "connect.oversell.detected", Group: "connect", Description: "A channel order could not be reserved: the product is paused on every channel.",
		Fields: []string{"alert_id", "product_id", "connection_id", "order_id", "source", "links_paused"}},
	{Type: "connect.sync.failed", Group: "connect", Description: "A sync with a channel failed.",
		Fields: []string{"connection_id", "platform", "kind", "error_code", "consecutive_failures"}},
	{Type: "connect.payout.recorded", Group: "connect", Description: "A channel payout was posted to books.", Fields: payoutFields},
	{Type: "connect.payout.reversed", Group: "connect", Description: "A posted channel payout was reversed (changed or failed).", Fields: payoutFields},
	{Type: "connect.order.ready_to_ship", Group: "connect", Description: "A channel-fulfilled order was packed; the channel allocated carrier and tracking.",
		Fields: []string{"connection_id", "platform", "order_id", "external_order_id", "carrier", "tracking_number"}},
	{Type: "connect.sourcing.order_updated", Group: "connect", Description: "A supplier (dropship) order changed status.",
		Fields: []string{"sourcing_order_id", "connection_id", "platform", "order_id", "status", "external_order_id", "carrier", "tracking_number"}},
	{Type: EventWebhookEndpointDisabled, Group: "connect", Description: "One of your webhook endpoints was disabled after failing for too long.",
		Fields: []string{"endpoint_id", "reason", "consecutive_failures", "failing_since"}},
	{Type: "closer.conversation.started", Group: "inbox", Description: "A new inbox conversation started (Messenger, Instagram, WhatsApp).",
		Fields: []string{"conversation_id", "contact_id", "channel", "source", "ad_id", "campaign_id"}},
	{Type: "closer.conversation.handed_off", Group: "inbox", Description: "The AI agent handed a conversation to a person (it awaits a reply).",
		Fields: []string{"conversation_id", "contact_id", "channel", "reason", "assigned_user_id"}},
	{Type: "closer.conversation.closed", Group: "inbox", Description: "A conversation ended (outcome, order_id).",
		Fields: []string{"conversation_id", "contact_id", "channel", "outcome", "order_id"}},
}

var webhookSpecByType = func() map[string]webhookEventSpec {
	m := make(map[string]webhookEventSpec, len(webhookCatalog))
	for _, s := range webhookCatalog {
		m[s.Type] = s
	}
	return m
}()

// webhookEventTypes lists every subscribable type (sorted).
func webhookEventTypes() []string {
	out := make([]string, 0, len(webhookCatalog))
	for _, s := range webhookCatalog {
		out = append(out, s.Type)
	}
	sort.Strings(out)
	return out
}

// projectWebhookPayload returns the delivered "data" of a domain event: the allowlisted fields only. skip is true for
// events owners must not receive (test conversations and links from the "Try the agent" sandbox).
func projectWebhookPayload(typ string, data json.RawMessage) (out map[string]any, skip bool, ok bool) {
	spec, known := webhookSpecByType[typ]
	if !known {
		return nil, false, false
	}
	var in map[string]any
	if len(data) > 0 {
		if err := json.Unmarshal(data, &in); err != nil {
			return nil, false, false
		}
	}
	if sb, _ := in["sandbox"].(bool); sb {
		return nil, true, true
	}
	out = map[string]any{}
	for _, f := range spec.Fields {
		if v, has := in[f]; has && v != nil {
			out[f] = v
		}
	}
	if spec.LineFields != nil {
		if lines, isArr := in["lines"].([]any); isArr {
			kept := make([]any, 0, len(lines))
			for _, l := range lines {
				lm, isObj := l.(map[string]any)
				if !isObj {
					continue
				}
				pl := map[string]any{}
				for _, f := range spec.LineFields {
					if v, has := lm[f]; has && v != nil {
						pl[f] = v
					}
				}
				kept = append(kept, pl)
			}
			out["lines"] = kept
		}
	}
	return out, false, true
}
