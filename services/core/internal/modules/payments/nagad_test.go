package payments_test

import (
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// TestNagadIsFirstClassInBangladesh: founders' decision of 2026-12-02 — bKash and Nagad are BOTH first-class
// Bangladesh providers: offered by the pack, enabled by default (kill flags on by default), ready in simulator mode;
// bKash stays the default. Nagad never reaches another country; its credentials are masked tenant settings with an
// operator-only base_url (R11).
func TestNagadIsFirstClassInBangladesh(t *testing.T) {
	h := newHarness(t)
	bd, au := h.tenant(t, "BD"), h.tenant(t, "AU")

	// the manifest: every provider's kill switch is on (= provider allowed) by default
	defaults := map[string]bool{}
	for _, f := range h.mod.Manifest().Flags {
		defaults[f.Key] = f.Default
	}
	for _, k := range []string{"payments.provider.bkash.enabled", "payments.provider.nagad.enabled", "payments.provider.stripe.enabled"} {
		if v, ok := defaults[k]; !ok || !v {
			t.Fatalf("flag %s default %v (present %v): %+v", k, v, ok, defaults)
		}
	}

	list := testkit.JSON[providersResp](t, h.do(t, "GET", "/v1/payments/providers", h.owner(t, bd), nil))
	ng, bk := providerOf(t, list.Data, "nagad"), providerOf(t, list.Data, "bkash")
	if !ng.Available || ng.Default || !ng.Enabled || !ng.Ready || ng.Killed || ng.Reason != "" || len(ng.Methods) != 1 || ng.Methods[0] != "nagad" ||
		ng.RefundMode != contracts.PaymentRefundModeManual || !bk.Default || !bk.Enabled || list.Data[0].Name != "bkash" || list.Data[1].Name != "nagad" {
		t.Fatalf("BD providers: nagad %+v bkash %+v", ng, bk)
	}
	if ng.Capabilities == nil || ng.Capabilities.ConfirmRequired || ng.Capabilities.SignedWebhooks || !ng.Capabilities.ManualRefunds {
		t.Fatalf("nagad capabilities %+v", ng.Capabilities)
	}

	// outside Bangladesh Nagad does not exist (neither enabled by default nor enableable)
	ps, err := h.port.ListProviders(h.ctx, au)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if (p.Name == "nagad" || p.Name == "bkash") && (p.Available || p.Enabled || p.Reason != contracts.PaymentReasonNotInPack) {
			t.Fatalf("AU %s: %+v", p.Name, p)
		}
	}
	problem(t, h.do(t, "POST", "/v1/payments/providers/nagad/enable", h.owner(t, au), nil), 422, "provider_unavailable")
	if _, err := h.port.CreatePayment(h.ctx, au, h.request(1000, "AUD", "nagad")); !errors.Is(err, contracts.ErrProviderUnavailable) {
		t.Fatalf("nagad in AU: %v", err)
	}

	// the merchant's Nagad credentials: the private key is write-only (masked), base_url operator-only
	rec := h.do(t, "PUT", "/v1/payments/settings", h.owner(t, bd), map[string]any{"credentials": map[string]any{"nagad": map[string]any{
		"merchant_id": "683002007104225", "merchant_number": "01711428036", "merchant_private_key": "-----BEGIN PRIVATE KEY-----MIIEvQIBADANBgkqhkiG9w0BAQEFAASC",
		"pg_public_key": "MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEA"}}})
	testkit.Status(t, rec, 200)
	view := testkit.JSON[payments.SettingsView](t, rec)
	nc, _ := view.Credentials["nagad"].(map[string]any)
	if nc["merchant_id"] != "683002007104225" || strings.Contains(nc["merchant_private_key"].(string), "BEGIN") || nc["complete"] != true {
		t.Fatalf("nagad credentials view %+v", nc)
	}
	if !strings.Contains(strings.Join(view.OperatorOnly, ","), "credentials.nagad.base_url") {
		t.Fatalf("operator-only keys %v", view.OperatorOnly)
	}
	problem(t, h.do(t, "PUT", "/v1/payments/settings", h.owner(t, bd), map[string]any{"credentials": map[string]any{"nagad": map[string]any{
		"base_url": "https://evil.example"}}}), 403, "setting_operator_only")
}

