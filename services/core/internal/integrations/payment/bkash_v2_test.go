package payment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// BUG-0501: the payment kind's bKash adapter on api_version v2 (Auth & Capture, Void, Refund Status, IPN), driven
// against a fake of bKash's documented v2 shapes (the wallet kind's contract tests, wallet/bkash_v2_test.go, pin the
// HTTP shapes themselves; this fake only keeps the state the adapter's decisions depend on). Capture and void paths
// are the adapter's UNCONFIRMED assumption until the sandbox run.
type fakeBkashV2Pay struct {
	mu       sync.Mutex
	calls    []string
	payments map[string]*fakeV2Pay
	seq      int
	// refundLost: "executed" makes the refund, then drops the connection; "not" drops it before making it
	refundLost string
	// statusDown: the next Refund Status calls that answer 503 (the list before a refund cannot be read)
	statusDown int
	// hideCaptured: answers never say how much a capture took (capturedAmount is UNCONFIRMED)
	hideCaptured bool
}

type fakeV2Pay struct {
	intent, status, amount, captured, invoice, trx string
	maxRefundable                                  string // maxRefundableAmount ("" = not reported)
	approved                                       bool
	refunds                                        []map[string]string
}

func (f *fakeBkashV2Pay) count(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == path {
			n++
		}
	}
	return n
}

func (f *fakeBkashV2Pay) set(id string, fn func(p *fakeV2Pay)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f.payments[id])
}

