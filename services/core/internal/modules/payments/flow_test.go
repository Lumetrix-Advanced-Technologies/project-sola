package payments_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

type providersResp struct {
	Data      []payments.ProviderView `json:"data"`
	Simulated bool                    `json:"simulated"`
}

func providerOf(t *testing.T, list []payments.ProviderView, name string) payments.ProviderView {
	t.Helper()
	for _, p := range list {
		if p.Name == name {
			return p
		}
	}
	t.Fatalf("provider %s missing in %+v", name, list)
	return payments.ProviderView{}
}

func TestRailsFollowTheCountryPack(t *testing.T) {
	h := newHarness(t)
	bd, au := h.tenant(t, "BD"), h.tenant(t, "AU")

	// BD: bKash (default) offered and enabled by default, ready in simulator mode; Nagad is not a shopper rail since
	// 2026-12-07 (founders: "Nagad only for our subscriptions"); Stripe not offered
	rec := h.do(t, "GET", "/v1/payments/providers", h.owner(t, bd, "viewer"), nil)
	testkit.Status(t, rec, 200)
	list := testkit.JSON[providersResp](t, rec)
	if !list.Simulated || list.Data[0].Name != countrypack.ProviderBkash {
		t.Fatalf("pack default first: %+v", list)
	}
	for _, p := range list.Data {
		if p.Name == countrypack.ProviderNagad {
			t.Fatalf("nagad is listed to a Bangladeshi workspace: %+v", p)
		}
	}
	bk, st := providerOf(t, list.Data, "bkash"), providerOf(t, list.Data, "stripe")
	if !bk.Available || !bk.Default || !bk.Enabled || !bk.Ready || bk.Reason != "" || bk.Mode != "simulator" || !bk.Test ||
		bk.RefundMode != contracts.PaymentRefundModeAPI {
		t.Fatalf("bkash by default: %+v", bk)
	}
	if st.Available || st.Reason != contracts.PaymentReasonNotInPack {
		t.Fatalf("stripe in BD: %+v", st)
	}
	sv := testkit.JSON[payments.SettingsView](t, h.do(t, "GET", "/v1/payments/settings", h.owner(t, bd), nil))
	if strings.Join(sv.ProvidersEnabled, ",") != "bkash" || !sv.ProvidersEnabledDefault || strings.Join(sv.Pack.EnabledByDefault, ",") != "bkash" ||
		strings.Join(sv.Pack.Methods, ",") != "cod,bkash" {
		t.Fatalf("settings view by default: %+v", sv)
	}
	// the merchant disables bKash: a payment by the default provider → 503 provider_disabled (ADR-0021 §10); the list
	// becomes explicit (and empty)
	testkit.Status(t, h.do(t, "POST", "/v1/payments/providers/bkash/disable", h.owner(t, bd), nil), 200)
	if _, err := h.port.CreatePayment(h.ctx, bd, h.request(50000, "BDT", "")); !errors.Is(err, contracts.ErrProviderDisabled) ||
		apperr.From(err).Meta["reason"] != contracts.PaymentReasonDisabled {
		t.Fatalf("disabled provider: %v", err)
	}
	sv = testkit.JSON[payments.SettingsView](t, h.do(t, "GET", "/v1/payments/settings", h.owner(t, bd), nil))
	if len(sv.ProvidersEnabled) != 0 || sv.ProvidersEnabledDefault {
		t.Fatalf("settings view after disabling bkash: %+v", sv)
	}
	// viewers cannot enable; owners can; Stripe cannot be enabled in BD (no cards for BD shoppers at launch)
	testkit.Status(t, h.do(t, "POST", "/v1/payments/providers/bkash/enable", h.owner(t, bd, "viewer"), nil), 403)
	h.enable(t, bd, "bkash")
	problem(t, h.do(t, "POST", "/v1/payments/providers/stripe/enable", h.owner(t, bd), nil), 422, "provider_unavailable")
	problem(t, h.do(t, "PUT", "/v1/payments/settings", h.owner(t, bd), map[string]any{"providers_enabled": []string{"bkash", "stripe"}}), 422, "provider_unavailable")
	// nor Nagad: Owletly's own subscription rail only (founders, 2026-12-07)
	problem(t, h.do(t, "POST", "/v1/payments/providers/nagad/enable", h.owner(t, bd), nil), 404, "not_found")
	problem(t, h.do(t, "PUT", "/v1/payments/settings", h.owner(t, bd), map[string]any{"providers_enabled": []string{"bkash", "nagad"}}), 422, "provider_unavailable")
	list = testkit.JSON[providersResp](t, h.do(t, "GET", "/v1/payments/providers", h.owner(t, bd), nil))
	if bk := providerOf(t, list.Data, "bkash"); !bk.Enabled || !bk.Ready || bk.Reason != "" || bk.Account == nil || bk.Account.Status != "active" {
		t.Fatalf("bkash enabled: %+v", bk)
	}
	connected := map[string]int{}
	for _, ev := range h.events(t, bd, contracts.EventProviderConnected) {
		connected[ev["provider"].(string)]++
	}
	if len(connected) != 1 || connected["bkash"] != 1 {
		t.Fatalf("connected events: %+v", connected)
	}
	// a provider the pack does not offer is refused with a reason
	_, err := h.port.CreatePayment(h.ctx, bd, h.request(50000, "BDT", "stripe"))
	if !errors.Is(err, contracts.ErrProviderUnavailable) || apperr.From(err).Meta["reason"] != contracts.PaymentReasonNotInPack {
		t.Fatalf("stripe for BD: %v", err)
	}

	// INTL (Australia): Stripe offered, bKash not
	h.enable(t, au, "stripe")
	problem(t, h.do(t, "POST", "/v1/payments/providers/bkash/enable", h.owner(t, au), nil), 422, "provider_unavailable")
	ps, err := h.port.ListProviders(h.ctx, au)
	if err != nil || ps[0].Name != "stripe" || !ps[0].Default || !ps[0].Enabled || !ps[0].Ready || ps[1].Available {
		t.Fatalf("AU providers %+v %v", ps, err)
	}
	if !ps[0].Available || len(ps[0].Methods) != 1 || ps[0].Methods[0] != countrypack.MethodCard {
		t.Fatalf("AU stripe methods %+v", ps[0])
	}

	// the per-provider kill switch: 503 provider_disabled for new payments
	h.setFlag(t, &bd, "payments.provider.bkash.enabled", false)
	_, err = h.port.CreatePayment(h.ctx, bd, h.request(50000, "BDT", ""))
	if !errors.Is(err, contracts.ErrProviderDisabled) || apperr.From(err).Meta["reason"] != contracts.PaymentReasonKilled || apperr.From(err).Status() != 503 {
		t.Fatalf("killed: %v", err)
	}
	list = testkit.JSON[providersResp](t, h.do(t, "GET", "/v1/payments/providers", h.owner(t, bd), nil))
	if bk := providerOf(t, list.Data, "bkash"); !bk.Killed || bk.Enabled || bk.Reason != contracts.PaymentReasonKilled {
		t.Fatalf("killed view: %+v", bk)
	}
	h.setFlag(t, &bd, "payments.provider.bkash.enabled", true)

	// disabling again: provider_disabled, account disabled, disconnected event
	testkit.Status(t, h.do(t, "POST", "/v1/payments/providers/bkash/disable", h.owner(t, bd), nil), 200)
	if _, err := h.port.CreatePayment(h.ctx, bd, h.request(50000, "BDT", "")); !errors.Is(err, contracts.ErrProviderDisabled) {
		t.Fatalf("after disable: %v", err)
	}
	if evs := h.events(t, bd, contracts.EventProviderDisconnect); len(evs) != 1 {
		t.Fatalf("disconnected event: %+v", evs)
	}
}

