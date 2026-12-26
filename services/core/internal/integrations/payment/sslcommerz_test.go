package payment

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// The SSLCommerz adapter (Bangladesh card contingency, D-585 / D-586) against a fake SSLCommerz server: request
// shapes (method, path, fields), verify-before-trust (only the query + Order Validation API capture; tran_id,
// currency and amount mismatches are refused), refunds (pending until the status query), the IPN signature filter and
// that credentials never leak through errors.

const (
	sslStore  = "owlt01"
	sslPasswd = "owlt01@ssl"
)

type sslReq struct {
	Method string
	Path   string
	Form   url.Values // POST body or GET query
}

// fakeSSL is a scriptable SSLCommerz: responses per operation, every request recorded.
type fakeSSL struct {
	mu       sync.Mutex
	reqs     []sslReq
	host     string
	session  map[string]any            // session answer (default SUCCESS with a page on the fake's own host)
	elements []map[string]any          // query by tran_id element[]
	valid    map[string]map[string]any // validation answers by val_id
	refund   map[string]any            // refund initiation answer
	rstatus  map[string]any            // refund status answer
	status   int                       // HTTP status override (0 = 200)
	connect  string                    // APIConnect of query answers ("" = DONE)
}

func (f *fakeSSL) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_ = r.ParseForm()
	form := r.Form
	if r.Method == http.MethodPost {
		form = r.PostForm
	}
	f.reqs = append(f.reqs, sslReq{Method: r.Method, Path: r.URL.Path, Form: form})
	if f.status != 0 {
		w.WriteHeader(f.status)
		return
	}
	if form.Get("store_id") != sslStore || form.Get("store_passwd") != sslPasswd {
		_ = json.NewEncoder(w).Encode(map[string]any{"APIConnect": "FAILED", "status": "FAILED"})
		return
	}
	conn := f.connect
	if conn == "" {
		conn = "DONE"
	}
	var out any
	switch {
	case r.URL.Path == sslSessionPath && r.Method == http.MethodPost:
		out = f.session
		if f.session == nil {
			out = map[string]any{"status": "SUCCESS", "sessionkey": "F298BC45B0688E02768900C4F6B28C8B",
				"GatewayPageURL": "http://" + f.host + "/gwprocess/v4/gw.php?Q=PAY&SESSIONKEY=F298BC45B0688E02768900C4F6B28C8B"}
		}
	case r.URL.Path == sslValidationPath && r.Method == http.MethodGet:
		v, ok := f.valid[form.Get("val_id")]
		if !ok {
			v = map[string]any{"status": "INVALID_TRANSACTION"}
		}
		out = v
	case r.URL.Path == sslQueryPath && r.Method == http.MethodGet && form.Get("tran_id") != "":
		els := []map[string]any{}
		for _, e := range f.elements {
			if e["tran_id"] == form.Get("tran_id") {
				els = append(els, e)
			}
		}
		out = map[string]any{"APIConnect": conn, "no_of_trans_found": len(els), "element": els}
	case r.URL.Path == sslQueryPath && r.Method == http.MethodGet && form.Get("bank_tran_id") != "":
		out = f.refund
	case r.URL.Path == sslQueryPath && r.Method == http.MethodGet && form.Get("refund_ref_id") != "":
		out = f.rstatus
	default:
		w.WriteHeader(http.StatusNotFound)
		return
	}
	_ = json.NewEncoder(w).Encode(out)
}

func (f *fakeSSL) requests() []sslReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sslReq(nil), f.reqs...)
}