func (f *fakeBkashV2Pay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/v2/tokenized-checkout")
	f.calls = append(f.calls, path)
	var in map[string]string
	_ = json.NewDecoder(r.Body).Decode(&in)
	reply := func(v any) { w.Header().Set("Content-Type", "application/json"); _ = json.NewEncoder(w).Encode(v) }
	fail := func(code, msg string) { reply(map[string]any{"externalCode": code, "errorMessageEn": msg}) }
	drop := func() {
		if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
			_ = conn.Close()
		}
	}
	if strings.HasPrefix(path, "/auth/") {
		reply(map[string]any{"statusCode": "0000", "id_token": "IDT", "refresh_token": "RT", "expires_in": 3600})
		return
	}
	p := f.payments[in["paymentId"]]
	if path != "/payment/create" && p == nil {
		fail("2002", "Invalid Payment ID")
		return
	}
	view := func() map[string]any {
		ver := "Incomplete"
		if p.approved {
			ver = "Complete"
		}
		out := map[string]any{"paymentId": in["paymentId"], "transactionStatus": p.status, "amount": p.amount, "currency": "BDT",
			"intent": p.intent, "merchantInvoice": p.invoice, "verificationStatus": ver, "payerAccount": "01770618575"}
		if p.trx != "" {
			out["trxId"] = p.trx
		}
		if p.captured != "" && !f.hideCaptured {
			out["capturedAmount"] = p.captured
		}
		if p.maxRefundable != "" {
			out["maxRefundableAmount"] = p.maxRefundable
		}
		return out
	}
	switch path {
	case "/payment/create":
		f.seq++
		id := fmt.Sprintf("TR0011p%d", f.seq)
		f.payments[id] = &fakeV2Pay{intent: in["intent"], status: "Initiated", amount: in["amount"], invoice: in["merchantInvoiceNumber"]}
		reply(map[string]any{"paymentId": id, "bkashURL": "https://sandbox.payment.bkash.com/?paymentId=" + id, "transactionStatus": "Initiated",
			"amount": in["amount"], "currency": "BDT", "intent": in["intent"], "merchantInvoiceNumber": in["merchantInvoiceNumber"]})
	case "/payment/execute":
		if p.status != "Initiated" {
			fail("2062", "The payment has already been completed")
			return
		}
		if !p.approved { // bKash executes a paymentId once, whatever the result
			p.status = "Failed"
			fail("2056", "Invalid Payment State")
			return
		}
		p.trx, p.status = "DIK1"+in["paymentId"][len(in["paymentId"])-1:], "Completed"
		if p.intent == "authorization" {
			p.status = "Authorized"
		}
		reply(view())
	case "/query/payment":
		reply(view())
	case "/payment/capture":
		if p.status != "Authorized" {
			fail("2119", "The authorized payment has already been processed")
			return
		}
		p.status, p.captured = "Completed", orStr(in["amount"], p.amount)
		reply(view())
	case "/payment/void":
		if p.status != "Authorized" {
			fail("2119", "The authorized payment has already been processed")
			return
		}
		p.status = "Voided"
		reply(view())
	case "/refund/payment/transaction":
		if f.refundLost == "not" {
			drop()
			return
		}
		rf := map[string]string{"refundTrxId": fmt.Sprintf("RF%d", len(p.refunds)+1), "refundTransactionStatus": "Completed",
			"refundAmount": in["refundAmount"], "completedTime": "2026-12-18T10:00:01:000 GMT+0600"}
		p.refunds = append(p.refunds, rf)
		if f.refundLost == "executed" {
			drop()
			return
		}
		reply(map[string]any{"originalTrxId": p.trx, "refundTrxId": rf["refundTrxId"], "refundTransactionStatus": "Completed",
			"refundAmount": in["refundAmount"], "currency": "BDT", "completedTime": rf["completedTime"]})
	case "/refund/payment/status":
		if f.statusDown > 0 {
			f.statusDown--
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		reply(map[string]any{"originalTrxId": p.trx, "refundTransactions": append([]map[string]string{}, p.refunds...)})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func newBkashV2Env(t *testing.T, extra map[string]string) (*fakeBkashV2Pay, *bkashProvider) {
	t.Helper()
	f := &fakeBkashV2Pay{payments: map[string]*fakeV2Pay{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	factory, _ := Adapters.Lookup(NameBkash)
	creds := map[string]string{CredAppKey: "app-key-v2", CredAppSecret: "app-secret-v2", CredUsername: "sandboxTokenizedUser02",
		CredPassword: "pw-v2", CredBaseURL: srv.URL + "/v2/tokenized-checkout", CredAPIVersion: BkashAPIV2}
	for k, v := range extra {
		creds[k] = v
	}
	p, err := factory(ikit.Config{Name: NameBkash, HTTP: srv.Client(), Clock: clock.NewFixed(time.Date(2026, 12, 18, 4, 0, 0, 0, time.UTC)),
		Credentials: creds})
	if err != nil {
		t.Fatal(err)
	}
	return f, p.(*bkashProvider)
}

// BUG-0501: api_version picks bKash's API and with it the capabilities; v1.2.0-beta stays the default.
func TestBkashAPIVersions(t *testing.T) {
	f, _ := Adapters.Lookup(NameBkash)
	full := map[string]string{CredAppKey: "k", CredAppSecret: "s", CredUsername: "u", CredPassword: "p"}
	build := func(extra ...string) (Provider, error) {
		m := map[string]string{}
		for k, v := range full {
			m[k] = v
		}
		for i := 0; i+1 < len(extra); i += 2 {
			m[extra[i]] = extra[i+1]
		}
		return f(ikit.Config{Name: NameBkash, Credentials: m})
	}
	p, err := build()
	if err != nil || p.(*bkashProvider).APIVersion() != BkashAPIV1 || p.Capabilities().AuthCapture || p.Capabilities().Void {
		t.Fatalf("default: %v", err)
	}
	p, err = build(CredAPIVersion, BkashAPIV2)
	c := p.Capabilities()
	if err != nil || p.(*bkashProvider).APIVersion() != BkashAPIV2 || !c.AuthCapture || !c.Void || !c.ConfirmRequired || c.SignedWebhooks || c.RefundIdempotent {
		t.Fatalf("v2: %+v %v", c, err)
	}
	if c := BkashCapabilities(""); c.AuthCapture || c.Void {
		t.Fatalf("BkashCapabilities default: %+v", c)
	}
	for name, extra := range map[string][]string{
		"unknown version":         {CredAPIVersion, "v3"},
		"v2 on the v1 endpoint":   {CredAPIVersion, BkashAPIV2, CredBaseURL, BkashSandboxURL},
		"v1 on the v2 endpoint":   {CredBaseURL, BkashV2SandboxURL},
		"v2 production in test":   {CredAPIVersion, BkashAPIV2, CredBaseURL, BkashV2ProductionURL},
		"an IPN topic not on SNS": {CredIPNTopicARN, "arn:aws:sqs:ap-southeast-1:354285753755:bpt_1"},
	} {
		if _, err := build(extra...); apperr.From(err).Code != "integration_not_configured" {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := build(CredIPNTopicARN, snsTestTopic); err != nil {
		t.Fatalf("an SNS topic: %v", err)
	}
	// manual capture needs Auth & Capture: refused on v1 before anything is sent
	v1, _ := build(CredBaseURL, "https://bkash.invalid")
	req := bkashPayReq(t, "manual-v1")
	req.CaptureMethod = CaptureManual
	if _, err := v1.CreatePayment(context.Background(), req); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("manual capture on v1: %v", err)
	}
	if _, err := v1.Void(context.Background(), VoidRequest{ID: "TR0011", IdempotencyKey: key(t, PurposeOrderPrepayment, "x", 1, "void")}); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("void on v1: %v", err)
	}
}

// Review of BUG-0501: owners operate a payment through the API that created it, so an endpoint override written for one
// API is mapped to the other one by bKash's own layout (the same host, …/v1.2.0-beta or …/v2/tokenized-checkout).
func TestBkashBaseURLFor(t *testing.T) {
	for _, c := range []struct{ base, version, want string }{
		{BkashSandboxURL, BkashAPIV2, BkashV2SandboxURL},
		{BkashV2SandboxURL, BkashAPIV1, BkashSandboxURL},
		{BkashV2SandboxURL, "", BkashSandboxURL},
		{BkashSandboxURL + "/", BkashAPIV1, BkashSandboxURL},
		{BkashV2SandboxURL, BkashAPIV2, BkashV2SandboxURL},
		{"https://lab.example/bkash", BkashAPIV2, "https://lab.example/bkash"},
		{"", BkashAPIV2, ""},
	} {
		if got := BkashBaseURLFor(c.base, c.version); got != c.want {
			t.Fatalf("BkashBaseURLFor(%q, %q) = %q, want %q", c.base, c.version, got, c.want)
		}
	}
}

// BUG-0501: a sale on v2 behaves as on v1 for the owners: Capture executes it once the payer approved; before that it
// executes nothing (bKash executes a paymentId once, whatever the result).
func TestBkashV2Sale(t *testing.T) {
	f, p := newBkashV2Env(t, nil)
	ctx := context.Background()
	a, err := p.CreatePayment(ctx, bkashPayReq(t, "sale-1"))
	if err != nil || a.Status != StatusRequiresAction || a.NextAction.Type != NextActionRedirect {
		t.Fatalf("create: %+v %v", a, err)
	}
	ck := key(t, PurposeOrderPrepayment, "sale-1", 1, "capture")
	got, err := p.Capture(ctx, CaptureRequest{ID: a.ID, IdempotencyKey: ck, ConfirmOnly: true})
	if err != nil || got.Status != StatusRequiresAction || f.count("/payment/execute") != 0 {
		t.Fatalf("capture before the payer approved: %+v %v (executes %d)", got, err, f.count("/payment/execute"))
	}
	f.set(a.ID, func(p *fakeV2Pay) { p.approved = true })
	got, err = p.Capture(ctx, CaptureRequest{ID: a.ID, IdempotencyKey: ck, ConfirmOnly: true})
	if err != nil || got.Status != StatusCaptured || got.AmountCaptured != money.New(49900, "BDT") || got.ChargeID == "" {
		t.Fatalf("capture: %+v %v", got, err)
	}
	if again, err := p.Capture(ctx, CaptureRequest{ID: a.ID, IdempotencyKey: ck}); err != nil || again.Status != StatusCaptured || f.count("/payment/execute") != 1 {
		t.Fatalf("a repeated capture: %+v %v", again, err)
	}
	// a never-executed payment cannot be cancelled at bKash: Void says so instead of pretending
	b, _ := p.CreatePayment(ctx, bkashPayReq(t, "sale-2"))
	if _, err := p.Void(ctx, VoidRequest{ID: b.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "sale-2", 1, "void")}); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("void of an unexecuted payment: %v", err)
	}
}

// BUG-0501: Auth & Capture. The approval (ConfirmOnly) only makes the hold, never takes the money, however often it
// comes; the merchant's capture takes all or part of it, once; void releases another hold.
func TestBkashV2AuthCapture(t *testing.T) {
	f, p := newBkashV2Env(t, nil)
	ctx := context.Background()
	hold := func(ref string) Attempt {
		req := bkashPayReq(t, ref)
		req.CaptureMethod = CaptureManual
		a, err := p.CreatePayment(ctx, req)
		if err != nil {
			t.Fatalf("create %s: %v", ref, err)
		}
		f.set(a.ID, func(p *fakeV2Pay) { p.approved = true })
		ck := key(t, PurposeOrderPrepayment, ref, 1, "capture")
		captures := f.count("/payment/capture")
		for range 2 { // the callback hint and the payer's return both confirm
			got, err := p.Capture(ctx, CaptureRequest{ID: a.ID, IdempotencyKey: ck, ConfirmOnly: true})
			if err != nil || got.Status != StatusAuthorised || got.AmountCaptured.Minor != 0 {
				t.Fatalf("approval of %s: %+v %v", ref, got, err)
			}
		}
		if f.count("/payment/capture") != captures {
			t.Fatal("an approval captured the hold")
		}
		return a
	}
	a := hold("hold-1")
	part := money.New(30000, "BDT")
	ck := key(t, PurposeOrderPrepayment, "hold-1", 1, "capture-release")
	got, err := p.Capture(ctx, CaptureRequest{ID: a.ID, IdempotencyKey: ck, Amount: &part})
	if err != nil || got.Status != StatusCaptured || got.AmountCaptured != part || got.Amount != money.New(49900, "BDT") {
		t.Fatalf("partial capture: %+v %v", got, err)
	}
	if again, err := p.Capture(ctx, CaptureRequest{ID: a.ID, IdempotencyKey: ck, Amount: &part}); err != nil || again.AmountCaptured != part ||
		f.count("/payment/capture") != 1 {
		t.Fatalf("a repeated capture: %+v %v (captures %d)", again, err, f.count("/payment/capture"))
	}
	over := money.New(60000, "BDT")
	b := hold("hold-2")
	if _, err := p.Capture(ctx, CaptureRequest{ID: b.ID, IdempotencyKey: ck, Amount: &over}); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("a capture above the hold: %v", err)
	}
	v, err := p.Void(ctx, VoidRequest{ID: b.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "hold-2", 1, "void")})
	if err != nil || v.Status != StatusVoided {
		t.Fatalf("void: %+v %v", v, err)
	}
	if _, err := p.Capture(ctx, CaptureRequest{ID: b.ID, IdempotencyKey: ck}); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("capture of a voided hold: %v", err)
	}

	// review of BUG-0501: when bKash does not say how much a capture took, the capture's answer reports what was asked
	// (all of the hold, or the part), and a later query of the captured authorisation reports nothing captured instead
	// of its full amount, so an owner never raises a partial capture to the whole hold
	f.mu.Lock()
	f.hideCaptured = true
	f.mu.Unlock()
	if r, err := p.Retrieve(ctx, a.ID); err != nil || r.Status != StatusCaptured || r.AmountCaptured.Minor != 0 {
		t.Fatalf("a query after a partial capture, without capturedAmount: %+v %v", r, err)
	}
	c := hold("hold-3")
	got, err = p.Capture(ctx, CaptureRequest{ID: c.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "hold-3", 1, "capture-release"), Amount: &part})
	if err != nil || got.Status != StatusCaptured || got.AmountCaptured != part {
		t.Fatalf("a partial capture whose answer says no amount: %+v %v", got, err)
	}
	d := hold("hold-4")
	got, err = p.Capture(ctx, CaptureRequest{ID: d.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "hold-4", 1, "capture-release")})
	if err != nil || got.Status != StatusCaptured || got.AmountCaptured != money.New(49900, "BDT") {
		t.Fatalf("a full capture whose answer says no amount: %+v %v", got, err)
	}
	// a sale's query still reports its whole amount
	sale, _ := p.CreatePayment(ctx, bkashPayReq(t, "sale-after-hold"))
	f.set(sale.ID, func(p *fakeV2Pay) { p.approved = true })
	if got, err := p.Capture(ctx, CaptureRequest{ID: sale.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "sale-after-hold", 1, "capture"), ConfirmOnly: true}); err != nil ||
		got.AmountCaptured != money.New(49900, "BDT") {
		t.Fatalf("a sale: %+v %v", got, err)
	}
	if r, err := p.Retrieve(ctx, sale.ID); err != nil || r.AmountCaptured != money.New(49900, "BDT") {
		t.Fatalf("a sale's query: %+v %v", r, err)
	}
}