func TestBkashCheckoutThroughTheSimulator(t *testing.T) {
	h := newHarness(t)
	bd := h.tenant(t, "BD")
	h.enable(t, bd, "bkash")

	req := h.request(125000, "BDT", "")
	a, err := h.port.CreatePayment(h.ctx, bd, req)
	if err != nil {
		t.Fatal(err)
	}
	if a.Status != contracts.PaymentRequiresAction || a.Provider != "bkash" || a.Mode != "simulator" || a.Number != 1 ||
		a.Amount != money.BDT(125000) || a.ExpiresAt == nil || a.ExpiresAt.Sub(h.env.Clock.Now()) != 30*time.Minute {
		t.Fatalf("created %+v", a)
	}
	tok := simToken(t, a.NextAction)

	// idempotency: same key and request → same attempt; same key, other amount → 422
	again, err := h.port.CreatePayment(h.ctx, bd, req)
	if err != nil || again.ID != a.ID {
		t.Fatalf("idempotent replay %+v %v", again, err)
	}
	changed := req
	changed.Amount = money.BDT(1)
	if _, err := h.port.CreatePayment(h.ctx, bd, changed); !errors.Is(err, contracts.ErrPaymentIdempotencyReused) {
		t.Fatalf("key reuse: %v", err)
	}

	// the TEST page (checkout app) reads the session through the public API
	rec := h.do(t, "GET", "/public/v1/payments/sim/"+tok, "", nil)
	testkit.Status(t, rec, 200)
	page := testkit.JSON[payments.SimPage](t, rec)
	if !page.Test || page.Kind != "payment" || page.Provider != "bkash" || page.Amount != money.BDT(125000) || page.Finished ||
		page.Merchant == "" || strings.Contains(rec.Body.String(), bd.String()) {
		t.Fatalf("sim page %s", rec.Body.String())
	}

	// a client redirect alone never captures: the return endpoint pulls first (still open → stays open)
	_, q := redirectQuery(t, h.do(t, "GET", payments.ReturnPathForTest(h.env.Deps.Config.LinkSecret, bd, a.ID), "", nil))
	if q.Get("status") != contracts.PaymentRequiresAction {
		t.Fatalf("return before paying: %v", q)
	}

	// approve on the TEST page → signed hint (bKash is unsigned: authorised + capture) → execute → captured
	page = h.complete(t, tok, payment.OutcomeApprove)
	if !page.Finished || !strings.Contains(page.RedirectURL, "/public/v1/payments/return/") || !strings.Contains(page.RedirectURL, "status=success") {
		t.Fatalf("after approve: %+v", page)
	}
	got, err := h.port.GetAttempt(h.ctx, bd, a.ID)
	if err != nil || got.Status != contracts.PaymentCaptured || got.AmountCaptured != money.BDT(125000) || got.CapturedAt == nil ||
		got.Fee == nil || got.Fee.Minor != 1875 || got.Net == nil || got.Net.Minor != 123125 {
		t.Fatalf("captured %+v %v", got, err)
	}
	// the payer's browser follows the TEST page redirect: our return endpoint → the merchant's return URL
	target, q := redirectQuery(t, h.do(t, "GET", returnPath(t, page.RedirectURL), "", nil))
	if target != "https://shop.test/thanks" || q.Get("status") != contracts.PaymentCaptured || q.Get("payment_attempt") != a.ID.String() {
		t.Fatalf("return redirect %s %v", target, q)
	}
	// events: created, captured (no PII in payloads)
	created, captured := h.events(t, bd, contracts.EventPaymentCreated), h.events(t, bd, contracts.EventPaymentCaptured)
	if len(created) != 1 || len(captured) != 1 {
		t.Fatalf("events created=%d captured=%d", len(created), len(captured))
	}
	ev := captured[0]
	if ev["attempt_id"] != a.ID.String() || ev["purpose"] != "order_prepayment" || ev["ref_type"] != "checkout.session" ||
		ev["status"] != "captured" || ev["fee"] == nil || ev["net"] == nil {
		t.Fatalf("captured payload %+v", ev)
	}
	for _, evs := range [][]map[string]any{created, captured} {
		for k := range evs[0] {
			if strings.Contains(k, "phone") || strings.Contains(k, "email") || strings.Contains(k, "name") || strings.Contains(k, "customer") {
				t.Fatalf("PII field %q in event payload", k)
			}
		}
	}
	// webhook trail: the signed hint was recorded once (unverified: bKash) and processed
	d := h.attempt(t, bd, a.ID)
	if len(d.Webhooks) < 1 || d.Webhooks[len(d.Webhooks)-1].Verified || d.Webhooks[0].PayloadDigest == "" {
		t.Fatalf("webhooks %+v", d.Webhooks)
	}
	if d.PaymentMethod == nil || d.PaymentMethod.Type != "bkash" || len(d.PaymentMethod.Last4) != 4 {
		t.Fatalf("payment method %+v", d.PaymentMethod)
	}
	// the TEST page cannot be replayed into a second capture
	h.complete(t, tok, payment.OutcomeApprove)
	if n := len(h.events(t, bd, contracts.EventPaymentCaptured)); n != 1 {
		t.Fatalf("captured events after replay: %d", n)
	}

	// a second attempt for the same ref gets number 2
	req2 := req
	req2.IdempotencyKey = "second-" + uuid.NewString()
	b, err := h.port.CreatePayment(h.ctx, bd, req2)
	if err != nil || b.Number != 2 {
		t.Fatalf("second attempt %+v %v", b, err)
	}
	list, err := h.port.AttemptsFor(h.ctx, bd, req.RefType, req.RefID)
	if err != nil || len(list) != 2 || list[0].ID != b.ID {
		t.Fatalf("attempts for ref %+v %v", list, err)
	}
}

