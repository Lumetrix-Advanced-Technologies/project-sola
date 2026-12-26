package wallet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// BUG-0501: contract tests of the bKash tokenized checkout v2 client (bkash_v2.go). fakeBkashV2 answers what bKash's
// public v2 pages (developer.bka.sh, dated 2026-09-29) document for each call: the paths under
// /v2/tokenized-checkout, the headers (username / password on the token calls; Authorization = the id_token, no
// "Bearer ", and X-App-Key on the rest), the request bodies (paymentId, trxId, refundAmount…) and the answers, taken
// from the pages' samples (paymentId / bkashURL / trxId, Initiated → Completed, the externalCode / errorMessageEn
// error envelope). Capture and void are NOT on the public pages: their paths and bodies here are the adapter's
// assumption (bkV2Capture / bkV2Void), marked UNCONFIRMED until the sandbox run (kb/runbooks/accounts-and-secrets.md).
type fakeBkashV2 struct {
	t  *testing.T
	mu sync.Mutex

	grants, refreshes int
	calls             []string
	payments          map[string]*fakeV2Payment
	seq               int

	refreshFails bool                         // the refresh call answers bKash's 9999 (a fresh grant follows)
	refreshDown  bool                         // the refresh call answers HTTP 503 (no grant may follow)
	answer       map[string]func() (int, any) // path → a canned answer instead of the normal one
	dropOnce     map[string]bool              // path → execute the call, then drop the connection unanswered, once
}

type fakeV2Payment struct {
	id, invoice, intent, payer, status, trx string
	amount, captured                        string
	approved                                bool
	refunds                                 []map[string]string
}