// BUG-0501 (with BUG-1002): a v2 refund whose answer is lost is looked up in Refund Status: the one new refund of that
// amount is the refund (succeeded, with bKash's id); when none is there it stays pending for the merchant, never sent
// again.
func TestBkashV2LostRefund(t *testing.T) {
	for _, lost := range []string{"executed", "not"} {
		t.Run(lost, func(t *testing.T) {
			f, p := newBkashV2Env(t, nil)
			ctx := context.Background()
			a, _ := p.CreatePayment(ctx, bkashPayReq(t, "refund-"+lost))
			f.set(a.ID, func(p *fakeV2Pay) { p.approved = true })
			if _, err := p.Capture(ctx, CaptureRequest{ID: a.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "refund-"+lost, 1, "capture"), ConfirmOnly: true}); err != nil {
				t.Fatal(err)
			}
			f.mu.Lock()
			f.payments[a.ID].refunds = []map[string]string{{"refundTrxId": "RF0", "refundTransactionStatus": "Completed", "refundAmount": "100.00",
				"completedTime": "2026-12-17T10:00:00:000 GMT+0600"}} // an earlier refund of the same amount
			f.refundLost = lost
			f.mu.Unlock()
			r, err := p.Refund(ctx, RefundRequest{PaymentID: a.ID, Amount: money.New(10000, "BDT"), Reason: "size",
				IdempotencyKey: key(t, PurposeOrderPrepayment, "refund-"+lost, 1, "refund-1")})
			if err != nil {
				t.Fatal(err)
			}
			switch lost {
			case "executed":
				if r.Status != RefundSucceeded || r.ID != "RF2" || r.Amount != money.New(10000, "BDT") {
					t.Fatalf("found in Refund Status: %+v", r)
				}
			default:
				if r.Status != RefundPending || r.FailureCode != RefundOutcomeUnknown || r.ID != "" {
					t.Fatalf("not found: %+v", r)
				}
			}
			if n := f.count("/refund/payment/transaction"); n != 1 {
				t.Fatalf("the refund was sent %d times", n)
			}
		})
	}
}