func TestDeclineCancelAndExpiry(t *testing.T) {
	h := newHarness(t)
	bd, au := h.tenant(t, "BD"), h.tenant(t, "AU")
	h.enable(t, bd, "bkash")
	h.enable(t, au, "stripe")

	// decline → failed (wallet: insufficient balance)
	a, err := h.port.CreatePayment(h.ctx, bd, h.request(10000, "BDT", ""))
	if err != nil {
		t.Fatal(err)
	}
	page := h.complete(t, simToken(t, a.NextAction), payment.OutcomeDecline)
	got, _ := h.port.GetAttempt(h.ctx, bd, a.ID)
	if got.Status != contracts.PaymentFailed || got.FailureCode != "insufficient_balance" {
		t.Fatalf("declined %+v", got)
	}
	target, q := redirectQuery(t, h.do(t, "GET", returnPath(t, page.RedirectURL), "", nil))
	if target != "https://shop.test/cart" || q.Get("status") != "failed" {
		t.Fatalf("failed return %s %v", target, q)
	}
	if len(h.events(t, bd, contracts.EventPaymentFailed)) != 1 {
		t.Fatal("failed event")
	}

	// cancel on the TEST page → cancelled
	b, _ := h.port.CreatePayment(h.ctx, bd, h.request(10000, "BDT", ""))
	h.complete(t, simToken(t, b.NextAction), payment.OutcomeCancel)
	if got, _ := h.port.GetAttempt(h.ctx, bd, b.ID); got.Status != contracts.PaymentCancelled {
		t.Fatalf("cancelled %+v", got)
	}
	if len(h.events(t, bd, contracts.EventPaymentCancelled)) != 1 {
		t.Fatal("cancelled event")
	}

	// card (Stripe simulator, AU): cancel from the provider page (cancel URL) closes the session
	c, err := h.port.CreatePayment(h.ctx, au, h.request(4999, "AUD", ""))
	if err != nil {
		t.Fatal(err)
	}
	page = h.complete(t, simToken(t, c.NextAction), payment.OutcomeCancel)
	if !strings.Contains(page.RedirectURL, "cancelled=1") {
		t.Fatalf("stripe sim cancel redirect %s", page.RedirectURL)
	}
	_, q = redirectQuery(t, h.do(t, "GET", returnPath(t, page.RedirectURL), "", nil))
	if q.Get("status") != contracts.PaymentCancelled {
		t.Fatalf("stripe cancel return %v", q)
	}

	// the caller cancels an open attempt (shopper switched to cash on delivery)
	e, _ := h.port.CreatePayment(h.ctx, au, h.request(2500, "AUD", ""))
	ce, err := h.port.CancelAttempt(h.ctx, au, e.ID, "switched to COD")
	if err != nil || ce.Status != contracts.PaymentCancelled {
		t.Fatalf("cancel open %+v %v", ce, err)
	}
	// a cancelled session cannot be paid any more on the TEST page
	h.complete(t, simToken(t, e.NextAction), payment.OutcomeApprove)
	if got, _ := h.port.GetAttempt(h.ctx, au, e.ID); got.Status != contracts.PaymentCancelled {
		t.Fatalf("paid after cancel: %+v", got)
	}

	// expiry: the job closes attempts past attempt_ttl_minutes (30) and voids the hosted session
	f, _ := h.port.CreatePayment(h.ctx, au, h.request(3000, "AUD", ""))
	g, _ := h.port.CreatePayment(h.ctx, bd, h.request(3000, "BDT", ""))
	h.env.Clock.Advance(29 * time.Minute)
	h.env.RunJobs(t, payments.JobExpire)
	if got, _ := h.port.GetAttempt(h.ctx, au, f.ID); got.Status != contracts.PaymentRequiresAction {
		t.Fatalf("expired too early %+v", got)
	}
	h.env.Clock.Advance(2 * time.Minute)
	h.env.RunJobs(t, payments.JobExpire)
	for _, x := range []struct {
		tenant uuid.UUID
		id     uuid.UUID
	}{{au, f.ID}, {bd, g.ID}} {
		if got, _ := h.port.GetAttempt(h.ctx, x.tenant, x.id); got.Status != contracts.PaymentExpired {
			t.Fatalf("not expired %+v", got)
		}
	}
	if len(h.events(t, au, contracts.EventPaymentExpired)) != 1 || len(h.events(t, bd, contracts.EventPaymentExpired)) != 1 {
		t.Fatal("expired events")
	}
	// paying the expired TEST page later moves no money into a closed bKash attempt (never executed)
	h.complete(t, simToken(t, g.NextAction), payment.OutcomeApprove)
	if got, _ := h.port.GetAttempt(h.ctx, bd, g.ID); got.Status != contracts.PaymentExpired || got.AmountCaptured.Minor != 0 {
		t.Fatalf("bkash executed after expiry %+v", got)
	}
}