func newFakeBkashV2(t *testing.T) (*fakeBkashV2, *httptest.Server) {
	f := &fakeBkashV2{t: t, payments: map[string]*fakeV2Payment{}, answer: map[string]func() (int, any){}, dropOnce: map[string]bool{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeBkashV2) approve(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.payments[id].approved = true
}

func (f *fakeBkashV2) paths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeBkashV2) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/v2/tokenized-checkout")
	f.calls = append(f.calls, path)
	reply := func(code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	fail := func(code, msg string) { // the documented v2 error envelope (HTTP 200 in the samples)
		reply(200, map[string]any{"internalCode": "x", "externalCode": code, "errorMessageEn": msg, "errorMessageBn": nil})
	}
	if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
		f.t.Errorf("%s %s: method / content type %q", r.Method, path, r.Header.Get("Content-Type"))
	}
	var in map[string]string
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		f.t.Errorf("%s: body is not a JSON object of strings: %v", path, err)
	}
	switch path {
	case "/auth/grant-token", "/auth/refresh-token":
		if r.Header.Get("username") != "sandboxTokenizedUser02" || r.Header.Get("password") != "pw-v2" ||
			in["app_key"] != "ak-v2" || in["app_secret"] != "as-v2" {
			reply(200, map[string]any{"statusCode": "9999", "statusMessage": "Invalid or unrecognized access credentials."})
			return
		}
		if path == "/auth/refresh-token" {
			f.refreshes++
			if f.refreshDown {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			if f.refreshFails || in["refresh_token"] != fmt.Sprintf("RT%d", f.grants+f.refreshes-1) {
				reply(200, map[string]any{"statusCode": "9999", "statusMessage": "System error"})
				return
			}
		} else {
			f.grants++
		}
		n := f.grants + f.refreshes
		// expires_in is "string" in the field table and a number in the sample: both are read
		reply(200, map[string]any{"statusCode": "0000", "statusMessage": "Successful", "token_type": "Bearer",
			"id_token": fmt.Sprintf("IDT%d", n), "refresh_token": fmt.Sprintf("RT%d", n), "expires_in": 3600})
		return
	}
	if !strings.HasPrefix(r.Header.Get("Authorization"), "IDT") || strings.HasPrefix(r.Header.Get("Authorization"), "Bearer") ||
		r.Header.Get("X-App-Key") != "ak-v2" {
		f.t.Errorf("%s: auth headers %q / %q", path, r.Header.Get("Authorization"), r.Header.Get("X-App-Key"))
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if a, ok := f.answer[path]; ok {
		code, v := a()
		reply(code, v)
		return
	}
	p := f.payments[in["paymentId"]]
	if path != "/payment/create" && p == nil {
		fail("2002", "Invalid Payment ID")
		return
	}
	if f.dropOnce[path] { // bKash executes it, the answer never arrives
		defer func() {
			if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
				_ = conn.Close()
			}
		}()
		delete(f.dropOnce, path)
		reply = func(int, any) {}
	}
	switch path {
	case "/payment/create":
		for _, k := range []string{"payerReference", "callbackURL", "amount", "currency", "intent", "merchantInvoiceNumber"} {
			if in[k] == "" {
				f.t.Errorf("create: %s is mandatory (%+v)", k, in)
			}
		}
		if in["intent"] != "sale" && in["intent"] != "authorization" {
			fail("2008", "Invalid intent")
			return
		}
		f.seq++
		id := fmt.Sprintf("TR0011v2%04d", f.seq)
		f.payments[id] = &fakeV2Payment{id: id, invoice: in["merchantInvoiceNumber"], intent: in["intent"], payer: in["payerReference"],
			status: "Initiated", amount: in["amount"]}
		reply(200, map[string]any{"paymentId": id, "bkashURL": "https://sandbox.payment.bkash.com/?paymentId=" + id + "&mode=0011&apiVersion=v2/",
			"callbackURL": in["callbackURL"], "successCallbackURL": in["callbackURL"] + "?paymentID=" + id + "&status=success&signature=s1",
			"amount": in["amount"], "intent": in["intent"], "currency": in["currency"], "paymentCreateTime": "2026-09-20T12:31:28:970 GMT+0600",
			"transactionStatus": "Initiated", "merchantInvoiceNumber": in["merchantInvoiceNumber"], "signature": "s1"})
	case "/payment/execute":
		switch {
		case p.status != "Initiated":
			fail("2062", "The payment has already been completed")
		case !p.approved: // bKash: one execute per paymentId, whatever the result
			p.status = "Failed"
			fail("2056", "Invalid Payment State")
		default:
			p.trx = "DIK" + p.id[len(p.id)-4:]
			p.status = "Completed"
			if p.intent == "authorization" {
				p.status = "Authorized"
			}
			reply(200, map[string]any{"paymentId": p.id, "trxId": p.trx, "transactionStatus": p.status, "amount": p.amount, "currency": "BDT",
				"intent": p.intent, "paymentExecuteTime": "2026-09-20T12:34:11:929 GMT+0600", "merchantInvoiceNumber": p.invoice,
				"payerType": "Customer", "payerReference": p.payer, "payerAccount": "01770618575", "maxRefundableAmount": p.amount})
		}
	case "/query/payment":
		ver := "Incomplete"
		if p.approved {
			ver = "Complete"
		}
		out := map[string]any{"paymentId": p.id, "verificationStatus": ver, "payerReference": p.payer, "payerType": "Customer",
			"paymentCreateTime": "2026-09-20T14:36:43:885 GMT+0600", "amount": p.amount, "currency": "BDT", "intent": p.intent,
			"merchantInvoice": p.invoice, "transactionStatus": p.status, "maxRefundableAmount": p.amount}
		if p.trx != "" {
			out["trxId"], out["payerAccount"] = p.trx, "01770618575"
		}
		if p.captured != "" {
			out["capturedAmount"] = p.captured
		}
		reply(200, out)
	case "/payment/capture": // UNCONFIRMED path and body
		if p.status != "Authorized" {
			fail("2119", "The authorized payment has already been processed")
			return
		}
		p.status, p.captured = "Completed", p.amount
		if in["amount"] != "" {
			p.captured = in["amount"]
		}
		reply(200, map[string]any{"paymentId": p.id, "trxId": p.trx, "transactionStatus": "Completed", "amount": p.amount,
			"capturedAmount": p.captured, "currency": "BDT", "intent": p.intent, "merchantInvoiceNumber": p.invoice})
	case "/payment/void": // UNCONFIRMED path and body
		if p.status != "Authorized" {
			fail("2119", "The authorized payment has already been processed")
			return
		}
		p.status = "Voided"
		reply(200, map[string]any{"paymentId": p.id, "trxId": p.trx, "transactionStatus": "Voided", "amount": p.amount, "currency": "BDT",
			"intent": p.intent, "merchantInvoiceNumber": p.invoice})
	case "/refund/payment/transaction":
		for _, k := range []string{"paymentId", "refundAmount", "sku", "reason", "trxId"} {
			if in[k] == "" {
				f.t.Errorf("refund: %s is mandatory (%+v)", k, in)
			}
		}
		if in["trxId"] != p.trx || p.status != "Completed" {
			fail("2077", "Invalid TrxID")
			return
		}
		r := map[string]string{"refundTrxId": fmt.Sprintf("RFD%d", len(p.refunds)+1), "refundTransactionStatus": "Completed",
			"refundAmount": in["refundAmount"], "completedTime": "2026-09-20T14:47:03:555 GMT+0600"}
		p.refunds = append(p.refunds, r)
		reply(200, map[string]any{"originalTrxId": p.trx, "refundTrxId": r["refundTrxId"], "refundTransactionStatus": "Completed",
			"originalTrxAmount": p.amount, "refundAmount": in["refundAmount"], "currency": "BDT", "completedTime": r["completedTime"],
			"sku": in["sku"], "reason": in["reason"]})
	case "/refund/payment/status":
		if in["trxId"] != p.trx {
			fail("3045", "Invalid TrxID")
			return
		}
		list := []map[string]string{}
		list = append(list, p.refunds...)
		reply(200, map[string]any{"originalTrxId": p.trx, "originalTrxAmount": p.amount, "originalTrxCompletedTime": "2026-09-20T14:39:02:266 GMT+0600",
			"refundTransactions": list})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

var v2Creds = map[string]string{"app_key": "ak-v2", "app_secret": "as-v2", "username": "sandboxTokenizedUser02", "password": "pw-v2",
	"api_version": BkashAPIV2}

func newV2(t *testing.T, srv *httptest.Server, clk clock.Clock) Provider {
	t.Helper()
	f, ok := Adapters.Lookup("bkash")
	if !ok {
		t.Fatal("bkash not registered")
	}
	creds := map[string]string{"base_url": srv.URL + "/v2/tokenized-checkout"}
	for k, v := range v2Creds {
		creds[k] = v
	}
	p, err := f(ikit.Config{Name: "bkash", Credentials: creds, HTTP: srv.Client(), Clock: clk})
	must.NoErr(t, err)
	if _, ok := p.(*bkashV2); !ok {
		t.Fatalf("api_version v2 built %T", p)
	}
	return p
}

// BUG-0501: the credential api_version picks the client; v1.2.0-beta stays the default, and a version that does not
// match the base URL is refused instead of calling the wrong API.
func TestBkashAPIVersionSelectsTheClient(t *testing.T) {
	f, _ := Adapters.Lookup("bkash")
	base := map[string]string{"app_key": "a", "app_secret": "b", "username": "u", "password": "p"}
	with := func(kv ...string) map[string]string {
		m := map[string]string{}
		for k, v := range base {
			m[k] = v
		}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return m
	}
	for name, c := range map[string]struct {
		creds map[string]string
		v2    bool
		ok    bool
	}{
		"default":           {with(), false, true},
		"v1 named":          {with("api_version", BkashAPIV1), false, true},
		"v2":                {with("api_version", BkashAPIV2), true, true},
		"v2 on a v1 URL":    {with("api_version", BkashAPIV2, "base_url", "https://tokenized.sandbox.bka.sh/v1.2.0-beta"), false, false},
		"unknown version":   {with("api_version", "v3"), false, false},
		"v2 missing secret": {map[string]string{"app_key": "a", "username": "u", "password": "p", "api_version": BkashAPIV2}, false, false},
	} {
		p, err := f(ikit.Config{Name: "bkash", Credentials: c.creds})
		if (err == nil) != c.ok {
			t.Fatalf("%s: %v", name, err)
		}
		if err != nil {
			continue
		}
		if _, isV2 := p.(*bkashV2); isV2 != c.v2 {
			t.Fatalf("%s: built %T", name, p)
		}
		if c.v2 && p.(*bkashV2).base != BkashV2ProductionURL {
			t.Fatalf("%s: default base %s", name, p.(*bkashV2).base)
		}
	}
}

// BUG-0501: a sale on v2: create (intent sale, the documented body), the payer approves on bKash's page, execute
// completes it (trxId, payerAccount), and the query reads it back.
func TestBkashV2SaleContract(t *testing.T) {
	f, srv := newFakeBkashV2(t)
	p := newV2(t, srv, clock.NewFixed(time.Date(2026, 12, 18, 4, 0, 0, 0, time.UTC)))
	ctx := context.Background()
	pay, err := p.CreatePayment(ctx, PaymentRequest{IdempotencyKey: "k1", MerchantRef: "attempt-1", AmountMinor: 290, Currency: "BDT",
		PayerPhone: "+8801770618575", CallbackURL: "https://api.example.test/public/v1/payments/return/x"})
	if err != nil || pay.Status != StatusInitiated || pay.ID != "TR0011v20001" || !strings.Contains(pay.RedirectURL, "apiVersion=v2") ||
		pay.AmountMinor != 290 || pay.Intent != IntentSale || pay.MerchantRef != "attempt-1" {
		t.Fatalf("create: %+v %v", pay, err)
	}
	if got := f.payments[pay.ID]; got.payer != "01770618575" || got.amount != "2.90" || got.invoice != "attempt-1" {
		t.Fatalf("create body: %+v", got)
	}
	q, err := p.Verify(ctx, pay.ID)
	if err != nil || q.Status != StatusInitiated || !q.AwaitingPayer {
		t.Fatalf("query before the payer approved: %+v %v", q, err)
	}
	f.approve(pay.ID)
	q, _ = p.Verify(ctx, pay.ID)
	if q.AwaitingPayer {
		t.Fatalf("an approved payment still awaits the payer: %+v", q)
	}
	done, err := p.ExecutePayment(ctx, pay.ID)
	if err != nil || done.Status != StatusCompleted || done.TrxID != "DIK0001" || done.PayerPhone != "01770618575" || done.AmountMinor != 290 ||
		done.CompletedAt == nil {
		t.Fatalf("execute: %+v %v", done, err)
	}
	// executed already (2062): the query is authoritative, never an error
	again, err := p.ExecutePayment(ctx, pay.ID)
	if err != nil || again.Status != StatusCompleted || again.TrxID != "DIK0001" {
		t.Fatalf("a second execute: %+v %v", again, err)
	}
	if _, err := p.Verify(ctx, "TR0011nope"); !apperr.IsNotFound(err) {
		t.Fatalf("an unknown paymentId (2002): %v", err)
	}
	if n := f.grants; n != 1 {
		t.Fatalf("%d token grants for one process (bKash allows two an hour)", n)
	}
}

// BUG-0501: Auth & Capture: an authorisation executes into a hold (Authorized), is captured once (in part here: the
// rest goes back to the payer) and a second capture (2119) is settled by the query; another hold is voided.
func TestBkashV2AuthCaptureVoidContract(t *testing.T) {
	f, srv := newFakeBkashV2(t)
	p := newV2(t, srv, clock.NewFixed(time.Date(2026, 12, 18, 4, 0, 0, 0, time.UTC)))
	hc, ok := p.(HoldCapturer)
	if !ok {
		t.Fatal("the v2 client must implement HoldCapturer")
	}
	ctx := context.Background()
	hold := func(ref string) string {
		pay, err := p.CreatePayment(ctx, PaymentRequest{MerchantRef: ref, AmountMinor: 2000, Currency: "BDT", CallbackURL: "https://cb.example.test/r",
			Intent: IntentAuthorization})
		if err != nil || pay.Intent != IntentAuthorization {
			t.Fatalf("create authorisation: %+v %v", pay, err)
		}
		f.approve(pay.ID)
		held, err := p.ExecutePayment(ctx, pay.ID)
		if err != nil || held.Status != StatusAuthorized || held.TrxID == "" {
			t.Fatalf("execute authorisation: %+v %v", held, err)
		}
		return pay.ID
	}
	id := hold("attempt-hold")
	got, err := hc.CapturePayment(ctx, id, 1500)
	if err != nil || got.Status != StatusCompleted || got.CapturedMinor != 1500 || got.AmountMinor != 2000 {
		t.Fatalf("partial capture: %+v %v", got, err)
	}
	if f.payments[id].captured != "15.00" {
		t.Fatalf("capture body: %+v", f.payments[id])
	}
	again, err := hc.CapturePayment(ctx, id, 0)
	if err != nil || again.Status != StatusCompleted || again.CapturedMinor != 1500 {
		t.Fatalf("a second capture (2119 → query): %+v %v", again, err)
	}
	id2 := hold("attempt-void")
	v, err := hc.VoidPayment(ctx, id2)
	if err != nil || v.Status != StatusVoided {
		t.Fatalf("void: %+v %v", v, err)
	}
	if v, err := hc.VoidPayment(ctx, id2); err != nil || v.Status != StatusVoided {
		t.Fatalf("a second void (processed → query): %+v %v", v, err)
	}
	if _, err := p.CreatePayment(ctx, PaymentRequest{MerchantRef: "x", AmountMinor: 100, CallbackURL: "https://cb.example.test/r", Intent: "recurring"}); err == nil {
		t.Fatal("an unknown intent must be refused before calling bKash")
	}
}

// BUG-0501: refunds on v2 (refundAmount, trxId from the query, the payment's sku) and Refund Status (every refund made
// on the payment), the documented refund error codes, and a refund whose answer is lost after bKash executed it
// (never retryable: BUG-1002).
func TestBkashV2RefundContract(t *testing.T) {
	f, srv := newFakeBkashV2(t)
	p := newV2(t, srv, clock.NewFixed(time.Date(2026, 12, 18, 4, 0, 0, 0, time.UTC)))
	ctx := context.Background()
	pay, _ := p.CreatePayment(ctx, PaymentRequest{MerchantRef: "attempt-r", AmountMinor: 2000, CallbackURL: "https://cb.example.test/r"})
	f.approve(pay.ID)
	if _, err := p.ExecutePayment(ctx, pay.ID); err != nil {
		t.Fatal(err)
	}
	r, err := p.Refund(ctx, RefundRequest{PaymentID: pay.ID, AmountMinor: 1000, Reason: "Wrong Product Received", SKU: "order_prepayment"})
	if err != nil || r.Status != StatusCompleted || r.ID != "RFD1" || r.AmountMinor != 1000 || r.PaymentID != pay.ID {
		t.Fatalf("refund: %+v %v", r, err)
	}
	lister, ok := p.(RefundLister)
	if !ok {
		t.Fatal("the v2 client must implement RefundLister")
	}
	f.dropOnce["/refund/payment/transaction"] = true
	if _, err := p.Refund(ctx, RefundRequest{PaymentID: pay.ID, AmountMinor: 500, Reason: "x"}); !errors.Is(err, ErrRefundOutcomeUnknown) ||
		errors.Is(err, ikit.ErrUnavailable) {
		t.Fatalf("a refund whose answer was lost: %v", err)
	}
	list, err := lister.Refunds(ctx, pay.ID, "DIK0001")
	if err != nil || len(list) != 2 || list[1].ID != "RFD2" || list[1].AmountMinor != 500 || list[1].Status != StatusCompleted ||
		!list[1].At.Equal(time.Date(2026, 9, 20, 8, 47, 3, 0, time.UTC)) {
		t.Fatalf("refund status: %+v %v", list, err)
	}
	f.answer["/refund/payment/transaction"] = func() (int, any) {
		return 200, map[string]any{"internalCode": "x", "externalCode": "2071", "errorMessageEn": "Refund after 60 days not allowed"}
	}
	if _, err := p.Refund(ctx, RefundRequest{PaymentID: pay.ID, AmountMinor: 100}); apperr.From(err).Code != "refund_window_closed" {
		t.Fatalf("2071: %v", err)
	}
	f.answer["/refund/payment/transaction"] = func() (int, any) {
		return 400, map[string]any{"internalCode": "refund_amount_exceed_payment_amount", "externalCode": "2072", "errorMessageEn": "Refund amount not valid"}
	}
	if _, err := p.Refund(ctx, RefundRequest{PaymentID: pay.ID, AmountMinor: 99999}); apperr.From(err).Code != "wallet_rejected" ||
		apperr.From(err).Meta["provider_code"] != "2072" {
		t.Fatalf("2072 on a 4xx: %v", err)
	}
}

// BUG-0501: v2's answers that are not a result: maintenance (503) and gateway errors are outages (retryable), an
// answer to execute that never arrives is settled by the query (bKash's documented fallback), and an error envelope is
// a final refusal.
func TestBkashV2Outages(t *testing.T) {
	f, srv := newFakeBkashV2(t)
	p := newV2(t, srv, clock.NewFixed(time.Date(2026, 12, 18, 4, 0, 0, 0, time.UTC)))
	ctx := context.Background()
	pay, _ := p.CreatePayment(ctx, PaymentRequest{MerchantRef: "attempt-o", AmountMinor: 500, CallbackURL: "https://cb.example.test/r"})
	f.approve(pay.ID)
	f.dropOnce["/payment/execute"] = true
	done, err := p.ExecutePayment(ctx, pay.ID)
	if err != nil || done.Status != StatusCompleted {
		t.Fatalf("an execute without an answer, settled by the query: %+v %v", done, err)
	}
	f.answer["/query/payment"] = func() (int, any) {
		return 200, map[string]any{"externalCode": "503", "errorMessageEn": "System is undergoing maintenance. Please try again later"}
	}
	if _, err := p.Verify(ctx, pay.ID); !errors.Is(err, ikit.ErrUnavailable) || maybeSent(err) {
		t.Fatalf("maintenance: %v", err)
	}
	f.answer["/query/payment"] = func() (int, any) { return 502, map[string]any{"message": "Bad Gateway"} }
	if _, err := p.Verify(ctx, pay.ID); !errors.Is(err, ikit.ErrUnavailable) {
		t.Fatalf("a gateway error: %v", err)
	}
	f.answer["/payment/create"] = func() (int, any) {
		return 200, map[string]any{"internalCode": "invalid_currency", "externalCode": "2007", "errorMessageEn": "Invalid currency."}
	}
	if _, err := p.CreatePayment(ctx, PaymentRequest{MerchantRef: "x", AmountMinor: 100, CallbackURL: "https://cb.example.test/r"}); apperr.From(err).Code != "wallet_rejected" ||
		apperr.From(err).Meta["provider_code"] != "2007" {
		t.Fatalf("2007: %v", err)
	}
}

// BUG-0501: bKash allows Grant and Refresh Token at most twice an hour (more blocks the app for an hour): the id_token
// is kept for the process, renewed with the refresh token before it expires, and a fresh grant is asked for only when
// the refresh is refused, never when bKash is unreachable.
func TestBkashV2TokenLifecycle(t *testing.T) {
	f, srv := newFakeBkashV2(t)
	clk := clock.NewFixed(time.Date(2026, 12, 18, 4, 0, 0, 0, time.UTC))
	p := newV2(t, srv, clk)
	ctx := context.Background()
	pay, err := p.CreatePayment(ctx, PaymentRequest{MerchantRef: "attempt-t", AmountMinor: 100, CallbackURL: "https://cb.example.test/r"})
	must.NoErr(t, err)
	for range 3 {
		_, _ = p.Verify(ctx, pay.ID)
	}
	if f.grants != 1 || f.refreshes != 0 {
		t.Fatalf("grants %d refreshes %d", f.grants, f.refreshes)
	}
	clk.Advance(56 * time.Minute) // past the renewal point (5 minutes before the hour)
	if _, err := p.Verify(ctx, pay.ID); err != nil || f.grants != 1 || f.refreshes != 1 {
		t.Fatalf("renewal: grants %d refreshes %d %v", f.grants, f.refreshes, err)
	}
	clk.Advance(56 * time.Minute)
	f.refreshDown = true
	if _, err := p.Verify(ctx, pay.ID); !errors.Is(err, ikit.ErrUnavailable) || f.grants != 1 {
		t.Fatalf("an unreachable refresh must not spend a grant: grants %d %v", f.grants, err)
	}
	f.refreshDown, f.refreshFails = false, true
	if _, err := p.Verify(ctx, pay.ID); err != nil || f.grants != 2 {
		t.Fatalf("a refused refresh: grants %d %v", f.grants, err)
	}
	// the fake refuses other credentials: a grant failure is a configuration problem, not an outage
	bad := map[string]string{"base_url": srv.URL + "/v2/tokenized-checkout", "app_key": "ak-v2", "app_secret": "wrong", "username": "sandboxTokenizedUser02",
		"password": "pw-v2", "api_version": BkashAPIV2}
	fac, _ := Adapters.Lookup("bkash")
	q, _ := fac(ikit.Config{Name: "bkash", Credentials: bad, HTTP: srv.Client(), Clock: clk})
	if _, err := q.Verify(ctx, pay.ID); apperr.From(err).Code != "integration_not_configured" {
		t.Fatalf("a refused grant: %v", err)
	}
	for _, path := range f.paths() {
		if !strings.HasPrefix(path, "/auth/") && !strings.HasPrefix(path, "/payment/") && !strings.HasPrefix(path, "/query/") {
			t.Fatalf("unexpected path %s", path)
		}
	}
}

// BUG-0501: the time format of v2's answers ("2026-09-20T14:47:03:555 GMT+0600", milliseconds after a colon; Refund
// Status leaves the zone out: Bangladesh time).
func TestParseBkashTime(t *testing.T) {
	want := time.Date(2026, 9, 20, 8, 47, 3, 0, time.UTC)
	for _, s := range []string{"2026-09-20T14:47:03:555 GMT+0600", "2026-09-20T14:47:03:000", "2026-09-20T14:47:03"} {
		if got := parseBkashTime(s); !got.Equal(want) {
			t.Fatalf("%q: %v", s, got)
		}
	}
	if !parseBkashTime("").IsZero() || !parseBkashTime("yesterday").IsZero() {
		t.Fatal("unreadable times must be zero")
	}
}

// BUG-0501: v2's transactionStatus spellings (documented: Initiated, Completed; the rest UNCONFIRMED until the sandbox
// run) and v1.2.0-beta's "Pending Authorized", which must keep the payment open (as on v1), never fail it.
func TestBkashV2StatusMap(t *testing.T) {
	for in, want := range map[string]string{
		"Initiated": StatusInitiated, "InProgress": StatusInitiated, "Pending Authorized": StatusInitiated,
		" Completed ": StatusCompleted, "Captured": StatusCompleted, "Authorized": StatusAuthorized, "Authorised": StatusAuthorized,
		"Voided": StatusVoided, "Released": StatusVoided, "Cancelled": StatusCancelled, "Expired": StatusExpired,
		"Refunded": StatusRefunded, "Declined": StatusFailed, "": StatusFailed,
	} {
		if got := bkashV2Status(in); got != want {
			t.Errorf("%q: %s, want %s", in, got, want)
		}
	}
}

// BUG-0501: v2's callback names the payment paymentId (v1: paymentID); both are read, and the result is a hint.
func TestBkashV2ParseWebhook(t *testing.T) {
	_, srv := newFakeBkashV2(t)
	p := newV2(t, srv, clock.NewFixed(time.Date(2026, 12, 18, 4, 0, 0, 0, time.UTC)))
	ev, err := p.ParseWebhook([]byte(`{"paymentId":"TR0011v20009","trxId":"DIK9","transactionStatus":"Authorized","amount":"20.00","merchantInvoiceNumber":"a-1"}`), nil)
	if err != nil || ev.PaymentID != "TR0011v20009" || ev.Status != StatusAuthorized || ev.TrxID != "DIK9" || ev.AmountMinor != 2000 || ev.MerchantRef != "a-1" {
		t.Fatalf("callback: %+v %v", ev, err)
	}
	if _, err := p.ParseWebhook([]byte(`{"trxId":"x"}`), nil); err == nil {
		t.Fatal("a callback without a paymentId must be refused")
	}
}