// Review of BUG-0501 (with BUG-1002): when Refund Status could not be read before the refund, nothing tells a refund
// made earlier from the one whose answer was lost. An earlier refund of the same amount made a minute before (A) used
// to pass for the lost one (B), so Owletly recorded B as made although bKash most likely refused it (it refuses a
// duplicate within 10 minutes): the merchant decides instead, whether B was made or not.
func TestBkashV2LostRefundWithoutTheListBefore(t *testing.T) {
	for _, lost := range []string{"not", "executed"} {
		t.Run(lost, func(t *testing.T) {
			f, p := newBkashV2Env(t, nil)
			ctx := context.Background()
			a, _ := p.CreatePayment(ctx, bkashPayReq(t, "refund-unlisted-"+lost))
			f.set(a.ID, func(p *fakeV2Pay) { p.approved = true })
			if _, err := p.Capture(ctx, CaptureRequest{ID: a.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "refund-unlisted-"+lost, 1, "capture"), ConfirmOnly: true}); err != nil {
				t.Fatal(err)
			}
			first, err := p.Refund(ctx, RefundRequest{PaymentID: a.ID, Amount: money.New(10000, "BDT"), Reason: "size",
				IdempotencyKey: key(t, PurposeOrderPrepayment, "refund-unlisted-"+lost, 1, "refund-1")})
			if err != nil || first.Status != RefundSucceeded || first.ID != "RF1" {
				t.Fatalf("refund A: %+v %v", first, err)
			}
			f.mu.Lock()
			f.statusDown, f.refundLost = 1, lost // the list before B fails; B's answer is lost
			f.mu.Unlock()
			r, err := p.Refund(ctx, RefundRequest{PaymentID: a.ID, Amount: money.New(10000, "BDT"), Reason: "size",
				IdempotencyKey: key(t, PurposeOrderPrepayment, "refund-unlisted-"+lost, 1, "refund-2")})
			if err != nil || r.Status != RefundPending || r.FailureCode != RefundOutcomeUnknown || r.ID != "" {
				t.Fatalf("refund B without the list before: %+v %v (refund A must not pass for it)", r, err)
			}
			if n := f.count("/refund/payment/transaction"); n != 2 {
				t.Fatalf("refund calls: %d", n)
			}
		})
	}
}