func TestRefunds(t *testing.T) {
	h := newHarness(t)
	au := h.tenant(t, "AU")
	h.enable(t, au, "stripe")
	a, err := h.port.CreatePayment(h.ctx, au, h.request(10000, "AUD", ""))
	if err != nil {
		t.Fatal(err)
	}
	h.complete(t, simToken(t, a.NextAction), payment.OutcomeApprove)
	path := "/v1/payments/attempts/" + a.ID.String() + "/refund"

	// permission payments.refund: viewers cannot refund
	testkit.Status(t, h.do(t, "POST", path, h.owner(t, au, "viewer"), map[string]any{"amount": money.New(100, "AUD")}), 403)
	// above what was captured → 422, nothing refunded
	problem(t, h.do(t, "POST", path, h.owner(t, au), map[string]any{"amount": money.New(10001, "AUD")}), 422, "refund_exceeds_captured")
	problem(t, h.do(t, "POST", path, h.owner(t, au), map[string]any{"amount": money.New(100, "USD")}), 400, "validation_failed")
	// partial, then the rest
	rec := h.do(t, "POST", path, h.owner(t, au), map[string]any{"amount": money.New(2500, "AUD"), "reason": "size exchange"})
	testkit.Status(t, rec, 201)
	r1 := testkit.JSON[payments.Refund](t, rec)
	if r1.Status != "succeeded" || r1.Seq != 1 || r1.Amount != money.New(2500, "AUD") || r1.ProviderRefundID == "" {
		t.Fatalf("refund 1 %+v", r1)
	}
	d := h.attempt(t, au, a.ID)
	if d.Status != contracts.PaymentPartiallyRefunded || d.AmountRefunded.Minor != 2500 || d.AmountRefundable.Minor != 7500 || len(d.Refunds) != 1 {
		t.Fatalf("after partial %+v", d.Attempt)
	}
	problem(t, h.do(t, "POST", path, h.owner(t, au), map[string]any{"amount": money.New(7501, "AUD")}), 422, "refund_exceeds_captured")
	// the refunds flag stops refunds (503) without touching captures
	h.setFlag(t, &au, "payments.refunds", false)
	problem(t, h.do(t, "POST", path, h.owner(t, au), nil), 503, "refunds_disabled")
	h.setFlag(t, &au, "payments.refunds", true)
	rec = h.do(t, "POST", path, h.owner(t, au), nil) // no amount: everything still refundable
	testkit.Status(t, rec, 201)
	d = h.attempt(t, au, a.ID)
	if d.Status != contracts.PaymentRefunded || d.AmountRefunded.Minor != 10000 || d.AmountRefundable.Minor != 0 || len(d.Refunds) != 2 || d.FinishedAt == nil {
		t.Fatalf("after full %+v", d.Attempt)
	}
	problem(t, h.do(t, "POST", path, h.owner(t, au), map[string]any{"amount": money.New(1, "AUD")}), 422, "payment_not_refundable")
	// exactly one refunded event per refund (the simulator's webhook and the API answer do not double count)
	evs := h.events(t, au, contracts.EventPaymentRefunded)
	if len(evs) != 2 {
		t.Fatalf("refunded events %d", len(evs))
	}
	if r, _ := evs[0]["refund"].(map[string]any); r == nil || r["amount"].(map[string]any)["minor"].(float64) != 2500 {
		t.Fatalf("refund payload %+v", evs[0])
	}
	// an open attempt is not refundable
	b, _ := h.port.CreatePayment(h.ctx, au, h.request(500, "AUD", ""))
	if _, err := h.port.Refund(h.ctx, au, b.ID, money.New(500, "AUD"), "x"); !errors.Is(err, contracts.ErrPaymentNotRefundable) {
		t.Fatalf("refund open: %v", err)
	}
	// a captured attempt cannot be cancelled
	if _, err := h.port.CancelAttempt(h.ctx, au, a.ID, "x"); !errors.Is(err, contracts.ErrPaymentNotCancellable) {
		t.Fatalf("cancel refunded: %v", err)
	}
}

