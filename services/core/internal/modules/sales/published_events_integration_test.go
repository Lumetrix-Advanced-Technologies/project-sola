package sales_test

import (
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// rowsOfType keeps the outbox rows of one event type.
func rowsOfType(rows []testkit.OutboxEvent, typ string) []testkit.OutboxEvent {
	var out []testkit.OutboxEvent
	for _, r := range rows {
		if r.Type == typ {
			out = append(out, r)
		}
	}
	return out
}

// TestTrackingAttachedAndReturnRejectedArePublished (BUG-0424, D-054): attaching a courier tracking id publishes
// sales.order.tracking_attached (the order event payload with courier and tracking_id; the same pair again publishes
// nothing), and rejecting a requested return publishes sales.return.rejected with the return payload of
// event-catalog.md §3.5.
func TestTrackingAttachedAndReturnRejectedArePublished(t *testing.T) {
	h := setup(t)
	h.setSettings(t, map[string]any{"verification_mode": "auto_approve"})
	o := h.create(t, submitted(orderBody(ln(h.panjabi.ID, "1"))))
	attach := func(tracking string) {
		t.Helper()
		testkit.Status(t, h.do(t, "POST", "/orders/"+o.ID.String()+"/tracking", "sales",
			map[string]any{"courier": "steadfast", "tracking_id": tracking}), 200)
	}
	attach("SF-424-1")
	evs := rowsOfType(h.events(t, o.ID.String()), sales.EventOrderTrackingAttach)
	if len(evs) != 1 {
		t.Fatalf("%d tracking_attached events", len(evs))
	}
	if d := evs[0].Data; d["order_id"] != o.ID.String() || d["number"] != o.Number || d["courier"] != "steadfast" || d["tracking_id"] != "SF-424-1" ||
		d["status"] != string(contracts.StatusReadyForDispatch) {
		t.Fatalf("tracking_attached: %v", d)
	}
	attach("SF-424-1") // unchanged: nothing to announce
	attach("SF-424-2") // the courier re-booked the parcel
	evs = rowsOfType(h.events(t, o.ID.String()), sales.EventOrderTrackingAttach)
	if len(evs) != 2 || evs[1].Data["tracking_id"] != "SF-424-2" {
		t.Fatalf("tracking_attached after a re-booking: %v", evs)
	}

	testkit.Status(t, h.transition(t, o.ID, contracts.StatusDispatched, nil), 200)
	testkit.Status(t, h.transition(t, o.ID, contracts.StatusDelivered, nil), 200)
	line := o.Lines[0]
	rec := h.do(t, "POST", "/returns", "sales", map[string]any{"order_id": o.ID, "reason": "too big",
		"lines": []any{map[string]any{"order_line_id": line.ID, "qty": "1"}}, "refund_minor": 100000})
	ret := testkit.StatusJSON[sales.Return](t, rec, 201)
	testkit.Status(t, h.do(t, "POST", "/returns/"+ret.ID.String()+"/reject", "sales", map[string]any{"reason": "worn"}), 200)
	testkit.Status(t, h.do(t, "POST", "/returns/"+ret.ID.String()+"/reject", "sales", map[string]any{"reason": "worn"}), 200) // idempotent
	rej := rowsOfType(h.events(t, ret.ID.String()), sales.EventReturnRejected)
	if len(rej) != 1 {
		t.Fatalf("%d return.rejected events", len(rej))
	}
	d := rej[0].Data
	if d["return_id"] != ret.ID.String() || d["number"] != ret.Number || d["order_id"] != o.ID.String() || d["order_number"] != o.Number ||
		d["state"] != sales.ReturnRejected || d["reason"] != "too big" || d["currency"] != "BDT" || d["refund_minor"] != float64(100000) ||
		d["occurred_at"] == nil {
		t.Fatalf("return.rejected: %v", d)
	}
	lines, _ := d["lines"].([]any)
	if len(lines) != 1 {
		t.Fatalf("return.rejected lines: %v", d["lines"])
	}
	if l, _ := lines[0].(map[string]any); l["order_line_id"] != line.ID.String() || l["product_id"] != h.panjabi.ID.String() || l["sku"] != "PJ-12-M" ||
		l["qty"] != "1" {
		t.Fatalf("return.rejected line: %v", lines[0])
	}
}