// Review of BUG-0501: bKash caps all refunds of a payment at maxRefundableAmount (the amount less a coupon's share). A
// refund above it is refused before anything is sent, with the reason (bKash would answer 2072 "Refund amount not
// valid"), counting the refunds Refund Status lists.
func TestBkashV2RefundCap(t *testing.T) {
	f, p := newBkashV2Env(t, nil)
	ctx := context.Background()
	a, _ := p.CreatePayment(ctx, bkashPayReq(t, "coupon-1"))
	f.set(a.ID, func(p *fakeV2Pay) { p.approved, p.maxRefundable = true, "399.00" }) // a coupon paid 100 of 499
	if _, err := p.Capture(ctx, CaptureRequest{ID: a.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "coupon-1", 1, "capture"), ConfirmOnly: true}); err != nil {
		t.Fatal(err)
	}
	refund := func(minor int64, seq int) (Refund, error) {
		return p.Refund(ctx, RefundRequest{PaymentID: a.ID, Amount: money.New(minor, "BDT"), Reason: "return",
			IdempotencyKey: key(t, PurposeOrderPrepayment, "coupon-1", 1, fmt.Sprintf("refund-%d", seq))})
	}
	if _, err := refund(49900, 1); !errors.Is(err, ErrRejected) || !strings.Contains(apperr.From(err).Message, "399.00") {
		t.Fatalf("a full refund of a coupon payment: %v", err)
	}
	if n := f.count("/refund/payment/transaction"); n != 0 {
		t.Fatalf("a refund above the cap was sent (%d)", n)
	}
	if r, err := refund(30000, 2); err != nil || r.Status != RefundSucceeded {
		t.Fatalf("a refund within the cap: %+v %v", r, err)
	}
	if _, err := refund(10000, 3); !errors.Is(err, ErrRejected) || !strings.Contains(apperr.From(err).Message, "refunded already") {
		t.Fatalf("a refund above what is left: %v", err)
	}
	if r, err := refund(9900, 4); err != nil || r.Status != RefundSucceeded {
		t.Fatalf("the rest of the cap: %+v %v", r, err)
	}
	if n := f.count("/refund/payment/transaction"); n != 2 {
		t.Fatalf("refund calls: %d", n)
	}
}

