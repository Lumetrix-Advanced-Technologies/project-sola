package books

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

// BUG-1010: sales.order.delivered carries what the courier actually collected (shield's parcel, through
// contracts.OrderDelivery), so the COD collection books posts at delivery and the parcel's settlement credit are the
// same amount: the courier receivable nets to zero. A partial collection leaves the rest of the invoice open (the
// customer still owes it) instead of a courier receivable no courier will ever pay. Before, sales sent its own due
// (total − paid) and the receivable kept the difference after shield.parcel.settled.
func TestCODCollectedByTheCourierNetsTheReceivable(t *testing.T) {
	e := newTestEnv(t)
	order, contact := uuid.New(), uuid.New()
	day := time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)
	e.publish(t, EvAdvancePaid, day, map[string]any{"advance_fee_id": uuid.New(), "order_id": order, "amount_minor": 7000, "currency": "BDT",
		"wallet_provider": "bkash", "trx_id": "BK1010", "paid_at": day})
	e.publish(t, EvOrderDispatched, day.Add(24*time.Hour), orderEvent(order, contact, "SO-1010", map[string]any{"dispatched_at": day.Add(24 * time.Hour)}))
	e.drain(t)
	if inv, ok := e.orderInvoice(t, order); !ok || inv.AmountDueMinor != 250000 {
		t.Fatalf("dispatch invoice %+v", inv)
	}
	// the courier collected 2,000 of the 2,500 due
	e.publish(t, EvOrderDelivered, day.Add(48*time.Hour), orderEvent(order, contact, "SO-1010",
		map[string]any{"delivered_at": day.Add(48 * time.Hour), "cod_collected_minor": 200000}))
	e.drain(t)
	inv, _ := e.orderInvoice(t, order)
	if inv.State != InvPartial || inv.AmountDueMinor != 50000 || e.balance(t, "1131", Date{}) != 200000 {
		t.Fatalf("after delivery %+v; courier receivable %d", inv, e.balance(t, "1131", Date{}))
	}
	e.publish(t, EvParcelSettled, day.Add(96*time.Hour), map[string]any{"settlement_id": "SF-PAY-1010", "parcel_id": uuid.New(), "order_id": order,
		"courier": "steadfast", "tracking_id": "SF-SO-1010", "currency": "BDT", "cod_amount_minor": 200000, "delivery_fee_minor": 6000,
		"cod_fee_minor": 2000, "net_minor": 192000, "settled_at": day.Add(96 * time.Hour), "bank_ref": "SFB-1010"})
	e.drain(t)
	if e.balance(t, "1131", Date{}) != 0 || e.balance(t, "1135", Date{}) != 192000 || e.balance(t, "1120", Date{}) != 50000 {
		t.Fatalf("after settlement: courier receivable %d payout %d AR %d", e.balance(t, "1131", Date{}), e.balance(t, "1135", Date{}),
			e.balance(t, "1120", Date{}))
	}
	e.assertBooksSound(t)
}
