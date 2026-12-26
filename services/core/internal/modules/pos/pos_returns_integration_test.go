package pos_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/modules/pos"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// A sale paid by card and cash is paid back by both: a full return sends each method its own share (refund_method
// split), a planned split names the amounts, a method already paid back is refused, and the till never pays out cash
// it does not hold — until cash is paid in, when the rest goes back too. Posted cash transfers to and from the bank
// and petty cash move the till.
func TestSplitSaleRefundedEveryWay(t *testing.T) {
	w := newWorld(t)
	a := w.product("SPL-A", 200_000, 5, w.main.DefaultWarehouseID)
	reg := w.register(w.owner, w.main, "SPL-1", nil)
	sess := w.open(w.owner, reg, 0)
	sell := func(client string, n int, payments ...any) pos.Sale {
		return testkit.JSON[pos.Sale](t, w.call("POST", "/v1/pos/registers/"+reg.ID.String()+"/sales", w.owner, map[string]any{"client_id": client,
			"lines": []any{line(a, n)}, "payments": payments}, 201))
	}
	first := sell("s-1", 1, map[string]any{"method": "merchant_card_terminal", "amount_minor": 50_000, "reference": "C1"}, cash(150_000))
	w.settle()
	till, card := w.balance("1101"), w.balance("1154")

	ret := testkit.JSON[pos.Return](t, w.call("POST", "/v1/pos/sales/"+first.ID.String()+"/returns", w.owner, map[string]any{"client_id": "r-1"}, 201))
	if ret.RefundMinor != 200_000 || ret.RefundMethod != "split" || len(ret.Refunds) != 2 || ret.Refunds[0].Method != "cash" ||
		ret.Refunds[0].AmountMinor != 150_000 || ret.Refunds[1].Method != "merchant_card_terminal" || ret.Refunds[1].AmountMinor != 50_000 {
		t.Fatalf("full return of a split sale %+v", ret)
	}
	w.settle()
	if till-w.balance("1101") != 150_000 || card-w.balance("1154") != 50_000 {
		t.Fatalf("the refund left the till by %d and card clearing by %d", till-w.balance("1101"), card-w.balance("1154"))
	}
	if o := w.order(first.OrderID); o.Totals.Paid.Minor != 0 {
		t.Fatalf("the order still shows %d paid", o.Totals.Paid.Minor)
	}
	listed := testkit.JSON[struct{ Data []pos.Return }](t, w.call("GET", "/v1/pos/sales/"+first.ID.String()+"/returns", w.owner, nil, 200)).Data
	if len(listed) != 1 || listed[0].RefundMethod != "split" || len(listed[0].Refunds) != 2 || listed[0].Refunds[1].AmountMinor != 50_000 {
		t.Fatalf("listed returns %+v", listed)
	}
	if again := testkit.JSON[pos.Return](t, w.call("POST", "/v1/pos/sales/"+first.ID.String()+"/returns", w.owner,
		map[string]any{"client_id": "r-1"}, 200)); !again.Replayed || len(again.Refunds) != 2 {
		t.Fatalf("replayed split return %+v", again)
	}

	second := sell("s-2", 2, map[string]any{"method": "merchant_bkash_qr", "amount_minor": 100_000, "reference": "BK1"}, cash(300_000))
	retPath := "/v1/pos/sales/" + second.ID.String() + "/returns"
	mv := "/v1/pos/sessions/" + sess.ID.String() + "/cash-movements"
	w.call("POST", mv, w.owner, map[string]any{"kind": "in", "amount_minor": 20_000, "reason": "float from the bank", "account_code": "1110"}, 201)
	w.problem("POST", retPath, w.owner, map[string]any{"client_id": "r-2", "lines": []any{line(a, 1)}, "refund_minor": 200_000,
		"refunds": []any{map[string]any{"method": "merchant_bkash_qr", "amount_minor": 100_000}, map[string]any{"method": "cash", "amount_minor": 50_000}}},
		422, "refund_split_mismatch")
	planned := testkit.JSON[pos.Return](t, w.call("POST", retPath, w.owner, map[string]any{"client_id": "r-2", "lines": []any{line(a, 1)},
		"refunds": []any{map[string]any{"method": "merchant_bkash_qr", "amount_minor": 100_000}, map[string]any{"method": "cash", "amount_minor": 100_000}}}, 201))
	if planned.RefundMinor != 200_000 || planned.RefundMethod != "split" || len(planned.Refunds) != 2 || planned.Refunds[0].Method != "merchant_bkash_qr" {
		t.Fatalf("planned split %+v", planned)
	}
	w.problem("POST", retPath, w.owner, map[string]any{"client_id": "r-3", "refund_method": "merchant_bkash_qr"}, 422, "refund_exceeds_method")
	// the takings go to the bank: the till keeps 300,000 + 20,000 − 100,000 − 200,000 = 20,000
	w.call("POST", mv, w.owner, map[string]any{"kind": "out", "amount_minor": 200_000, "reason": "deposit to the bank", "account_code": "1110"}, 201)
	returns := w.count(`SELECT count(*) FROM sales.returns`)
	w.problem("POST", retPath, w.owner, map[string]any{"client_id": "r-3"}, 422, "insufficient_cash")
	if n := w.count(`SELECT count(*) FROM sales.returns`); n != returns {
		t.Fatal("a refused return left a sales return")
	}
	w.call("POST", mv, w.owner, map[string]any{"kind": "in", "amount_minor": 200_000, "reason": "from petty cash", "account_code": "1102"}, 201)
	last := testkit.JSON[pos.Return](t, w.call("POST", retPath, w.owner, map[string]any{"client_id": "r-3"}, 201))
	if last.RefundMinor != 200_000 || last.RefundMethod != "cash" || len(last.Refunds) != 1 {
		t.Fatalf("the last unit back %+v", last)
	}
	w.settle()
	if o := w.order(second.OrderID); o.Totals.Paid.Minor != 0 {
		t.Fatalf("the second order still shows %d paid", o.Totals.Paid.Minor)
	}
	rep := testkit.JSON[pos.SessionReport](t, w.call("GET", "/v1/pos/sessions/"+sess.ID.String()+"/report", w.owner, nil, 200))
	// 150,000 + 300,000 sold for cash; 150,000 + 100,000 + 200,000 paid back; 20,000 + 200,000 in, 200,000 out
	if rep.Cash.ExpectedMinor != 20_000 || rep.ReturnsCount != 3 || rep.RefundsMinor != 600_000 {
		t.Fatalf("report %+v", rep.Cash)
	}
}