// BUG-0501: bKash's IPN (AWS SNS) through ParseWebhook: verified against ipn_topic_arn before anything is read; a
// completed transaction is a verified payment.succeeded that still asks to be pulled (the IPN names no paymentID); the
// subscription confirmation is confirmed with a GET of its SNS URL; without a configured topic every IPN is refused.
// The payer's redirect callback stays an unsigned hint.
func TestBkashIPN(t *testing.T) {
	now := time.Date(2026, 12, 18, 4, 0, 0, 0, time.UTC)
	tr := &snsTestTransport{}
	factory, _ := Adapters.Lookup(NameBkash)
	build := func(topic string) *bkashProvider {
		creds := map[string]string{CredAppKey: "k", CredAppSecret: "s", CredUsername: "u", CredPassword: "p", CredAPIVersion: BkashAPIV2}
		if topic != "" {
			creds[CredIPNTopicARN] = topic
		}
		p, err := factory(ikit.Config{Name: NameBkash, HTTP: &http.Client{Transport: tr}, Clock: clock.NewFixed(now), Credentials: creds})
		if err != nil {
			t.Fatal(err)
		}
		return p.(*bkashProvider)
	}
	p := build(snsTestTopic)
	hdr := http.Header{"X-Amz-Sns-Message-Type": {"Notification"}, "Content-Type": {"text/plain; charset=UTF-8"}}
	body := signSNS(t, ipnNotification(now.Add(-30*time.Second), ipnPayment))
	ev, err := p.ParseWebhook(WebhookInput{Body: body, Header: hdr})
	if err != nil || ev.Type != EventPaymentSucceeded || !ev.Verified || ev.NextStep != NextStepRetrieve || ev.ChargeID != "4J420ANOXC" ||
		ev.Reference != "0192f0aa-1111-7000-8000-000000000001" || ev.Amount == nil || *ev.Amount != money.New(10000, "BDT") ||
		ev.ID != "sns:20d48143-6af4-571d-b7cb-d211e6a2ac69" || ev.ProviderType != "ipn.1003" {
		t.Fatalf("a completed payment: %+v %v", ev, err)
	}
	if _, err := build("").ParseWebhook(WebhookInput{Body: body, Header: hdr}); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("no topic configured: %v", err)
	}
	if _, err := build("arn:aws:sns:ap-southeast-1:111111111111:other").ParseWebhook(WebhookInput{Body: body, Header: hdr}); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("another topic: %v", err)
	}
	other := strings.Replace(ipnPayment, `"Completed"`, `"Failed"`, 1)
	if ev, err := p.ParseWebhook(WebhookInput{Body: signSNS(t, ipnNotification(now, other)), Header: hdr}); err != nil || ev.Type != EventIgnored || !ev.Verified {
		t.Fatalf("a transaction that did not complete: %+v %v", ev, err)
	}
	sub := map[string]any{"Type": "SubscriptionConfirmation", "MessageId": "165545c9", "Token": "2336412f", "TopicArn": snsTestTopic,
		"Message":      "You have chosen to subscribe to the topic " + snsTestTopic + ".",
		"SubscribeURL": "https://sns.ap-southeast-1.amazonaws.com/?Action=ConfirmSubscription&TopicArn=" + url.QueryEscape(snsTestTopic) + "&Token=2336412f",
		"Timestamp":    now.Format("2006-01-02T15:04:05.000Z")}
	ev, err = p.ParseWebhook(WebhookInput{Body: signSNS(t, sub), Header: http.Header{"X-Amz-Sns-Message-Type": {"SubscriptionConfirmation"}}})
	if err != nil || ev.Type != EventWebhookSubscription || !ev.Verified || ev.HostedURL == "" {
		t.Fatalf("subscription confirmation: %+v %v", ev, err)
	}
	var ws WebhookSubscriber = p
	if err := ws.ConfirmWebhookSubscription(context.Background(), ev); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	if last := tr.got[len(tr.got)-1]; !strings.Contains(last, "Action=ConfirmSubscription") {
		t.Fatalf("confirmation GET %s", last)
	}
	forged := ev
	forged.Verified = false
	if err := ws.ConfirmWebhookSubscription(context.Background(), forged); err == nil {
		t.Fatal("an unverified subscription event must never be confirmed")
	}
	// review of BUG-0501: a confirmation that arrives before the merchant saved the topic is refused by ParseWebhook, but
	// can be held (HoldSubscription verifies it without the pin) and confirmed later by an adapter configured with its
	// topic, never by one configured with another
	var holder SubscriptionHolder = build("")
	subHdr := http.Header{"X-Amz-Sns-Message-Type": {"SubscriptionConfirmation"}}
	if _, err := build("").ParseWebhook(WebhookInput{Body: signSNS(t, sub), Header: subHdr}); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("a confirmation without a topic configured: %v", err)
	}
	held, err := holder.HoldSubscription(context.Background(), WebhookInput{Body: signSNS(t, sub), Header: subHdr})
	if err != nil || held.Topic != snsTestTopic || held.MessageID != "165545c9" || !held.SentAt.Equal(now) || !strings.Contains(held.ConfirmURL, "Token=2336412f") {
		t.Fatalf("held: %+v %v", held, err)
	}
	if _, err := holder.HoldSubscription(context.Background(), WebhookInput{Body: body, Header: hdr}); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("a notification was held: %v", err)
	}
	later := Event{Type: EventWebhookSubscription, Verified: true, Provider: NameBkash, HostedURL: held.ConfirmURL}
	if err := build("arn:aws:sns:ap-southeast-1:111111111111:other").ConfirmWebhookSubscription(context.Background(), later); err == nil {
		t.Fatal("a held confirmation was confirmed for another topic")
	}
	if err := p.ConfirmWebhookSubscription(context.Background(), later); err != nil {
		t.Fatalf("a held confirmation once its topic is saved: %v", err)
	}
	// the redirect callback is still a hint (unsigned, D-057)
	hint, err := p.ParseWebhook(WebhookInput{Query: url.Values{"paymentID": {"TR0011p1"}, "status": {"success"}, "signature": {"s1"}}})
	if err != nil || hint.Verified || hint.NextStep != NextStepCapture {
		t.Fatalf("callback hint: %+v %v", hint, err)
	}
}