// TestNagadPaymentsThroughTheSimulator: approve (captured without an execute step), decline, expiry, the unsigned
// callback that is only a hint (D-057), and the per-provider kill switch that stops new Nagad payments only.
func TestNagadPaymentsThroughTheSimulator(t *testing.T) {
	h := newHarness(t)
	bd := h.tenant(t, "BD")

	// approve: Nagad completes on its side (no ConfirmRequired): approved on the TEST page = captured
	a, err := h.port.CreatePayment(h.ctx, bd, h.request(12000, "BDT", "nagad"))
	if err != nil || a.Provider != "nagad" || a.NextAction.Type != contracts.PaymentNextRedirect || !strings.Contains(a.NextAction.URL, payment.SimPagePath) {
		t.Fatalf("nagad payment: %+v %v", a, err)
	}
	// an unsigned "Success" callback before the payer approved changes nothing: the pulled state decides (D-057)
	d := h.attempt(t, bd, a.ID)
	if d.ProviderRef == "" {
		t.Fatalf("no provider ref: %+v", d.Attempt)
	}
	hint := "/hooks/payments/nagad?" + url.Values{"payment_ref_id": {d.ProviderRef}, "status": {"Success"}}.Encode()
	testkit.Status(t, h.do(t, "GET", hint, "", nil), 200)
	if got, _ := h.port.GetAttempt(h.ctx, bd, a.ID); got.Status != contracts.PaymentRequiresAction {
		t.Fatalf("a forged success callback captured the payment: %+v", got)
	}
	// unknown payment refs are acknowledged and ignored
	testkit.Status(t, h.do(t, "GET", "/hooks/payments/nagad?payment_ref_id=NOPE-1&status=Success", "", nil), 200)

	page := h.complete(t, simToken(t, a.NextAction), payment.OutcomeApprove)
	if !page.Finished {
		t.Fatalf("TEST page %+v", page)
	}
	// Nagad sends the payer back with ?payment_ref_id=&status= (the simulator mimics it)
	if !strings.Contains(page.RedirectURL, "payment_ref_id=") || !strings.Contains(page.RedirectURL, "status=Success") {
		t.Fatalf("nagad return %q", page.RedirectURL)
	}
	h.env.Drain(t)
	got, err := h.port.GetAttempt(h.ctx, bd, a.ID)
	if err != nil || got.Status != contracts.PaymentCaptured || got.AmountCaptured.Minor != 12000 || got.Provider != "nagad" {
		t.Fatalf("nagad capture: %+v %v", got, err)
	}
	if evs := h.events(t, bd, contracts.EventPaymentCaptured); len(evs) != 1 || evs[0]["provider"] != "nagad" {
		t.Fatalf("captured events %+v", evs)
	}

	// decline: failed, nothing captured
	b, err := h.port.CreatePayment(h.ctx, bd, h.request(5000, "BDT", "nagad"))
	if err != nil {
		t.Fatal(err)
	}
	h.complete(t, simToken(t, b.NextAction), payment.OutcomeDecline)
	h.env.Drain(t)
	if got, _ := h.port.GetAttempt(h.ctx, bd, b.ID); got.Status != contracts.PaymentFailed || got.AmountCaptured.Minor != 0 {
		t.Fatalf("nagad decline: %+v", got)
	}

	// expiry: an abandoned Nagad session expires (the attempt TTL, then the expire action / job)
	c, err := h.port.CreatePayment(h.ctx, bd, h.request(7000, "BDT", "nagad"))
	if err != nil {
		t.Fatal(err)
	}
	h.env.Clock.Advance(31 * time.Minute)
	if out := h.action(t, bd, payments.ActionExpireAttempts, map[string]any{}); out["expired"].(float64) < 1 {
		t.Fatalf("expire action %+v", out)
	}
	if got, _ := h.port.GetAttempt(h.ctx, bd, c.ID); got.Status != contracts.PaymentExpired {
		t.Fatalf("nagad expiry: %+v", got)
	}

	// the per-provider kill switch stops new Nagad payments only; bKash keeps working; the open attempt finishes
	open, err := h.port.CreatePayment(h.ctx, bd, h.request(3000, "BDT", "nagad"))
	if err != nil {
		t.Fatal(err)
	}
	h.setFlag(t, &bd, "payments.provider.nagad.enabled", false)
	if _, err := h.port.CreatePayment(h.ctx, bd, h.request(3000, "BDT", "nagad")); !errors.Is(err, contracts.ErrProviderDisabled) ||
		apperr.From(err).Meta["reason"] != contracts.PaymentReasonKilled {
		t.Fatalf("killed nagad: %v", err)
	}
	list := testkit.JSON[providersResp](t, h.do(t, "GET", "/v1/payments/providers", h.owner(t, bd), nil))
	if ng := providerOf(t, list.Data, "nagad"); !ng.Killed || ng.Enabled || ng.Reason != contracts.PaymentReasonKilled {
		t.Fatalf("killed nagad view %+v", ng)
	}
	if bk, err := h.port.CreatePayment(h.ctx, bd, h.request(3000, "BDT", "bkash")); err != nil || bk.Provider != "bkash" {
		t.Fatalf("bkash while nagad is killed: %+v %v", bk, err)
	}
	h.complete(t, simToken(t, open.NextAction), payment.OutcomeApprove)
	h.env.Drain(t)
	if got, _ := h.port.GetAttempt(h.ctx, bd, open.ID); got.Status != contracts.PaymentCaptured {
		t.Fatalf("an attempt started before the kill must finish: %+v", got)
	}
	h.setFlag(t, &bd, "payments.provider.nagad.enabled", true)
	// and the bKash kill switch leaves Nagad alone
	h.setFlag(t, &bd, "payments.provider.bkash.enabled", false)
	if _, err := h.port.CreatePayment(h.ctx, bd, h.request(3000, "BDT", "")); !errors.Is(err, contracts.ErrProviderDisabled) {
		t.Fatalf("default (bkash) killed: %v", err)
	}
	if ng, err := h.port.CreatePayment(h.ctx, bd, h.request(3000, "BDT", "nagad")); err != nil || ng.Provider != "nagad" {
		t.Fatalf("nagad while bkash is killed: %+v %v", ng, err)
	}
}

