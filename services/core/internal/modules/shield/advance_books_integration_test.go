package shield_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/books"
	"github.com/patihash/owletly/core/internal/modules/checkout"
	"github.com/patihash/owletly/core/internal/modules/crm"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/modules/pulse"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// TestAdvanceFeeIsPostedExactlyOnce runs the advance fee through the REAL modules (identity, books, stock, crm,
// sales, checkout, payments with the bKash simulator, shield, pulse) and redelivers every money event.
//
// Decision (2026-12-02): books (and sales) record an advance fee collected through payments from
// payments.payment.captured / refunded ONLY; shield.advance_fee.paid / refunded of rail "payments" are ignored by
// both. So the advance is posted once — Dr bKash 1150 / Cr customer advances 2310 — however often either event is
// delivered, and the automatic refund on cancellation (DCOG ৩.৫.১) is posted once too.
func TestAdvanceFeeIsPostedExactlyOnce(t *testing.T) {
	ctx := context.Background()
	env := testkit.New(t, identity.New(), books.New(), stock.New(), crm.New(), sales.New(), checkout.New(), payments.New(), shield.New(), pulse.New())
	env.Deps.Integr.SetPaymentDeliverer(func(ctx context.Context, owner string, body []byte, hdr http.Header) error {
		req := httptest.NewRequest(http.MethodPost, "/hooks/"+owner+"/simulator", bytes.NewReader(body))
		req.Header = hdr.Clone()
		rec := httptest.NewRecorder()
		env.Handler.ServeHTTP(rec, req)
		if rec.Code >= 300 {
			return fmt.Errorf("hook %s: HTTP %d %s", owner, rec.Code, rec.Body.String())
		}
		return nil
	})
	signup := env.Do(t, "POST", "/public/v1/identity/auth/signup", "", map[string]string{"tenant_name": "Advance Ltd.", "slug": "advance-ltd",
		"email": "owner@advance.test", "password": "long-enough-pass", "name": "Owner", "country": "BD"})
	testkit.Status(t, signup, 201)
	sess := testkit.JSON[struct {
		AccessToken string `json:"access_token"`
		Tenant      struct {
			ID uuid.UUID `json:"id"`
		} `json:"tenant"`
	}](t, signup)
	tid, owner := sess.Tenant.ID, sess.AccessToken
	settle := func() {
		for i := 0; i < 12; i++ {
			if env.Drain(t)+env.RunJobs(t) == 0 {
				return
			}
		}
	}
	call := func(method, path, token string, body any, want int) *httptest.ResponseRecorder {
		t.Helper()
		rec := env.Do(t, method, path, token, body)
		if rec.Code != want {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, rec.Code, want, rec.Body.String())
		}
		return rec
	}
	if _, err := env.Deps.Platform.Registry.Invoke(ctx, module.ActionCall{Key: stock.ActionProvision, TenantID: &tid, Actor: audit.System("test")}, nil); err != nil {
		t.Fatal(err)
	}
	prod := testkit.JSON[struct {
		ID uuid.UUID `json:"id"`
	}](t, call("POST", "/v1/stock/products", owner, map[string]any{"sku": "DT-ADV-1", "name": "Jamdani Saree", "list_price_minor": 250000,
		"cost_minor": 100000}, 201))
	warehouses := testkit.JSON[struct {
		Data []struct {
			ID uuid.UUID `json:"id"`
		} `json:"data"`
	}](t, call("GET", "/v1/stock/warehouses", owner, nil, 200))
	call("POST", "/v1/stock/moves", owner, map[string]any{"kind": "receipt", "ref": "RCPT-ADV-1", "lines": []map[string]any{{"product_id": prod.ID,
		"qty": 5, "warehouse_id": warehouses.Data[0].ID, "unit_cost_minor": 100000}}}, 201)
	call("POST", "/v1/payments/providers/bkash/enable", owner, nil, 200)
	// every new customer pays an advance fee (simulator courier history: phone ending 0 = none)
	call("PUT", "/v1/shield/settings", owner, map[string]any{"new_customer_policy": "advance"}, 200)

	// a cash-on-delivery order through the checkout page
	_, tok, err := ports.MustGet[contracts.Links](env.Deps.Ports).IssueOrderLink(ctx, tid, contracts.LinkInput{Purpose: contracts.LinkCheckout,
		Channel: contracts.ChannelMessenger, Cart: []contracts.CartLine{{ProductID: prod.ID, Qty: qty.Int(1)}}})
	if err != nil {
		t.Fatal(err)
	}
	res := testkit.JSON[checkout.SubmitResult](t, call("POST", "/public/v1/checkout/links/"+tok+"/submit", "", map[string]any{"name": "Nusrat Jahan",
		"phone": "01712345670", "address": map[string]any{"line1": "House 12, Road 5", "area": "Dhanmondi", "district": "Dhaka"},
		"payment_method": "cod"}, 201))
	settle()
	orders := ports.MustGet[contracts.Orders](env.Deps.Ports)
	var orderID uuid.UUID
	if err := env.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT order_id FROM shield.advance_payments LIMIT 1`).Scan(&orderID)
	}); err != nil {
		t.Fatalf("no advance requested (submit %+v): %v", res, err)
	}
	if o, _ := orders.GetOrder(ctx, tid, orderID); o.Status != contracts.StatusAdvanceRequired {
		t.Fatalf("order is %s", o.Status)
	}
	view := testkit.JSON[shield.OrderView](t, call("GET", "/v1/shield/orders/"+orderID.String(), owner, nil, 200))
	adv := view.Advances[0]
	if adv.Rail != shield.RailPayments || adv.LinkURL == nil {
		t.Fatalf("advance %+v", adv)
	}
	link := *adv.LinkURL
	token := link[strings.LastIndex(link, "/")+1:] // owletly checkout's advance-fee link
	start := testkit.JSON[shield.PayStart](t, call("POST", "/public/v1/shield/advance/"+token+"/pay", "", map[string]any{}, 200))
	i := strings.Index(start.RedirectURL, payment.SimPagePath)
	if start.Provider != "bkash" || i < 0 {
		t.Fatalf("pay start %+v", start)
	}
	call("POST", "/public/v1/payments/sim/"+start.RedirectURL[i+len(payment.SimPagePath):]+"/complete", "", map[string]string{"outcome": "approve"}, 200)
	settle()
	o, _ := orders.GetOrder(ctx, tid, orderID)
	if o.Status != contracts.StatusReadyForDispatch || o.Totals.Paid.Minor != adv.AmountMinor {
		t.Fatalf("after paying: %s paid %d (advance %d)", o.Status, o.Totals.Paid.Minor, adv.AmountMinor)
	}

	type ledger struct{ wallet, advances, dr, cr, payments, salesRows int64 }
	read := func() ledger {
		t.Helper()
		var l ledger
		if err := env.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
			if err := tx.QueryRow(ctx, `SELECT coalesce(sum(l.debit_minor - l.credit_minor) FILTER (WHERE a.code = '1150'), 0),
				coalesce(sum(l.credit_minor - l.debit_minor) FILTER (WHERE a.code = '2310'), 0), coalesce(sum(l.debit_minor), 0), coalesce(sum(l.credit_minor), 0)
				FROM books.journal_lines l JOIN books.accounts a ON a.id = l.account_id`).Scan(&l.wallet, &l.advances, &l.dr, &l.cr); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM books.payments WHERE order_id = $1`, orderID).Scan(&l.payments); err != nil {
				return err
			}
			return tx.QueryRow(ctx, `SELECT count(*) FROM sales.order_payments WHERE order_id = $1`, orderID).Scan(&l.salesRows)
		}); err != nil {
			t.Fatal(err)
		}
		return l
	}
	before := read()
	if before.wallet != adv.AmountMinor || before.advances != adv.AmountMinor || before.dr != before.cr || before.payments != 1 || before.salesRows != 1 {
		t.Fatalf("books / sales after paying: %+v (advance %d)", before, adv.AmountMinor)
	}
	var src string
	if err := env.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT source_module || ':' || source_ref FROM books.payments WHERE order_id = $1`, orderID).Scan(&src)
	}); err != nil || !strings.HasPrefix(src, "payments:attempt:") || !strings.HasSuffix(src, ":captured:advance") {
		t.Fatalf("books payment source %q %v (want the payments capture, D-051 advance)", src, err)
	}

	// redeliver BOTH money events, twice, under new event ids: nothing is posted again
	for round := 0; round < 2; round++ {
		if n := republish(t, env, tid, contracts.EventPaymentCaptured, nil); n < 1 {
			t.Fatalf("republished %d captures", n)
		}
		if n := republish(t, env, tid, shield.EvAdvancePaid, nil); n < 1 {
			t.Fatalf("republished %d shield.advance_fee.paid", n)
		}
		settle()
	}
	if after := read(); after != before {
		t.Fatalf("redelivery changed the books / sales: %+v → %+v", before, after)
	}
	tb := testkit.JSON[struct {
		Balanced bool `json:"balanced"`
	}](t, call("GET", "/v1/books/reports/trial-balance", owner, nil, 200))
	if !tb.Balanced {
		t.Fatal("trial balance not balanced")
	}

	// the shop cancels the order: the advance is refunded automatically, in full, to the same bKash payment, and the
	// refund is posted once (from payments.payment.refunded) — again however often it is redelivered
	call("POST", "/v1/sales/orders/"+orderID.String()+"/cancel", owner, map[string]any{"reason": "out of stock"}, 200)
	settle()
	attempts, err := ports.MustGet[contracts.Payments](env.Deps.Ports).AttemptsFor(ctx, tid, "sales.order", orderID)
	if err != nil || len(attempts) != 1 || attempts[0].AmountRefunded.Minor != adv.AmountMinor {
		t.Fatalf("refund at the provider: %+v %v", attempts, err)
	}
	refunded := read()
	if refunded.wallet != 0 || refunded.advances != 0 || refunded.dr != refunded.cr || refunded.salesRows != 2 {
		t.Fatalf("books / sales after the refund: %+v", refunded)
	}
	for round := 0; round < 2; round++ {
		republish(t, env, tid, contracts.EventPaymentRefunded, nil)
		republish(t, env, tid, shield.EvAdvanceRefunded, nil)
		settle()
	}
	if after := read(); after != refunded {
		t.Fatalf("refund redelivery changed the books / sales: %+v → %+v", refunded, after)
	}
	if o, _ := orders.GetOrder(ctx, tid, orderID); o.Status != contracts.StatusCancelled || o.Totals.Paid.Minor != 0 {
		t.Fatalf("cancelled order: %s paid %d", o.Status, o.Totals.Paid.Minor)
	}
	tb = testkit.JSON[struct {
		Balanced bool `json:"balanced"`
	}](t, call("GET", "/v1/books/reports/trial-balance", owner, nil, 200))
	if !tb.Balanced {
		t.Fatal("trial balance not balanced after the refund")
	}
}