func newFakeSSL(t *testing.T) (*fakeSSL, Provider) {
	t.Helper()
	f := &fakeSSL{valid: map[string]map[string]any{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	f.host = strings.TrimPrefix(srv.URL, "http://")
	p, err := newSSLCommerz(ikit.Config{Name: NameSSLCommerz, Clock: clock.NewFixed(time.Date(2026, 12, 3, 6, 0, 0, 0, time.UTC)),
		Credentials: map[string]string{CredStoreID: sslStore, CredStorePasswd: sslPasswd, CredBaseURL: srv.URL,
			CredIPNURL: "https://core.test/hooks/payments/sslcommerz", CredMultiCardName: SSLCommerzCardsOnly}})
	if err != nil {
		t.Fatal(err)
	}
	return f, p
}

// paid scripts one validated transaction of tranID for amount (paisa) with SSLCommerz's fee of feeMinor.
func (f *fakeSSL) paid(tranID, valID string, amount, feeMinor int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.elements = append(f.elements, map[string]any{"tran_id": tranID, "val_id": valID, "status": "VALID", "amount": formatBDT(amount)})
	f.valid[valID] = map[string]any{"status": "VALID", "tran_id": tranID, "val_id": valID, "amount": formatBDT(amount),
		"store_amount": formatBDT(amount - feeMinor), "currency": "BDT", "bank_tran_id": "BTX" + valID, "card_type": "VISA-Dutch Bangla",
		"card_no": "425272XXXXXX3456", "card_brand": "VISA", "card_issuer_country_code": "BD", "currency_type": "BDT",
		"currency_amount": formatBDT(amount), "risk_level": "0", "risk_title": "Safe", "tran_date": "2026-12-03 12:01:02", "APIConnect": "DONE"}
}

func sslPayReq(t *testing.T, attempt uuid.UUID, minor int64) PaymentRequest {
	t.Helper()
	return PaymentRequest{IdempotencyKey: key(t, PurposeOrderPrepayment, attempt.String(), 1, ""), TenantID: tenantA, Owner: OwnerPayments,
		Purpose: PurposeOrderPrepayment, Reference: attempt.String(), Amount: money.New(minor, "BDT"), Description: "Order SO-1, kurti",
		Payer: Payer{Name: "Rahim", Phone: "+8801712345678", Email: "rahim@shop.test"}, ReturnURL: "https://core.test/public/v1/payments/return/tok",
		CancelURL: "https://core.test/public/v1/payments/return/tok?cancelled=1"}
}

func TestSSLCommerzIdentifiersAndAmounts(t *testing.T) {
	for i := 0; i < 50; i++ {
		id := uuid.New()
		tr := SSLCommerzTranID(id)
		if len(tr) != 27 || len(tr) > 30 || tr[0] != 'S' {
			t.Fatalf("tran_id %q", tr)
		}
		back, ok := ParseSSLCommerzTranID(tr)
		if !ok || back != id {
			t.Fatalf("round trip %s → %s → %s", id, tr, back)
		}
	}
	for _, bad := range []string{"", "S", "X" + SSLCommerzTranID(uuid.New())[1:], SSLCommerzTranID(uuid.New()) + "0", "S0000000000000000000000000I"} {
		if _, ok := ParseSSLCommerzTranID(bad); ok {
			t.Fatalf("%q accepted as a tran_id", bad)
		}
	}
	if a, b := sslRefundTransID("k1"), sslRefundTransID("k1"); a != b || len(a) != 27 || a == sslRefundTransID("k2") {
		t.Fatalf("refund_trans_id %s %s", a, b)
	}
	for in, want := range map[string]int64{"100": 10000, "98.88": 9888, "103.00": 10300, "5.5": 550, "0.01": 1, "1250.0000": 125000} {
		if got, err := parseBDT(in); err != nil || got != want {
			t.Fatalf("parseBDT(%q) = %d, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "-1", "1.005", "1e3", "12,50", "abc", ".5"} {
		if _, err := parseBDT(bad); err == nil {
			t.Fatalf("parseBDT(%q) accepted", bad)
		}
	}
	if formatBDT(125000) != "1250.00" || formatBDT(550) != "5.50" || formatBDT(1) != "0.01" {
		t.Fatal("formatBDT")
	}
}

func TestSSLCommerzConstructorGates(t *testing.T) {
	base := map[string]string{CredStoreID: sslStore, CredStorePasswd: sslPasswd}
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
	cases := []struct {
		name  string
		creds map[string]string
		code  string
	}{
		{"no store", map[string]string{CredStorePasswd: sslPasswd}, "integration_not_configured"},
		{"no password", map[string]string{CredStoreID: sslStore}, "integration_not_configured"},
		{"live without the gate", with(CredMode, "live"), "payment_live_gated"},
		{"live host in test mode", with(CredBaseURL, SSLCommerzLiveURL), "integration_not_configured"},
		{"plain http live", with(CredMode, "live", CredLiveEnabled, "true", CredBaseURL, "http://securepay.sslcommerz.com"), "integration_not_configured"},
		{"bad mode", with(CredMode, "prod"), "integration_not_configured"},
		{"bad channel list", with(CredMultiCardName, "visacard;drop"), "integration_not_configured"},
	}
	for _, c := range cases {
		_, err := newSSLCommerz(ikit.Config{Name: NameSSLCommerz, Credentials: c.creds})
		if e, ok := apperr.As(err); !ok || e.Code != c.code {
			t.Fatalf("%s: %v", c.name, err)
		}
	}
	p, err := newSSLCommerz(ikit.Config{Name: NameSSLCommerz, Credentials: base})
	if err != nil || p.Mode() != ModeTest || p.(*sslcommerzProvider).base.String() != SSLCommerzSandboxURL {
		t.Fatalf("default sandbox: %v %+v", err, p)
	}
	p, err = newSSLCommerz(ikit.Config{Name: NameSSLCommerz, Credentials: with(CredMode, "live", CredLiveEnabled, "true")})
	if err != nil || p.Mode() != ModeLive || p.(*sslcommerzProvider).base.String() != SSLCommerzLiveURL {
		t.Fatalf("gated live: %v", err)
	}
	if f, ok := Adapters.Lookup(NameSSLCommerz); !ok || f == nil {
		t.Fatal("sslcommerz is registered")
	}
	caps, ok := CapabilitiesOf(NameSSLCommerz)
	if !ok || caps.AuthCapture || caps.Void || caps.Recurring || caps.SignedWebhooks || caps.ManualRefunds || !caps.RefundPartial ||
		!caps.HostedCheckout || !caps.ThreeDS || caps.Settlements || caps.Connect || !caps.SupportsCurrency("BDT") || caps.SupportsCurrency("USD") ||
		len(caps.Methods) != 1 || caps.Methods[0] != "card" {
		t.Fatalf("capabilities %+v", caps)
	}
	if !IsSecretKey(CredStorePasswd) || MaskCredentials(base)[CredStorePasswd] == sslPasswd {
		t.Fatal("store_passwd must be a masked secret")
	}
}

func TestSSLCommerzCreatePaymentRequestShape(t *testing.T) {
	ctx := context.Background()
	f, p := newFakeSSL(t)
	att := uuid.New()
	a, err := p.CreatePayment(ctx, sslPayReq(t, att, 125000))
	if err != nil {
		t.Fatal(err)
	}
	tr := SSLCommerzTranID(att)
	if a.ID != tr || a.PaymentID != tr || a.Status != StatusRequiresAction || a.NextAction.Type != NextActionRedirect ||
		!strings.Contains(a.NextAction.URL, "SESSIONKEY=") || a.Amount.Minor != 125000 || a.Metadata["sslcommerz_sessionkey"] == "" ||
		a.Metadata[MetaReference] != att.String() {
		t.Fatalf("attempt %+v", a)
	}
	rs := f.requests()
	if len(rs) != 1 || rs[0].Method != http.MethodPost || rs[0].Path != sslSessionPath {
		t.Fatalf("requests %+v", rs)
	}
	got := rs[0].Form
	want := map[string]string{"store_id": sslStore, "store_passwd": sslPasswd, "total_amount": "1250.00", "currency": "BDT", "tran_id": tr,
		"success_url": "https://core.test/public/v1/payments/return/tok", "fail_url": "https://core.test/public/v1/payments/return/tok",
		"cancel_url": "https://core.test/public/v1/payments/return/tok?cancelled=1", "ipn_url": "https://core.test/hooks/payments/sslcommerz",
		"multi_card_name": SSLCommerzCardsOnly, "emi_option": "0", "shipping_method": "NO", "num_of_item": "1", "product_name": "Order SO-1  kurti",
		"product_category": "general", "product_profile": "general", "cus_name": "Rahim", "cus_email": "rahim@shop.test",
		"cus_phone": "+8801712345678", "cus_country": "Bangladesh", "value_a": att.String()}
	for k, v := range want {
		if got.Get(k) != v {
			t.Fatalf("field %s = %q, want %q (form %v)", k, got.Get(k), v, got)
		}
	}
	for _, k := range []string{"allowed_bin", "cus_add1", "cus_city", "application_fee", "split"} {
		if got.Has(k) {
			t.Fatalf("field %s must not be sent", k)
		}
	}

	// refused before any call: below the minimum, another currency, a non-UUID ref (a platform fee cannot even be
	// expressed: PaymentRequest has no fee field, D-587)
	n := len(f.requests())
	small := sslPayReq(t, uuid.New(), 999)
	if _, err := p.CreatePayment(ctx, small); !apperr.HasCode(err, "amount_out_of_range") {
		t.Fatalf("below 10 BDT: %v", err)
	}
	usd := sslPayReq(t, uuid.New(), 5000)
	usd.Amount = money.New(5000, "USD")
	if _, err := p.CreatePayment(ctx, usd); !errors.Is(err, ErrCurrencyUnsupported) {
		t.Fatalf("USD: %v", err)
	}
	ref := sslPayReq(t, uuid.New(), 5000)
	ref.Reference = "order-1"
	if _, err := p.CreatePayment(ctx, ref); err == nil {
		t.Fatal("a non-UUID reference must be refused")
	}
	if len(f.requests()) != n {
		t.Fatal("refused requests must not reach SSLCommerz")
	}

	// the hosted page must be on the configured host (no open redirect) and the session must have opened
	f.session = map[string]any{"status": "SUCCESS", "GatewayPageURL": "https://evil.example/pay"}
	if _, err := p.CreatePayment(ctx, sslPayReq(t, uuid.New(), 5000)); !errors.Is(err, ErrRejected) {
		t.Fatalf("foreign page: %v", err)
	}
	f.session = map[string]any{"status": "FAILED", "failedreason": "Store Credential Error Or Store is De-active"}
	if _, err := p.CreatePayment(ctx, sslPayReq(t, uuid.New(), 5000)); !errors.Is(err, ErrRejected) {
		t.Fatalf("FAILED session: %v", err)
	}
	f.session, f.status = nil, http.StatusBadGateway
	if _, err := p.CreatePayment(ctx, sslPayReq(t, uuid.New(), 5000)); !IsRetryable(err) {
		t.Fatalf("5xx must be retryable: %v", err)
	}
}

func TestSSLCommerzRetrieveVerifiesBeforeTrusting(t *testing.T) {
	ctx := context.Background()
	f, p := newFakeSSL(t)
	att := uuid.New()
	tr := SSLCommerzTranID(att)

	// no try yet → still waiting
	a, err := p.Retrieve(ctx, tr)
	if err != nil || a.Status != StatusRequiresAction || a.Reference != att.String() {
		t.Fatalf("no try: %+v %v", a, err)
	}
	q := f.requests()[0]
	if q.Method != http.MethodGet || q.Path != sslQueryPath || q.Form.Get("tran_id") != tr || q.Form.Get("store_id") != sslStore ||
		q.Form.Get("store_passwd") != sslPasswd || q.Form.Get("format") != "json" {
		t.Fatalf("query %+v", q)
	}
	// pending and failed tries
	f.elements = []map[string]any{{"tran_id": tr, "status": "PENDING"}}
	if a, _ := p.Retrieve(ctx, tr); a.Status != StatusRequiresAction {
		t.Fatalf("pending: %s", a.Status)
	}
	f.elements = []map[string]any{{"tran_id": tr, "status": "FAILED", "error": "Insufficient fund"}}
	if a, _ := p.Retrieve(ctx, tr); a.Status != StatusFailed || a.FailureCode != "declined" {
		t.Fatalf("failed: %+v", a)
	}
	f.elements = []map[string]any{{"tran_id": tr, "status": "CANCELLED"}}
	if a, _ := p.Retrieve(ctx, tr); a.Status != StatusFailed || a.FailureCode != "customer_cancelled" {
		t.Fatalf("cancelled: %+v", a)
	}
	f.elements = []map[string]any{{"tran_id": tr, "status": "EXPIRED"}}
	if a, _ := p.Retrieve(ctx, tr); a.Status != StatusExpired {
		t.Fatalf("expired: %+v", a)
	}

	// a VALID element is NOT enough: the Order Validation API must confirm it
	f.elements = []map[string]any{{"tran_id": tr, "status": "FAILED"}, {"tran_id": tr, "status": "VALID", "val_id": "V1"}}
	if a, _ := p.Retrieve(ctx, tr); a.Status == StatusCaptured {
		t.Fatal("captured without validation (INVALID_TRANSACTION)")
	}
	// validated: captured, with fee, bank_tran_id and card display data only
	f.elements = nil
	f.paid(tr, "V2", 125000, 3125)
	a, err = p.Retrieve(ctx, tr)
	if err != nil {
		t.Fatal(err)
	}
	if a.Status != StatusCaptured || a.AmountCaptured.Minor != 125000 || a.Fee == nil || a.Fee.Minor != 3125 || a.ChargeID != "BTXV2" ||
		a.PaymentMethod == nil || a.PaymentMethod.Brand != "visa" || a.PaymentMethod.Last4 != "3456" || a.CapturedAt == nil ||
		!a.CapturedAt.Equal(time.Date(2026, 12, 3, 6, 1, 2, 0, time.UTC)) || a.Settlement != nil {
		t.Fatalf("captured %+v %+v", a, a.PaymentMethod)
	}
	last := f.requests()[len(f.requests())-1]
	if last.Path != sslValidationPath || last.Form.Get("val_id") != "V2" || last.Form.Get("store_passwd") != sslPasswd {
		t.Fatalf("validation call %+v", last)
	}
	if b, _ := json.Marshal(a); strings.Contains(string(b), "425272") {
		t.Fatal("card digits beyond the last four must never leave the adapter")
	}

	// mismatches are refused: another tran_id, another currency, initiation amount ≠ settled amount
	mutate := func(k string, v any) {
		f.valid["V2"][k] = v
	}
	mutate("tran_id", SSLCommerzTranID(uuid.New()))
	if _, err := p.Retrieve(ctx, tr); !apperr.HasCode(err, "amount_mismatch") {
		t.Fatalf("tran_id mismatch: %v", err)
	}
	mutate("tran_id", tr)
	mutate("currency_type", "USD")
	if _, err := p.Retrieve(ctx, tr); !apperr.HasCode(err, "amount_mismatch") {
		t.Fatalf("currency mismatch: %v", err)
	}
	mutate("currency_type", "BDT")
	mutate("currency_amount", "1.00")
	if _, err := p.Retrieve(ctx, tr); !apperr.HasCode(err, "amount_mismatch") {
		t.Fatalf("amount mismatch: %v", err)
	}
	mutate("currency_amount", "1250.00")
	mutate("currency", "USD")
	if _, err := p.Retrieve(ctx, tr); !apperr.HasCode(err, "amount_mismatch") {
		t.Fatalf("settlement currency: %v", err)
	}
	mutate("currency", "BDT")
	// the store's credentials rejected → a configuration error, never a capture
	f.connect = "INACTIVE"
	if _, err := p.Retrieve(ctx, tr); !apperr.HasCode(err, "integration_not_configured") {
		t.Fatalf("inactive store: %v", err)
	}
	f.connect = ""
	// an id that is not a Owletly tran_id is unknown
	if _, err := p.Retrieve(ctx, "cs_test_1"); !apperr.IsNotFound(err) {
		t.Fatalf("foreign id: %v", err)
	}
	// Capture is a pull; Void is not supported
	if c, err := p.Capture(ctx, CaptureRequest{ID: tr, IdempotencyKey: key(t, PurposeOrderPrepayment, att.String(), 1, "capture")}); err != nil || c.Status != StatusCaptured {
		t.Fatalf("capture: %+v %v", c, err)
	}
	if _, err := p.Void(ctx, VoidRequest{ID: tr, IdempotencyKey: key(t, PurposeOrderPrepayment, att.String(), 1, "void")}); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("void: %v", err)
	}
}

func TestSSLCommerzRefunds(t *testing.T) {
	ctx := context.Background()
	f, p := newFakeSSL(t)
	att := uuid.New()
	tr := SSLCommerzTranID(att)
	k := key(t, PurposeOrderPrepayment, att.String(), 1, "refund-1")
	// nothing paid → invalid state, no refund call
	if _, err := p.Refund(ctx, RefundRequest{PaymentID: tr, Amount: money.New(550, "BDT"), IdempotencyKey: k}); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("unpaid refund: %v", err)
	}
	f.paid(tr, "V9", 125000, 3125)
	f.refund = map[string]any{"APIConnect": "DONE", "bank_tran_id": "BTXV9", "trans_id": tr, "refund_ref_id": "59bd63fea5455", "status": "success", "errorReason": ""}
	r, err := p.Refund(ctx, RefundRequest{PaymentID: tr, Amount: money.New(550, "BDT"), Reason: "Out of stock", IdempotencyKey: k,
		Metadata: map[string]string{"owletly_refund": "8b0d3c1e-1111-4222-8333-944455556666"}})
	if err != nil || r.Status != RefundPending || r.ID != "59bd63fea5455" || r.Amount.Minor != 550 {
		t.Fatalf("refund %+v %v", r, err)
	}
	rq := f.requests()[len(f.requests())-1]
	if rq.Method != http.MethodGet || rq.Path != sslQueryPath || rq.Form.Get("bank_tran_id") != "BTXV9" || rq.Form.Get("refund_amount") != "5.50" ||
		rq.Form.Get("refund_trans_id") != sslRefundTransID(k) || rq.Form.Get("refund_remarks") != "Out of stock" ||
		rq.Form.Get("refe_id") != "8b0d3c1e-1111-4222-8333-944455556666" || rq.Form.Get("store_passwd") != sslPasswd {
		t.Fatalf("refund request %+v", rq)
	}
	// a retry sends the same refund_trans_id; "processing" = initiated already → still pending
	f.refund["status"] = "processing"
	if r2, err := p.Refund(ctx, RefundRequest{PaymentID: tr, Amount: money.New(550, "BDT"), IdempotencyKey: k}); err != nil || r2.Status != RefundPending {
		t.Fatalf("retry %+v %v", r2, err)
	}
	if f.requests()[len(f.requests())-1].Form.Get("refund_trans_id") != sslRefundTransID(k) {
		t.Fatal("a retry must reuse the refund_trans_id")
	}
	f.refund["status"] = "failed"
	if r3, _ := p.Refund(ctx, RefundRequest{PaymentID: tr, Amount: money.New(550, "BDT"), IdempotencyKey: k}); r3.Status != RefundFailed {
		t.Fatalf("failed refund %+v", r3)
	}
	if _, err := p.Refund(ctx, RefundRequest{PaymentID: tr, Amount: money.New(125001, "BDT"), IdempotencyKey: k}); err == nil {
		t.Fatal("a refund above the captured amount must be refused")
	}
	// status: refunded → succeeded, processing → pending, cancelled → failed (money not refunded)
	rqr, ok := AsRefundQuerier(p)
	if !ok {
		t.Fatal("sslcommerz polls refund status")
	}
	for st, want := range map[string]string{"refunded": RefundSucceeded, "processing": RefundPending, "cancelled": RefundFailed} {
		f.rstatus = map[string]any{"APIConnect": "DONE", "status": st, "refund_ref_id": "59bd63fea5455"}
		got, err := rqr.RefundStatus(ctx, "59bd63fea5455")
		if err != nil || got.Status != want {
			t.Fatalf("status %s → %+v %v", st, got, err)
		}
	}
	if q := f.requests()[len(f.requests())-1]; q.Form.Get("refund_ref_id") != "59bd63fea5455" || q.Path != sslQueryPath {
		t.Fatalf("status request %+v", q)
	}
}

// signedIPN builds an IPN body signed the way SSLCommerz's library verifies it.
func signedIPN(fields map[string]string, passwd string) url.Values {
	f := url.Values{}
	keys := make([]string, 0, len(fields))
	for k, v := range fields {
		f.Set(k, v)
		keys = append(keys, k)
	}
	f.Set("verify_key", strings.Join(keys, ","))
	f.Set("verify_sign", sslVerifySign(f, passwd))
	return f
}

func TestSSLCommerzIPNIsAFilteredHint(t *testing.T) {
	_, p := newFakeSSL(t)
	tr := SSLCommerzTranID(uuid.New())
	fields := map[string]string{"tran_id": tr, "val_id": "V1", "amount": "1250.00", "status": "VALID", "store_id": sslStore, "currency": "BDT",
		"value_a": "x", "card_no": "425272XXXXXX3456"}
	ok := signedIPN(fields, sslPasswd)
	ev, err := p.ParseWebhook(WebhookInput{Body: []byte(ok.Encode())})
	if err != nil {
		t.Fatal(err)
	}
	if ev.Verified || ev.NextStep != NextStepRetrieve || ev.ID != "" || ev.AttemptID != tr || ev.PaymentID != tr || ev.Type != EventPaymentSucceeded ||
		ev.Provider != NameSSLCommerz {
		t.Fatalf("a signed IPN is still only a hint: %+v", ev)
	}
	// replay: the same body parses the same way (state is decided by the pull, so a replay changes nothing)
	if ev2, err := p.ParseWebhook(WebhookInput{Body: []byte(ok.Encode())}); err != nil || ev2.Verified {
		t.Fatalf("replay %+v %v", ev2, err)
	}
	// forged: signed with another password, tampered after signing, unsigned, for another store
	forged := signedIPN(fields, "guess")
	tampered := signedIPN(fields, sslPasswd)
	tampered.Set("amount", "1.00")
	unsigned := url.Values{"tran_id": {tr}, "status": {"VALID"}}
	other := map[string]string{}
	for k, v := range fields {
		other[k] = v
	}
	other["store_id"] = "otherstore"
	for name, body := range map[string]url.Values{"forged": forged, "tampered": tampered, "unsigned": unsigned, "other store": signedIPN(other, sslPasswd)} {
		if _, err := p.ParseWebhook(WebhookInput{Body: []byte(body.Encode())}); !errors.Is(err, ErrInvalidSignature) {
			t.Fatalf("%s IPN: %v", name, err)
		}
	}
	// a correctly signed IPN for something that is not a Owletly tran_id is refused
	notOurs := map[string]string{"tran_id": "5a16c68b23783", "status": "VALID", "store_id": sslStore}
	if _, err := p.ParseWebhook(WebhookInput{Body: []byte(signedIPN(notOurs, sslPasswd).Encode())}); err == nil {
		t.Fatal("a foreign tran_id must be refused")
	}
	if SSLCommerzIPNTranID([]byte(ok.Encode())) != tr || SSLCommerzIPNTranID([]byte("tran_id=abc")) != "" {
		t.Fatal("IPN routing reads only an Owletly tran_id")
	}
	for st, typ := range map[string]string{"FAILED": EventPaymentFailed, "CANCELLED": EventPaymentFailed, "EXPIRED": EventPaymentExpired, "UNATTEMPTED": EventPaymentExpired} {
		fields["status"] = st
		ev, err := p.ParseWebhook(WebhookInput{Body: []byte(signedIPN(fields, sslPasswd).Encode())})
		if err != nil || ev.Type != typ || ev.NextStep != NextStepRetrieve {
			t.Fatalf("%s: %+v %v", st, ev, err)
		}
	}
}

func TestSSLCommerzNeverLeaksCredentials(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.Close() // connection refused: the transport error names the URL, which carries store_passwd
	p, err := newSSLCommerz(ikit.Config{Name: NameSSLCommerz, Credentials: map[string]string{CredStoreID: sslStore,
		CredStorePasswd: sslPasswd, CredBaseURL: srv.URL}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Retrieve(context.Background(), SSLCommerzTranID(uuid.New()))
	if err == nil || !IsRetryable(err) || strings.Contains(err.Error(), sslPasswd) || strings.Contains(err.Error(), "store_passwd") {
		t.Fatalf("transport error must be retryable and redacted: %v", err)
	}
	if m := MaskCredentials(map[string]string{CredStorePasswd: sslPasswd, CredStoreID: sslStore}); m[CredStorePasswd] == sslPasswd ||
		!strings.HasPrefix(m[CredStorePasswd], "•") || m[CredStoreID] != sslStore {
		t.Fatalf("masked %v", m)
	}
}

func TestSimulatorSSLCommerzMimicsSSLCommerz(t *testing.T) {
	ctx := context.Background()
	s, h, clk := newSim(t, NameSSLCommerz)
	caps := s.Capabilities()
	if caps.SignedWebhooks || caps.Void || caps.AuthCapture || !caps.RefundPartial || caps.ManualRefunds || len(caps.Methods) != 1 ||
		caps.Methods[0] != "card" || caps.SupportsCurrency("USD") {
		t.Fatalf("sslcommerz sim caps %+v", caps)
	}
	a, err := s.CreatePayment(ctx, payReq(t, "c1", 125000, "BDT"))
	if err != nil {
		t.Fatal(err)
	}
	v, _ := s.Complete(ctx, tokenOf(t, a), OutcomeApprove)
	if v.Status != StatusCaptured {
		t.Fatalf("approve: %s", v.Status)
	}
	if ev := h.last(); ev.Verified || ev.NextStep != NextStepRetrieve || ev.Type != EventPaymentSucceeded || ev.Provider != NameSSLCommerz {
		t.Fatalf("sslcommerz sim events are hints: %+v", ev)
	}
	g, _ := s.Retrieve(ctx, a.ID)
	if g.Fee == nil || g.Fee.Minor != 3125 || g.PaymentMethod == nil || g.PaymentMethod.Type != "card" {
		t.Fatalf("captured %+v", g)
	}
	// refunds are pending until the status is asked, then succeed (no notification)
	n := len(h.types())
	r, err := s.Refund(ctx, RefundRequest{PaymentID: a.ID, Amount: money.New(25000, "BDT"), IdempotencyKey: key(t, PurposeOrderPrepayment, "c1", 1, "refund-1")})
	if err != nil || r.Status != RefundPending {
		t.Fatalf("refund %+v %v", r, err)
	}
	if len(h.types()) != n {
		t.Fatal("no refund notification is sent")
	}
	if g, _ := s.Retrieve(ctx, a.ID); g.AmountRefunded.Minor != 0 {
		t.Fatal("a pending refund has not moved money")
	}
	done, err := s.RefundStatus(ctx, r.ID)
	if err != nil || done.Status != RefundSucceeded {
		t.Fatalf("status %+v %v", done, err)
	}
	if g, _ := s.Retrieve(ctx, a.ID); g.AmountRefunded.Minor != 25000 || g.Status != StatusPartiallyRefunded {
		t.Fatalf("after refund %+v", g)
	}
	// decline → card declined; expiry
	a2, _ := s.CreatePayment(ctx, payReq(t, "c2", 5000, "BDT"))
	s.Complete(ctx, tokenOf(t, a2), OutcomeDecline) //nolint:errcheck
	if g, _ := s.Retrieve(ctx, a2.ID); g.Status != StatusFailed || g.FailureCode != "card_declined" {
		t.Fatalf("decline %+v", g)
	}
	r3 := payReq(t, "c3", 5000, "BDT")
	r3.ExpiresAt = clk.Now().Add(30 * time.Minute)
	a3, _ := s.CreatePayment(ctx, r3)
	clk.Advance(31 * time.Minute)
	s.ExpireDue(ctx)
	if g, _ := s.Retrieve(ctx, a3.ID); g.Status != StatusExpired {
		t.Fatalf("expire %s", g.Status)
	}
}