func TestAmountsComeFromTheOrder(t *testing.T) {
	h := newHarness(t)
	bd := h.tenant(t, "BD")
	h.enable(t, bd, "bkash")
	o := h.orders.add(80000, "BDT")
	req := contracts.PaymentRequest{Purpose: contracts.PaymentPurposeOrderPrepayment, RefType: "sales.order", RefID: o.ID,
		Amount: money.BDT(90000), ReturnURL: "https://shop.test/ok", IdempotencyKey: "o-1"}
	// port: more than the order total, or another currency → amount_mismatch; unknown order → ref_not_found
	if _, err := h.port.CreatePayment(h.ctx, bd, req); !errors.Is(err, contracts.ErrAmountMismatch) {
		t.Fatalf("over total: %v", err)
	}
	req.Amount = money.New(80000, "USD")
	if _, err := h.port.CreatePayment(h.ctx, bd, req); !errors.Is(err, contracts.ErrAmountMismatch) && !errors.Is(err, contracts.ErrCurrencyUnsupported) {
		t.Fatalf("currency: %v", err)
	}
	req.RefID = uuid.New()
	req.Amount = money.BDT(100)
	if _, err := h.port.CreatePayment(h.ctx, bd, req); !apperr.HasCode(err, "ref_not_found") {
		t.Fatalf("unknown order: %v", err)
	}

	// console: the amount is computed from the order; a client amount must match or is rejected
	tok := h.owner(t, bd)
	body := map[string]any{"ref_id": o.ID, "return_url": "https://shop.test/ok", "amount": money.BDT(1)}
	problem(t, h.do(t, "POST", "/v1/payments/attempts", tok, body), 422, "amount_mismatch")
	delete(body, "amount")
	rec := h.do(t, "POST", "/v1/payments/attempts", tok, body, "Idempotency-Key", "console-1")
	testkit.Status(t, rec, 201)
	a := testkit.JSON[payments.Attempt](t, rec)
	if a.Amount != money.BDT(80000) || a.RefType != "sales.order" || a.Description != "Order "+o.Number {
		t.Fatalf("console attempt %+v", a)
	}
	h.complete(t, simToken(t, a.NextAction), payment.OutcomeApprove)
	// fully paid online: nothing due, and the port refuses more than the total
	problem(t, h.do(t, "POST", "/v1/payments/attempts", tok, body), 422, "nothing_due")
	req = contracts.PaymentRequest{Purpose: contracts.PaymentPurposeAdvanceFee, RefType: "sales.order", RefID: o.ID,
		Amount: money.BDT(100), ReturnURL: "https://shop.test/ok", IdempotencyKey: "o-2"}
	if _, err := h.port.CreatePayment(h.ctx, bd, req); !errors.Is(err, contracts.ErrAmountMismatch) {
		t.Fatalf("beyond paid total: %v", err)
	}
	// malformed requests
	bad := contracts.PaymentRequest{Purpose: "tip", RefType: "Sales", Amount: money.BDT(-1), ReturnURL: "javascript:alert(1)"}
	err := func() error { _, err := h.port.CreatePayment(h.ctx, bd, bad); return err }()
	if e := apperr.From(err); e.Code != "validation_failed" || len(e.Fields) < 5 {
		t.Fatalf("validation: %+v", e)
	}
}

