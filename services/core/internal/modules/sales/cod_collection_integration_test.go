package sales_test

import (
	"context"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// TestBUG1084PartialCODCollectionIsCountedOnce: a COD order of 2,570 with a 120 advance; the courier collected 2,000
// (BUG-1010), so 450 is still owed. Books posts the collection and publishes books.payment.recorded (method
// cod_courier, source_ref order:<id>:cod), which sales records as a payment of the order. The delivered order's due
// subtracted the whole collection on top of that payment and showed 0 while the invoice showed 450. The collection
// is now counted once: paid holds it (2,120, what the customer handed over in all), cod_paid_minor says how much of
// the collection paid already holds, and the due stays at the rest. Books' echo arriving twice, or before the
// delivery, changes nothing; a full collection still settles the order.
func TestBUG1084PartialCODCollectionIsCountedOnce(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	orders := ports.MustGet[contracts.Orders](h.env.Deps.Ports)
	od := ports.MustGet[contracts.OrderDelivery](h.env.Deps.Ports)
	dispatched := func(phone string) contracts.OrderSnapshot {
		t.Helper()
		o, err := orders.CreateOrder(ctx, h.env.Tenant, contracts.CreateOrderInput{Channel: contracts.ChannelMessenger,
			Customer:        contracts.Customer{Name: "Nusrat Jahan", Phone: phone},
			ShippingAddress: contracts.Address{Line1: "House 12, Road 7", District: "Dhaka"},
			Lines:           []contracts.OrderLineInput{{ProductID: h.panjabi.ID, Qty: qty.Int(1)}}, Submit: true})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := orders.RecordPayment(ctx, h.env.Tenant, o.ID, contracts.OrderPayment{DedupeKey: "advance:" + uuid.NewString(),
			Kind: contracts.OrderPaymentAdvance, Method: "bkash", Amount: money.BDT(12000), ReceivedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		if o, err = orders.Transition(ctx, h.env.Tenant, o.ID, contracts.StatusDispatched, "shield: parcel with steadfast"); err != nil {
			t.Fatal(err)
		}
		return o
	}
	codEcho := func(o contracts.OrderSnapshot, paymentID uuid.UUID, amount int64) {
		t.Helper()
		h.publishAt(t, "books.payment.recorded", time.Now().UTC(), map[string]any{"payment_id": paymentID, "direction": "inbound",
			"method": "cod_courier", "amount_minor": amount, "currency": "BDT", "order_id": o.ID, "external_ref": "steadfast:TRK" + o.Number,
			"source_module": "books", "source_ref": "order:" + o.ID.String() + ":cod"})
		h.env.Drain(t)
	}
	cod := func(v int64) *int64 { return &v }

	// a partial collection, then books' echo of it (twice: a redelivered event is the same payment)
	o := dispatched("01711001084")
	snap, err := od.MarkDelivered(ctx, h.env.Tenant, o.ID, cod(200000), "shield: delivered by steadfast")
	if err != nil || snap.Totals.Due.Minor != 45000 {
		t.Fatalf("partial collection: %v, due %d", err, snap.Totals.Due.Minor)
	}
	echo := uuid.New()
	codEcho(o, echo, 200000)
	codEcho(o, echo, 200000)
	got := h.get(t, o.ID)
	if got.PaidMinor != 212000 || got.CODCollectedMinor != 200000 || got.CODPaidMinor != 200000 || got.DueMinor != 45000 || got.RefundDueMinor != 0 {
		t.Fatalf("after books' echo: paid %d, collected %d, cod paid %d, due %d, refund due %d (want 212000 / 200000 / 200000 / 45000 / 0)",
			got.PaidMinor, got.CODCollectedMinor, got.CODPaidMinor, got.DueMinor, got.RefundDueMinor)
	}
	if snap, err := orders.GetOrder(ctx, h.env.Tenant, o.ID); err != nil || snap.Totals.Due.Minor != 45000 || snap.Totals.Paid.Minor != 212000 {
		t.Fatalf("snapshot after books' echo: %v, due %d paid %d", err, snap.Totals.Due.Minor, snap.Totals.Paid.Minor)
	}
	// the rest is paid later by bank transfer: settled
	if _, err := orders.RecordPayment(ctx, h.env.Tenant, o.ID, contracts.OrderPayment{DedupeKey: "bank:" + uuid.NewString(),
		Kind: contracts.OrderPaymentPayment, Method: "bank", Amount: money.BDT(45000), ReceivedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if got := h.get(t, o.ID); got.DueMinor != 0 || got.PaidMinor != 257000 || got.RefundDueMinor != 0 {
		t.Fatalf("after the rest was paid: due %d paid %d refund due %d", got.DueMinor, got.PaidMinor, got.RefundDueMinor)
	}

	// a full collection: paid in full, nothing due, nothing owed back
	o = dispatched("01711001085")
	if _, err := od.MarkDelivered(ctx, h.env.Tenant, o.ID, cod(245000), "shield: delivered by steadfast"); err != nil {
		t.Fatal(err)
	}
	codEcho(o, uuid.New(), 245000)
	if got := h.get(t, o.ID); got.PaidMinor != 257000 || got.CODPaidMinor != 245000 || got.DueMinor != 0 || got.RefundDueMinor != 0 {
		t.Fatalf("full collection after books' echo: paid %d, cod paid %d, due %d, refund due %d", got.PaidMinor, got.CODPaidMinor,
			got.DueMinor, got.RefundDueMinor)
	}
}

// TestBUG1084BackfillDerivesCODPaidForCollectionsEchoedBeforeTheColumn: migration 0009 added cod_paid_minor with 0
// for every existing row, so a delivered order whose collection books had already echoed kept the double count
// (due 0 instead of the rest) until its next payment row. Migration 0010 derives the column once for every order
// with a cod_courier payment row, as paymentTotals does (net of refunds, never below 0, capped at paid). The world
// before 0010 is rebuilt here by resetting the column of orders echoed under 0009; running 0010's statements again
// restores it and the due, and leaves orders without a collection alone.
func TestBUG1084BackfillDerivesCODPaidForCollectionsEchoedBeforeTheColumn(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	orders := ports.MustGet[contracts.Orders](h.env.Deps.Ports)
	od := ports.MustGet[contracts.OrderDelivery](h.env.Deps.Ports)
	dispatched := func(phone string) contracts.OrderSnapshot {
		t.Helper()
		o, err := orders.CreateOrder(ctx, h.env.Tenant, contracts.CreateOrderInput{Channel: contracts.ChannelMessenger,
			Customer:        contracts.Customer{Name: "Nusrat Jahan", Phone: phone},
			ShippingAddress: contracts.Address{Line1: "House 12, Road 7", District: "Dhaka"},
			Lines:           []contracts.OrderLineInput{{ProductID: h.panjabi.ID, Qty: qty.Int(1)}}, Submit: true})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := orders.RecordPayment(ctx, h.env.Tenant, o.ID, contracts.OrderPayment{DedupeKey: "advance:" + uuid.NewString(),
			Kind: contracts.OrderPaymentAdvance, Method: "bkash", Amount: money.BDT(12000), ReceivedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		if o, err = orders.Transition(ctx, h.env.Tenant, o.ID, contracts.StatusDispatched, "shield: parcel with steadfast"); err != nil {
			t.Fatal(err)
		}
		return o
	}
	booksEcho := func(o contracts.OrderSnapshot, direction string, amount int64) {
		t.Helper()
		h.publishAt(t, "books.payment.recorded", time.Now().UTC(), map[string]any{"payment_id": uuid.New(), "direction": direction,
			"method": "cod_courier", "amount_minor": amount, "currency": "BDT", "order_id": o.ID, "external_ref": "steadfast:TRK" + o.Number,
			"source_module": "books", "source_ref": "order:" + o.ID.String() + ":cod"})
		h.env.Drain(t)
	}
	cod := func(v int64) *int64 { return &v }

	// partial: 2,570 total, 120 advance, 2,000 collected and echoed → 450 still owed
	partial := dispatched("01711001086")
	if _, err := od.MarkDelivered(ctx, h.env.Tenant, partial.ID, cod(200000), "shield: delivered by steadfast"); err != nil {
		t.Fatal(err)
	}
	booksEcho(partial, "inbound", 200000)
	// full, then the courier reversed 500 of it: the collection in paid is 1,950
	reversed := dispatched("01711001087")
	if _, err := od.MarkDelivered(ctx, h.env.Tenant, reversed.ID, cod(245000), "shield: delivered by steadfast"); err != nil {
		t.Fatal(err)
	}
	booksEcho(reversed, "inbound", 245000)
	booksEcho(reversed, "outbound", 50000)
	// delivered, collected, but books has not echoed it yet: nothing of the collection is in paid
	pending := dispatched("01711001088")
	if _, err := od.MarkDelivered(ctx, h.env.Tenant, pending.ID, cod(245000), "shield: delivered by steadfast"); err != nil {
		t.Fatal(err)
	}
	want := map[uuid.UUID][2]int64{partial.ID: {200000, 45000}, reversed.ID: {195000, 0}, pending.ID: {0, 0}} // cod paid, due
	check := func(when string) {
		t.Helper()
		for id, w := range want {
			if got := h.get(t, id); got.CODPaidMinor != w[0] || got.DueMinor != w[1] {
				t.Fatalf("%s: order %s cod paid %d due %d (want %d / %d)", when, id, got.CODPaidMinor, got.DueMinor, w[0], w[1])
			}
		}
	}
	check("under 0009")

	// the world before 0010: rows written before 0009 carry its default
	err := h.env.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE sales.orders SET cod_paid_minor = 0 WHERE id = ANY($1)`, []uuid.UUID{partial.ID, reversed.ID, pending.ID})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := h.get(t, partial.ID); got.CODPaidMinor != 0 || got.DueMinor != 0 {
		t.Fatalf("before the backfill the partial collection must show the old double count: cod paid %d due %d", got.CODPaidMinor, got.DueMinor)
	}
	sql, err := fs.ReadFile(sales.New().Migrations(), "migrations/0010_cod_paid_backfill.sql")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sql), "SET LOCAL app.bypass_rls = 'on'") {
		t.Error("the backfill must bypass RLS: production migrates as the table owner, and RLS is forced for it too")
	}
	tx, err := h.env.DB.Pool().Begin(ctx) // as the migration runner runs it: one transaction, simple protocol
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, string(sql), pgx.QueryExecModeSimpleProtocol); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("0010: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	check("after 0010")
	if snap, err := orders.GetOrder(ctx, h.env.Tenant, partial.ID); err != nil || snap.Totals.Due.Minor != 45000 {
		t.Fatalf("snapshot after 0010: %v, due %d", err, snap.Totals.Due.Minor)
	}
}