// TestNagadRefundsAreManual: Nagad has no refund API, so a refund is a PENDING manual record (never sent to the
// provider): the merchant refunds in the Nagad merchant panel, then confirms it with Nagad's reference
// (payments.payment.refunded follows, origin manual) or cancels it.
func TestNagadRefundsAreManual(t *testing.T) {
	h := newHarness(t)
	bd := h.tenant(t, "BD")
	tok := h.owner(t, bd)
	pay := func(minor int64) contracts.PaymentAttempt {
		t.Helper()
		a, err := h.port.CreatePayment(h.ctx, bd, h.request(minor, "BDT", "nagad"))
		if err != nil {
			t.Fatal(err)
		}
		h.complete(t, simToken(t, a.NextAction), payment.OutcomeApprove)
		h.env.Drain(t)
		return a
	}
	a := pay(20000)
	if d := h.attempt(t, bd, a.ID); d.RefundMode != contracts.PaymentRefundModeManual {
		t.Fatalf("attempt refund mode %q", d.RefundMode)
	}

	// a partial refund through the port: pending, manual, money not moved yet
	r, err := h.port.Refund(h.ctx, bd, a.ID, money.New(5000, "BDT"), "one item returned")
	if err != nil || r.Status != contracts.PaymentRefundPending || r.Origin != contracts.PaymentRefundOriginManual || r.ExternalRef != "" {
		t.Fatalf("manual refund %+v %v", r, err)
	}
	if got, _ := h.port.GetAttempt(h.ctx, bd, a.ID); got.Status != contracts.PaymentCaptured || got.AmountRefunded.Minor != 0 {
		t.Fatalf("a pending manual refund moved money: %+v", got)
	}
	if evs := h.events(t, bd, contracts.EventPaymentRefunded); len(evs) != 0 {
		t.Fatalf("refunded before the confirmation: %+v", evs)
	}
	// one pending refund per attempt; the reconcile job never sends a manual refund to the provider
	if _, err := h.port.Refund(h.ctx, bd, a.ID, money.New(1000, "BDT"), "again"); !errors.Is(err, contracts.ErrRefundInProgress) {
		t.Fatalf("second refund: %v", err)
	}
	h.env.Clock.Advance(10 * time.Minute)
	h.env.RunJobs(t, payments.JobReconcile)
	if d := h.attempt(t, bd, a.ID); len(d.Refunds) != 1 || d.Refunds[0].Status != contracts.PaymentRefundPending {
		t.Fatalf("reconcile touched the manual refund: %+v", d.Refunds)
	}

	// confirm: the provider's reference is required (never a card number)
	path := "/v1/payments/refunds/" + r.ID.String()
	problem(t, h.do(t, "POST", path+"/confirm", tok, map[string]any{"external_ref": ""}), 400, "validation_failed")
	problem(t, h.do(t, "POST", path+"/confirm", tok, map[string]any{"external_ref": "4111111111111111"}), 400, "validation_failed")
	testkit.Status(t, h.do(t, "POST", path+"/confirm", h.owner(t, bd, "viewer"), map[string]any{"external_ref": "NGD-RF-1"}), 403)
	rec := h.do(t, "POST", path+"/confirm", tok, map[string]any{"external_ref": "NGD-RF-1", "note": "refunded from the merchant panel"})
	testkit.Status(t, rec, 200)
	if got := testkit.JSON[payments.Refund](t, rec); got.Status != contracts.PaymentRefundSucceeded || got.ProviderRefundID != "NGD-RF-1" {
		t.Fatalf("confirmed %+v", got)
	}
	h.env.Drain(t)
	if got, _ := h.port.GetAttempt(h.ctx, bd, a.ID); got.Status != contracts.PaymentPartiallyRefunded || got.AmountRefunded.Minor != 5000 {
		t.Fatalf("after the confirmation: %+v", got)
	}
	evs := h.events(t, bd, contracts.EventPaymentRefunded)
	if len(evs) != 1 {
		t.Fatalf("refunded events %+v", evs)
	}
	if rf, _ := evs[0]["refund"].(map[string]any); rf["origin"] != "manual" || rf["external_ref"] != "NGD-RF-1" {
		t.Fatalf("refunded event refund %+v", evs[0])
	}
	// idempotent confirm; a confirmed refund cannot be cancelled
	testkit.Status(t, h.do(t, "POST", path+"/confirm", tok, map[string]any{"external_ref": "NGD-RF-1"}), 200)
	problem(t, h.do(t, "POST", path+"/cancel", tok, map[string]any{"reason": "oops"}), 409, "refund_not_manual_pending")

	// the rest through HTTP (no amount = everything refundable), then cancelled: the attempt can be refunded again
	rec = h.do(t, "POST", "/v1/payments/attempts/"+a.ID.String()+"/refund", tok, map[string]any{"reason": "order cancelled"})
	testkit.Status(t, rec, 202)
	rest := testkit.JSON[payments.Refund](t, rec)
	if rest.Origin != "manual" || rest.Amount.Minor != 15000 || rest.Status != "pending" {
		t.Fatalf("manual refund of the rest %+v", rest)
	}
	rec = h.do(t, "POST", "/v1/payments/refunds/"+rest.ID.String()+"/cancel", tok, map[string]any{"reason": "the customer kept the order"})
	testkit.Status(t, rec, 200)
	if got := testkit.JSON[payments.Refund](t, rec); got.Status != contracts.PaymentRefundFailed || got.FailureCode != "manual_refund_cancelled" {
		t.Fatalf("cancelled %+v", got)
	}
	if got := h.attempt(t, bd, a.ID); got.AmountRefunded.Minor != 5000 || got.AmountRefundable.Minor != 15000 {
		t.Fatalf("after the cancellation: %+v", got)
	}
	if _, err := h.port.Refund(h.ctx, bd, a.ID, money.New(15000, "BDT"), "finally"); err != nil {
		t.Fatalf("refund after a cancelled manual refund: %v", err)
	}
	// a bKash refund is never manual (refund API)
	b, err := h.port.CreatePayment(h.ctx, bd, h.request(9000, "BDT", "bkash"))
	if err != nil {
		t.Fatal(err)
	}
	h.complete(t, simToken(t, b.NextAction), payment.OutcomeApprove)
	h.env.Drain(t)
	if br, err := h.port.Refund(h.ctx, bd, b.ID, money.New(9000, "BDT"), "x"); err != nil || br.Origin == contracts.PaymentRefundOriginManual {
		t.Fatalf("bkash refund %+v %v", br, err)
	}
	problem(t, h.do(t, "POST", "/v1/payments/refunds/"+r.ID.String()+"/cancel", tok, nil), 409, "refund_not_manual_pending")
}