func TestTenantIsolation(t *testing.T) {
	h := newHarness(t)
	a, b := h.tenant(t, "BD"), h.tenant(t, "BD")
	h.enable(t, a, "bkash")
	at, err := h.port.CreatePayment(h.ctx, a, h.request(1000, "BDT", ""))
	if err != nil {
		t.Fatal(err)
	}
	// tenant B sees nothing of tenant A (RLS)
	testkit.Status(t, h.do(t, "GET", "/v1/payments/attempts/"+at.ID.String(), h.owner(t, b), nil), 404)
	page := testkit.JSON[httpx.Page[payments.Attempt]](t, h.do(t, "GET", "/v1/payments/attempts", h.owner(t, b), nil))
	if len(page.Data) != 0 {
		t.Fatal("tenant leak in list")
	}
	if _, err := h.port.GetAttempt(h.ctx, b, at.ID); !errors.Is(err, contracts.ErrPaymentAttemptNotFound) {
		t.Fatalf("port leak: %v", err)
	}
	if _, err := h.port.Refund(h.ctx, b, at.ID, money.BDT(1), ""); !apperr.IsNotFound(err) {
		t.Fatalf("refund across tenants: %v", err)
	}
	testkit.Status(t, h.do(t, "POST", "/v1/payments/attempts/"+at.ID.String()+"/cancel", h.owner(t, b), nil), 404)
	if n := h.count(t, b, `SELECT count(*) FROM payments.attempts`); n != 0 {
		t.Fatalf("RLS: tenant B counts %d attempts", n)
	}
	// tenant A lists with filters and pagination
	for i := 0; i < 3; i++ {
		if _, err := h.port.CreatePayment(h.ctx, a, h.request(1000, "BDT", "")); err != nil {
			t.Fatal(err)
		}
	}
	p1 := testkit.JSON[httpx.Page[payments.Attempt]](t, h.do(t, "GET", "/v1/payments/attempts?limit=2&status=requires_action", h.owner(t, a), nil))
	if len(p1.Data) != 2 || p1.NextCursor == "" {
		t.Fatalf("page 1 %+v", p1)
	}
	p2 := testkit.JSON[httpx.Page[payments.Attempt]](t, h.do(t, "GET", "/v1/payments/attempts?limit=2&status=requires_action&cursor="+p1.NextCursor, h.owner(t, a), nil))
	if len(p2.Data) != 2 || p2.Data[0].ID == p1.Data[1].ID {
		t.Fatalf("page 2 %+v", p2)
	}
}