// A counter return goes through sales' returns (received and refunded at once: stock books the goods back, books
// credits the invoice) and the refund leaves the till the way it came in, at most what the method took; the same
// client_id again returns the same return. The cash paid out and in, the refund and the sales give the expected cash;
// the close posts the shortage to books and publishes pos.session.closed; nothing more is sold in a closed session.
func TestCounterReturnAndSessionClose(t *testing.T) {
	w := newWorld(t)
	a := w.product("RET-A", 100_000, 5, w.main.DefaultWarehouseID)
	reg := w.register(w.owner, w.main, "MIR-2", nil)
	sess := w.open(w.owner, reg, 100_000)
	sale := testkit.JSON[pos.Sale](t, w.call("POST", "/v1/pos/registers/"+reg.ID.String()+"/sales", w.owner, map[string]any{"client_id": "r-1",
		"lines": []any{line(a, 2)}, "payments": []any{map[string]any{"method": "merchant_card_terminal", "amount_minor": 50_000, "reference": "C1"},
			cash(200_000)}}, 201))
	if sale.TotalMinor != 200_000 || sale.ChangeMinor != 50_000 {
		t.Fatalf("sale %+v", sale)
	}
	w.settle()
	till := w.balance("1101")

	retPath := "/v1/pos/sales/" + sale.ID.String() + "/returns"
	w.problem("POST", retPath, w.owner, map[string]any{"client_id": "ret-x", "lines": []any{line(a, 1)}, "refund_method": "merchant_card_terminal",
		"refund_minor": 60_000}, 422, "refund_exceeds_method")
	ret := testkit.JSON[pos.Return](t, w.call("POST", retPath, w.owner, map[string]any{"client_id": "ret-1", "lines": []any{line(a, 1)},
		"reason": "wrong size"}, 201))
	if ret.RefundMinor != 100_000 || ret.RefundMethod != "cash" || !ret.Restock || ret.SalesReturnID == uuid.Nil || ret.ReturnNumber == "" {
		t.Fatalf("return %+v", ret)
	}
	again := testkit.JSON[pos.Return](t, w.call("POST", retPath, w.owner, map[string]any{"client_id": "ret-1", "lines": []any{line(a, 1)}}, 200))
	if !again.Replayed || again.ID != ret.ID {
		t.Fatalf("replayed return %+v", again)
	}
	if n := w.count(`SELECT count(*) FROM sales.returns WHERE state = 'refunded' AND order_id = $1`, sale.OrderID); n != 1 {
		t.Fatalf("%d refunded sales returns", n)
	}
	w.settle()
	if got := w.available(a, reg.WarehouseID); got != qty.Int(4) {
		t.Fatalf("available after the restocked return %s, want 4", got)
	}
	if got := till - w.balance("1101"); got != 100_000 {
		t.Fatalf("the refund left the till account by %d, want 100000", got)
	}
	if n := w.count(`SELECT count(*) FROM books.invoices WHERE kind = 'out_refund'`); n != 1 {
		t.Fatalf("%d credit notes", n)
	}
	if o := w.order(sale.OrderID); o.Totals.Paid.Minor != 100_000 {
		t.Fatalf("order paid after the refund %d, want 100000", o.Totals.Paid.Minor)
	}

	// cash out for tea (posted against an expense), cash in from the safe (not posted)
	mv := "/v1/pos/sessions/" + sess.ID.String() + "/cash-movements"
	w.call("POST", mv, w.owner, map[string]any{"kind": "out", "amount_minor": 5_000, "reason": "tea for the staff", "account_code": "6900"}, 201)
	w.call("POST", mv, w.owner, map[string]any{"kind": "in", "amount_minor": 20_000, "reason": "change from the safe"}, 201)
	w.problem("POST", mv, w.owner, map[string]any{"kind": "out", "amount_minor": 10_000_000, "reason": "too much"}, 422, "insufficient_cash")
	// the counter posts no revenue, equity or receivable, and nothing paid in from an expense
	for _, bad := range []map[string]any{{"kind": "in", "account_code": "4100"}, {"kind": "out", "account_code": "4100"},
		{"kind": "in", "account_code": "3100"}, {"kind": "out", "account_code": "1120"}, {"kind": "in", "account_code": "6900"},
		{"kind": "in", "account_code": "1101"}} {
		bad["amount_minor"], bad["reason"] = 1_000, "not allowed"
		w.problem("POST", mv, w.owner, bad, 422, "account_not_allowed")
	}
	if w.balance("6900") != 5_000 {
		t.Fatalf("expense %d", w.balance("6900"))
	}

	rep := testkit.JSON[pos.SessionReport](t, w.call("GET", "/v1/pos/sessions/"+sess.ID.String()+"/report", w.owner, nil, 200))
	// float 1,000 + cash sale 1,500 − refund 1,000 + in 200 − out 50 = 1,650
	if rep.Cash.ExpectedMinor != 165_000 || rep.SalesCount != 1 || rep.ReturnsCount != 1 || rep.RefundsMinor != 100_000 || len(rep.ByMethod) != 2 {
		t.Fatalf("report %+v", rep)
	}
	// by method, count is the payments and refund_count the refunds (BUG-1345: a cash payment and a cash refund were count 2)
	for _, m := range rep.ByMethod {
		want := pos.MethodTotal{Method: m.Method, Count: 1}
		switch m.Method {
		case "cash":
			want.PaymentsMinor, want.RefundsMinor, want.NetMinor, want.RefundCount = 150_000, 100_000, 50_000, 1
		case "merchant_card_terminal":
			want.PaymentsMinor, want.NetMinor = 50_000, 50_000
		}
		if m != want {
			t.Errorf("by method %+v, want %+v", m, want)
		}
	}
	before := w.balance("6990")
	closed := testkit.JSON[pos.Session](t, w.call("POST", "/v1/pos/sessions/"+sess.ID.String()+"/close", w.owner,
		map[string]any{"counted_cash_minor": 160_000, "note": "short by 50"}, 200))
	if closed.Status != "closed" || *closed.VarianceMinor != -5_000 || *closed.ExpectedCashMinor != 165_000 || closed.VarianceEntryID == nil {
		t.Fatalf("closed %+v", closed)
	}
	if got := w.balance("6990") - before; got != 5_000 {
		t.Fatalf("variance posted %d, want 5000 (a shortage is an expense)", got)
	}
	if ev := w.outbox(pos.EventSessionClosed); len(ev) != 1 || ev[0]["variance_minor"] != float64(-5_000) || ev[0]["sales_count"] != float64(1) {
		t.Fatalf("pos.session.closed %v", ev)
	}
	w.problem("POST", "/v1/pos/sessions/"+sess.ID.String()+"/close", w.owner, map[string]any{"counted_cash_minor": 1}, 409, "session_closed")
	w.problem("POST", "/v1/pos/registers/"+reg.ID.String()+"/sales", w.owner, map[string]any{"client_id": "late",
		"lines": []any{line(a, 1)}, "payments": []any{cash(100_000)}}, 409, "no_open_session")
	w.problem("POST", mv, w.owner, map[string]any{"kind": "in", "amount_minor": 1, "reason": "late"}, 409, "session_closed")
}
