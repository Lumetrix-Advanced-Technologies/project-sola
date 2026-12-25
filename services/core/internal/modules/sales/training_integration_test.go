package sales_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// fakeTrainingPolicy is closer's TrainingPolicy (the workspace's opt-in).
type fakeTrainingPolicy struct{ on atomic.Bool }

func (f *fakeTrainingPolicy) TrainingOptIn(context.Context, uuid.UUID) bool { return f.on.Load() }

// Beta D5 (D-746): every order gets its training provenance from the shared rule and is consented only when it is
// first-party and the workspace was opted in as it was taken. An order imported from Daraz or Shopify, or taken in a
// Messenger conversation, is never consented, opted in or not; the source offers consented first-party orders only,
// without the customer.
func TestOrderTrainingProvenanceAndConsent(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	policy := &fakeTrainingPolicy{}
	ports.Replace[contracts.TrainingPolicy](h.env.Deps.Ports, policy)
	orders := ports.MustGet[contracts.Orders](h.env.Deps.Ports)
	h.inv.stock(h.panjabi.ID, 20)
	create := func(ch contracts.Channel) uuid.UUID {
		t.Helper()
		o, err := orders.CreateOrder(ctx, h.env.Tenant, contracts.CreateOrderInput{Channel: ch,
			Customer:        contracts.Customer{Name: "Nusrat Jahan", Phone: "+8801552000104"},
			ShippingAddress: contracts.Address{Line1: "House 12, Road 7", District: "Dhaka"},
			Lines:           []contracts.OrderLineInput{{ProductID: h.panjabi.ID, Qty: qty.Int(1)}}, Submit: true})
		if err != nil {
			t.Fatal(err)
		}
		return o.ID
	}
	imported := func(platform, ext string) uuid.UUID {
		t.Helper()
		in := importInput(uuid.New(), ext, contracts.ImportLine{ProductID: h.panjabi.ID, Qty: qty.Int(1), UnitPrice: money.BDT(240000)})
		in.Source.Platform = platform
		res, err := orders.ImportOrder(ctx, h.env.Tenant, in)
		if err != nil {
			t.Fatal(err)
		}
		return res.Order.ID
	}
	webBefore := create(contracts.ChannelWeb)
	policy.on.Store(true)
	web, pos := create(contracts.ChannelWeb), create(contracts.ChannelManual)
	messenger := create(contracts.ChannelMessenger)
	daraz, shopify := imported("daraz", "DZ-T1"), imported("shopify", "SH-T1")

	want := map[uuid.UUID]string{webBefore: "owletly/withheld", web: "owletly/granted", pos: "owletly/granted",
		messenger: "meta/never", daraz: "daraz/never", shopify: "shopify/never"}
	if err := h.env.DB.InTenantReadTx(ctx, h.env.Tenant, func(tx pgx.Tx) error {
		for id, w := range want {
			var got string
			if err := tx.QueryRow(ctx, `SELECT provenance || '/' || training_consent FROM sales.orders WHERE id = $1`, id).Scan(&got); err != nil {
				return err
			}
			if got != w {
				t.Errorf("order %s: %s, want %s", id, got, w)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// the database refuses consent on a platform order
	err := h.env.DB.InTenantTx(ctx, h.env.Tenant, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE sales.orders SET training_consent = 'granted' WHERE id = $1`, shopify)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "check constraint") {
		t.Fatalf("consent on a Shopify order: %v", err)
	}

	src := ports.MustGet[contracts.OrderTrainingSource](h.env.Deps.Ports)
	now := h.env.Clock.Now()
	q := contracts.TrainingQuery{Since: now.Add(-24 * time.Hour), Until: now.Add(24 * time.Hour), Limit: 1000}
	recs, err := src.TrainingRecords(ctx, h.env.Tenant, q)
	if err != nil {
		t.Fatal(err)
	}
	got := map[uuid.UUID]bool{}
	for _, r := range recs {
		got[r.ID] = true
		if r.Kind != contracts.TrainingKindOrder || !contracts.TrainingEligible(r.Provenance, r.Consent) {
			t.Fatalf("ineligible record %+v", r)
		}
		for _, k := range []string{"customer", "phone", "email", "address", "notes", "contact_id"} {
			if _, ok := r.Fields[k]; ok {
				t.Fatalf("record carries %s: %+v", k, r.Fields)
			}
		}
		if lines, _ := r.Fields["lines"].([]map[string]any); len(lines) != 1 || lines[0]["name"] != "Eid Panjabi" || r.Fields["district"] != "Dhaka" {
			t.Fatalf("record fields %+v", r.Fields)
		}
	}
	if len(got) != 2 || !got[web] || !got[pos] {
		t.Fatalf("offered %v, want the two consented first-party orders", got)
	}
	policy.on.Store(false) // opted out: nothing is offered any more
	if recs, err := src.TrainingRecords(ctx, h.env.Tenant, q); err != nil || len(recs) != 0 {
		t.Fatalf("after the opt-out: %d %v", len(recs), err)
	}
}
