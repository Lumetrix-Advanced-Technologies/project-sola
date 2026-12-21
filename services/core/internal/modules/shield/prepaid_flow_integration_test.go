package shield_test

import (
	"bytes"
	"context"
	"encoding/json"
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

// The pay-first checkout through the REAL modules (identity, books, stock, crm, sales, checkout, payments with the
// bKash simulator, shield, pulse): the customer pays on the provider's TEST page, payments captures from a verified
// pull, sales records the money, checkout confirms the order already paid, shield approves it as PREPAID without
// asking for anything, books posts the bKash wallet against customer advances with a balanced trial balance, and
// pulse carries the provider's real fee. (ADR-0021; shield's collect_prepayment is off by default.)
func TestPayFirstOrderIsApprovedAsPrepaidThroughTheRealModules(t *testing.T) {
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
	// a real Bangladeshi workspace and its owner (identity authenticates real users only)
	signup := env.Do(t, "POST", "/public/v1/identity/auth/signup", "", map[string]string{"tenant_name": "Pay First Ltd.", "slug": "pay-first",
		"email": "owner@payfirst.test", "password": "long-enough-pass", "name": "Owner", "country": "BD"})
	testkit.Status(t, signup, 201)
	sess := testkit.JSON[struct {
		AccessToken string `json:"access_token"`
		Tenant      struct {
			ID uuid.UUID `json:"id"`
		} `json:"tenant"`
	}](t, signup)
	tid, owner := sess.Tenant.ID, sess.AccessToken
	settle := func() {
		for i := 0; i < 10; i++ {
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

	// a stocked product and the merchant's own bKash enabled (simulator)
	if _, err := env.Deps.Platform.Registry.Invoke(ctx, module.ActionCall{Key: stock.ActionProvision, TenantID: &tid, Actor: audit.System("test")}, nil); err != nil {
		t.Fatal(err)
	}
	prod := testkit.JSON[struct {
		ID uuid.UUID `json:"id"`
	}](t, call("POST", "/v1/stock/products", owner, map[string]any{"sku": "DT-PAY-1", "name": "Jamdani Saree", "list_price_minor": 250000,
		"cost_minor": 100000}, 201))
	warehouses := testkit.JSON[struct {
		Data []struct {
			ID uuid.UUID `json:"id"`
		} `json:"data"`
	}](t, call("GET", "/v1/stock/warehouses", owner, nil, 200))
	call("POST", "/v1/stock/moves", owner, map[string]any{"kind": "receipt", "ref": "RCPT-PAY-1", "lines": []map[string]any{{"product_id": prod.ID,
		"qty": 5, "warehouse_id": warehouses.Data[0].ID, "unit_cost_minor": 100000}}}, 201)
	call("POST", "/v1/payments/providers/bkash/enable", owner, nil, 200)
	inv := ports.MustGet[contracts.Inventory](env.Deps.Ports)
	orders := ports.MustGet[contracts.Orders](env.Deps.Ports)

	// the page offers cash on delivery and bKash now (Bangladesh pack)
	_, tok, err := ports.MustGet[contracts.Links](env.Deps.Ports).IssueOrderLink(ctx, tid, contracts.LinkInput{Purpose: contracts.LinkCheckout,
		Channel: contracts.ChannelMessenger, Cart: []contracts.CartLine{{ProductID: prod.ID, Qty: qty.Int(1)}}})
	if err != nil {
		t.Fatal(err)
	}
	page := testkit.JSON[checkout.PublicLink](t, call("GET", "/public/v1/checkout/links/"+tok, "", nil, 200))
	var methods []string
	for _, o := range page.Payment.Options {
		methods = append(methods, o.Method)
	}
	// Bangladesh: cash on delivery (default), bKash and Nagad — both first-class (founders' decision 2026-12-02)
	if strings.Join(methods, ",") != "cod,online:bkash,online:nagad" || page.Payment.Default != "cod" {
		t.Fatalf("payment options = %v", methods)
	}

	// submit: a draft holding the stock, and the bKash TEST page to pay on
	res := testkit.JSON[checkout.SubmitResult](t, call("POST", "/public/v1/checkout/links/"+tok+"/submit", "", map[string]any{"name": "Nusrat Jahan",
		"phone": "01712345678", "address": map[string]any{"line1": "House 12, Road 5", "area": "Dhanmondi", "district": "Dhaka"},
		"payment_method": "online:bkash"}, 201))
	i := strings.Index(res.NextAction.PaymentURL, payment.SimPagePath)
	if res.Status != contracts.StatusDraft || res.NextAction.Type != checkout.NextPayOnline || i < 0 {
		t.Fatalf("submit = %+v", res)
	}
	if a, _ := inv.Available(ctx, tid, prod.ID, nil); a != qty.Int(4) {
		t.Fatalf("available while paying = %s, want 4 (held)", a)
	}
	settle()
	var orderID uuid.UUID
	if err := env.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT order_id FROM checkout.online_payments`).Scan(&orderID)
	}); err != nil {
		t.Fatal(err)
	}
	if o, _ := orders.GetOrder(ctx, tid, orderID); o.Status != contracts.StatusDraft || o.Totals.Paid.Minor != 0 {
		t.Fatalf("before paying: %s paid %d", o.Status, o.Totals.Paid.Minor)
	}

	// the customer approves on the TEST page: payments pulls, captures and publishes; everything else follows events
	call("POST", "/public/v1/payments/sim/"+res.NextAction.PaymentURL[i+len(payment.SimPagePath):]+"/complete", "", map[string]string{"outcome": "approve"}, 200)
	settle()
	o, err := orders.GetOrder(ctx, tid, orderID)
	if err != nil {
		t.Fatal(err)
	}
	if o.Status == contracts.StatusDraft || o.Status == contracts.StatusAdvanceRequired || o.Status == contracts.StatusVoiceConfirming ||
		o.Status == contracts.StatusCancelled || o.Totals.Paid.Minor != o.Totals.Total.Minor || o.Totals.Due.Minor != 0 || o.PaymentMethod != "prepaid" {
		t.Fatalf("after paying: %s paid %d/%d due %d method %s", o.Status, o.Totals.Paid.Minor, o.Totals.Total.Minor, o.Totals.Due.Minor, o.PaymentMethod)
	}
	detail := testkit.JSON[sales.Order](t, call("GET", "/v1/sales/orders/"+orderID.String(), owner, nil, 200))
	approved := false
	for _, h := range detail.History {
		if h.ToStatus == contracts.StatusReadyForDispatch && strings.Contains(h.Reason, "auto-approved") && strings.Contains(h.Reason, "fully prepaid") {
			approved = true
		}
	}
	if !approved || detail.RiskDecision != string(contracts.DecisionAutoApprove) {
		t.Fatalf("shield did not approve as prepaid: decision %q history %+v", detail.RiskDecision, detail.History)
	}
	// the stock hold became the order's (no expiry) and was not taken twice
	if a, _ := inv.Available(ctx, tid, prod.ID, nil); a != qty.Int(4) {
		t.Fatalf("available after confirm = %s, want 4", a)
	}
	// checkout: paid, nothing left to do
	st := testkit.JSON[checkout.PublicStatus](t, call("GET", "/public/v1/checkout/orders/"+res.PublicStatusToken+"/status", "", nil, 200))
	if st.Payment == nil || st.Payment.State != checkout.OnlinePaid || st.NextAction.Type != checkout.NextNone || st.Totals.DueMinor != 0 {
		t.Fatalf("status = %+v (payment %+v)", st.NextAction, st.Payment)
	}
	// books: bKash wallet against customer advances, trial balance balanced
	var wallet, advances, dr, cr int64
	if err := env.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT coalesce(sum(l.debit_minor - l.credit_minor) FILTER (WHERE a.code = '1150'), 0),
			coalesce(sum(l.credit_minor - l.debit_minor) FILTER (WHERE a.code = '2310'), 0), coalesce(sum(l.debit_minor), 0), coalesce(sum(l.credit_minor), 0)
			FROM books.journal_lines l JOIN books.accounts a ON a.id = l.account_id`).Scan(&wallet, &advances, &dr, &cr); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if wallet != o.Totals.Total.Minor || advances != o.Totals.Total.Minor || dr != cr {
		t.Fatalf("books: wallet %d advances %d (total %d), debits %d credits %d", wallet, advances, o.Totals.Total.Minor, dr, cr)
	}
	tb := testkit.JSON[struct {
		Balanced bool `json:"balanced"`
	}](t, call("GET", "/v1/books/reports/trial-balance", owner, nil, 200))
	if !tb.Balanced {
		t.Fatal("trial balance not balanced")
	}
	// pulse: the provider's real fee (simulator bKash 1.5 %) is the order's gateway fee
	attempts, err := ports.MustGet[contracts.Payments](env.Deps.Ports).AttemptsFor(ctx, tid, "sales.order", orderID)
	if err != nil || len(attempts) != 1 || attempts[0].Fee == nil {
		t.Fatalf("attempts %+v %v", attempts, err)
	}
	econ := testkit.JSON[struct {
		GatewayFeeMinor int64 `json:"gateway_fee_minor"`
	}](t, call("GET", "/v1/pulse/orders/"+orderID.String()+"/economics", owner, nil, 200))
	if econ.GatewayFeeMinor != attempts[0].Fee.Minor {
		t.Fatalf("pulse gateway fee %d, provider fee %d", econ.GatewayFeeMinor, attempts[0].Fee.Minor)
	}
	// no shield advance was ever requested for this order
	var advanceRows int
	if err := env.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM shield.advance_payments WHERE order_id = $1`, orderID).Scan(&advanceRows)
	}); err != nil {
		t.Fatal(err)
	}
	if advanceRows != 0 {
		t.Fatalf("shield requested %d advance payments for a prepaid order", advanceRows)
	}

	// the order is delivered, then returned in part: the refund goes back through payments (the simulator refunds),
	// sales' paid drops, books pays the return's credit note from the bKash wallet and stays balanced
	cur := testkit.JSON[sales.Order](t, call("GET", "/v1/sales/orders/"+orderID.String(), owner, nil, 200))
	for _, to := range []contracts.OrderStatus{contracts.StatusDispatched, contracts.StatusDelivered} {
		if cur.Status == to || (to == contracts.StatusDispatched && cur.Status == contracts.StatusDelivered) {
			continue
		}
		call("POST", "/v1/sales/orders/"+orderID.String()+"/transition", owner, map[string]any{"to": to, "reason": "test"}, 200)
		settle()
		cur = testkit.JSON[sales.Order](t, call("GET", "/v1/sales/orders/"+orderID.String(), owner, nil, 200))
	}
	ret := testkit.JSON[sales.Return](t, call("POST", "/v1/sales/returns", owner, map[string]any{"order_id": orderID, "refund_minor": 100000,
		"reason": "colour not as shown"}, 201))
	call("POST", "/v1/sales/returns/"+ret.ID.String()+"/receive", owner, map[string]any{}, 200)
	call("POST", "/v1/sales/returns/"+ret.ID.String()+"/refund", owner, map[string]any{}, 200)
	settle()
	after := testkit.JSON[sales.Order](t, call("GET", "/v1/sales/orders/"+orderID.String(), owner, nil, 200))
	if after.PaidMinor != o.Totals.Total.Minor-100000 {
		t.Fatalf("paid after the online refund = %d, want %d", after.PaidMinor, o.Totals.Total.Minor-100000)
	}
	attempts, _ = ports.MustGet[contracts.Payments](env.Deps.Ports).AttemptsFor(ctx, tid, "sales.order", orderID)
	if attempts[0].AmountRefunded.Minor != 100000 {
		t.Fatalf("refunded at the provider = %d", attempts[0].AmountRefunded.Minor)
	}
	tb = testkit.JSON[struct {
		Balanced bool `json:"balanced"`
	}](t, call("GET", "/v1/books/reports/trial-balance", owner, nil, 200))
	if !tb.Balanced {
		t.Fatal("trial balance not balanced after the refund")
	}
	if err := env.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT coalesce(sum(l.debit_minor - l.credit_minor) FILTER (WHERE a.code = '1150'), 0)
			FROM books.journal_lines l JOIN books.accounts a ON a.id = l.account_id`).Scan(&wallet)
	}); err != nil {
		t.Fatal(err)
	}
	if wallet != o.Totals.Total.Minor-100000 {
		t.Fatalf("bKash wallet after the refund = %d", wallet)
	}
	_ = json.Marshal
}
