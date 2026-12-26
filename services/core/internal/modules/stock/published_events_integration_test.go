package stock_test

import (
	"slices"
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// changedFieldsOf reads changed_fields of a stock.product.* payload.
func changedFieldsOf(ev map[string]any) []string {
	raw, _ := ev["changed_fields"].([]any)
	out := make([]string, 0, len(raw))
	for _, f := range raw {
		s, _ := f.(string)
		out = append(out, s)
	}
	return out
}

// TestProductUpdatedAndReservationReleasedArePublished (BUG-0424, D-054): an edit publishes stock.product.updated
// for the product and for every variant it propagates to (changed_fields lists what changed; an edit that changes
// nothing publishes nothing), as do a variant added to a template and a restore; an explicit release publishes
// stock.reservation.released once. Payloads as in event-catalog.md §3.4.
func TestProductUpdatedAndReservationReleasedArePublished(t *testing.T) {
	h := newHarness(t)
	tpl := h.product(t, "EV-PJ-424", 1200, map[string]any{"variants": []map[string]any{{"attributes": map[string]string{"size": "M"}}}})
	if len(tpl.Variants) != 1 {
		t.Fatalf("variants %+v", tpl.Variants)
	}
	m := tpl.Variants[0]
	upd := call[stock.ProductDetail](t, h, "PATCH", "/v1/stock/products/"+tpl.ID.String(), h.owner,
		map[string]any{"version": tpl.Version, "name": "Khadi panjabi", "list_price_minor": 130000}, 200)
	evs := h.outbox(t, stock.EvtProductUpdated)
	if len(evs) != 2 {
		t.Fatalf("%d product.updated events: %v", len(evs), evs)
	}
	byID := map[string]map[string]any{}
	for _, ev := range evs {
		id, _ := ev["product_id"].(string)
		byID[id] = ev
	}
	if ev := byID[tpl.ID.String()]; ev == nil || ev["sku"] != "EV-PJ-424" || ev["parent_id"] != nil || ev["type"] != stock.TypeStockable ||
		ev["active"] != true || !slices.Equal(changedFieldsOf(ev), []string{"name", "list_price_minor"}) {
		t.Fatalf("product.updated of the template: %v", ev)
	}
	// the variant had the template's price: the new one is copied to it (its own name is kept)
	if ev := byID[m.ID.String()]; ev == nil || ev["sku"] != m.SKU || ev["parent_id"] != tpl.ID.String() || ev["active"] != true ||
		!slices.Equal(changedFieldsOf(ev), []string{"list_price_minor"}) {
		t.Fatalf("product.updated of the variant: %v", ev)
	}
	// nothing changed, nothing published
	call[stock.ProductDetail](t, h, "PATCH", "/v1/stock/products/"+tpl.ID.String(), h.owner,
		map[string]any{"version": upd.Version, "name": "Khadi panjabi"}, 200)
	if n := len(h.outbox(t, stock.EvtProductUpdated)); n != 2 {
		t.Fatalf("an edit without changes published (%d events)", n)
	}
	// a variant added later updates its template (changed_fields: variants)
	call[stock.Product](t, h, "POST", "/v1/stock/products/"+tpl.ID.String()+"/variants", h.owner,
		map[string]any{"attributes": map[string]string{"size": "L"}}, 201)
	if evs := h.outbox(t, stock.EvtProductUpdated); len(evs) != 3 || evs[2]["product_id"] != tpl.ID.String() ||
		!slices.Equal(changedFieldsOf(evs[2]), []string{"variants"}) {
		t.Fatalf("product.updated on a new variant: %v", evs)
	}
	// archiving is stock.product.archived; restoring is an update of archived_at
	solo := h.product(t, "EV-TP-424", 400, nil)
	call[stock.Product](t, h, "DELETE", "/v1/stock/products/"+solo.ID.String(), h.owner, nil, 200)
	if evs := h.outbox(t, stock.EvtProductUpdated); len(evs) != 3 {
		t.Fatalf("archiving published product.updated: %v", evs[3:])
	}
	call[stock.Product](t, h, "POST", "/v1/stock/products/"+solo.ID.String()+"/restore", h.owner, nil, 200)
	if evs := h.outbox(t, stock.EvtProductUpdated); len(evs) != 4 || evs[3]["product_id"] != solo.ID.String() || evs[3]["sku"] != "EV-TP-424" ||
		!slices.Equal(changedFieldsOf(evs[3]), []string{"archived_at"}) {
		t.Fatalf("product.updated on restore: %v", evs)
	}

	h.receive(t, m.ID, 3, 60000, nil)
	inv := h.inventory(t)
	r, err := inv.Reserve(ctx, h.env.Tenant, contracts.ReserveRequest{Ref: "order:ev-424", Lines: []contracts.ReserveLine{{ProductID: m.ID, Qty: q(2)}}})
	must.NoErr(t, err)
	call[stock.Reservation](t, h, "POST", "/v1/stock/reservations/"+r.ID.String()+"/release", h.owner,
		map[string]any{"reason": "customer cancelled on the phone"}, 200)
	rel := h.outbox(t, stock.EvtReservationRelease)
	if len(rel) != 1 || rel[0]["reservation_id"] != r.ID.String() || rel[0]["ref"] != "order:ev-424" || rel[0]["reason"] != "customer cancelled on the phone" {
		t.Fatalf("reservation.released: %v", rel)
	}
	// a second release is a no-op and publishes nothing
	must.NoErr(t, inv.Release(ctx, h.env.Tenant, "order:ev-424"))
	if n := len(h.outbox(t, stock.EvtReservationRelease)); n != 1 {
		t.Fatalf("second release published again (%d events)", n)
	}
	if n := len(h.outbox(t, stock.EvtReservationExpired)); n != 0 {
		t.Fatalf("a release announced as expiry (%d events)", n)
	}
}