// BUG-0501: CaptureRequest.ConfirmOnly is what the owners' approval paths send now; on Stripe (no confirm step) a hold
// is returned as it is and never captured by it.
func TestStripeConfirmOnlyNeverCapturesAHold(t *testing.T) {
	e := newStripeEnv(t)
	p := e.provider(t, map[string]string{CredAccountID: testConnectAcct})
	authed := openSession("cs_hold")
	authed["status"], authed["url"], authed["payment_intent"] = "complete", nil, paymentIntent("pi_h", "requires_capture", nil)
	e.fake.reply(http.MethodGet, "/v1/checkout/sessions/cs_hold", 200, authed)
	captured := false
	e.fake.on(http.MethodPost, "/v1/payment_intents/pi_h/capture", func(stripeCall) (int, any) {
		captured = true
		return 200, paymentIntent("pi_h", "succeeded", charge("ch_h", "pi_h", 100000, 0, nil))
	})
	a, err := p.Capture(context.Background(), CaptureRequest{ID: "cs_hold", IdempotencyKey: key(t, PurposeOrderPrepayment, "hold-s", 1, "capture"), ConfirmOnly: true})
	if err != nil || a.Status != StatusAuthorised || captured {
		t.Fatalf("ConfirmOnly on a Stripe hold: %+v %v (captured %v)", a, err, captured)
	}
}
