package payment

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// BUG-0501: the bkash simulator's BkashV2 view brings bKash's API v2 to simulator mode (Auth & Capture, Void of a hold),
// with the same answers the live v2 adapter gives (bkash.go captureV2 / Void), so the v2 path runs end to end without
// bKash. The v1 instance keeps v1.2.0-beta's semantics; a payment's own API decides how it is captured and voided.

func bkashV2Sim(t *testing.T) (*Simulator, Provider, *hook) {
	t.Helper()
	s, h, _ := newSim(t, NameBkash)
	v2, err := s.BkashV2()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := AsSimulator(v2); err != nil || got != s {
		t.Fatalf("AsSimulator(view): %v", err)
	}
	return s, v2, h
}

func TestSimulatorBkashV2Capabilities(t *testing.T) {
	s, v2, _ := bkashV2Sim(t)
	if c := v2.Capabilities(); !c.AuthCapture || !c.Void || !c.ConfirmRequired || c.SignedWebhooks || c.Recurring {
		t.Fatalf("v2 caps %+v", c)
	}
	if c := s.Capabilities(); c.AuthCapture || c.Void {
		t.Fatalf("the v1 instance changed: %+v", c)
	}
	if s.APIVersion() != BkashAPIV1 || v2.(interface{ APIVersion() string }).APIVersion() != BkashAPIV2 {
		t.Fatal("API versions")
	}
	st, _, _ := newSim(t, NameStripe)
	if _, err := st.BkashV2(); err == nil {
		t.Fatal("only the bkash simulator has a v2 view")
	}
	// manual capture needs v2
	req := payReq(t, "m1", 1000, "BDT")
	req.CaptureMethod = CaptureManual
	if _, err := s.CreatePayment(context.Background(), req); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("manual capture on v1: %v", err)
	}
}

// BUG-0501: a v2 sale: nothing is executed before the payer approves; the approval's capture (execute) takes it.
func TestSimulatorBkashV2Sale(t *testing.T) {
	ctx := context.Background()
	_, v2, h := bkashV2Sim(t)
	a, err := v2.CreatePayment(ctx, payReq(t, "s1", 49900, "BDT"))
	if err != nil {
		t.Fatal(err)
	}
	ck := key(t, PurposeOrderPrepayment, "s1", 1, "capture")
	got, err := v2.Capture(ctx, CaptureRequest{ID: a.ID, IdempotencyKey: ck, ConfirmOnly: true})
	if err != nil || got.Status != StatusRequiresAction || len(h.types()) != 0 {
		t.Fatalf("capture before approval: %+v %v (events %v)", got, err, h.types())
	}
	sim, _ := AsSimulator(v2)
	if v, _ := sim.Complete(ctx, tokenOf(t, a), OutcomeApprove); v.Status != StatusAuthorised {
		t.Fatalf("approval: %s", v.Status)
	}
	if ev := h.last(); ev.Type != EventPaymentAuthorised || ev.NextStep != NextStepCapture || ev.Verified {
		t.Fatalf("approval event %+v", ev)
	}
	got, err = v2.Capture(ctx, CaptureRequest{ID: a.ID, IdempotencyKey: ck, ConfirmOnly: true})
	if err != nil || got.Status != StatusCaptured || got.AmountCaptured != money.New(49900, "BDT") {
		t.Fatalf("execute: %+v %v", got, err)
	}
	if ev := h.last(); ev.Type != EventPaymentSucceeded {
		t.Fatalf("after execute %+v", ev)
	}
	r, err := v2.Refund(ctx, RefundRequest{PaymentID: a.ID, Amount: money.New(10000, "BDT"), IdempotencyKey: key(t, PurposeOrderPrepayment, "s1", 1, "refund-1")})
	if err != nil || r.Status != RefundSucceeded {
		t.Fatalf("refund %+v %v", r, err)
	}
	if _, err := v2.Void(ctx, VoidRequest{ID: a.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "s1", 1, "void")}); err != nil {
		t.Fatalf("void of a paid payment is returned as it is (like the live adapter): %v", err)
	}
}

// BUG-0501: Auth & Capture in the simulator: the approval's capture (ConfirmOnly, however often) only makes the hold;
// the merchant's capture takes part of it, once; refunds go up to what was taken; another hold is voided.
func TestSimulatorBkashV2AuthCaptureVoid(t *testing.T) {
	ctx := context.Background()
	s, v2, h := bkashV2Sim(t)
	hold := func(ref string) Attempt {
		req := payReq(t, ref, 49900, "BDT")
		req.CaptureMethod = CaptureManual
		a, err := v2.CreatePayment(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Complete(ctx, tokenOf(t, a), OutcomeApprove); err != nil {
			t.Fatal(err)
		}
		ck := key(t, PurposeOrderPrepayment, ref, 1, "capture")
		for i := range 2 {
			got, err := v2.Capture(ctx, CaptureRequest{ID: a.ID, IdempotencyKey: ck, ConfirmOnly: true})
			if err != nil || got.Status != StatusAuthorised || got.AmountCaptured.Minor != 0 {
				t.Fatalf("approval %d of %s: %+v %v", i, ref, got, err)
			}
		}
		if ev := h.last(); ev.Type != EventPaymentAuthorised || ev.NextStep != NextStepRetrieve {
			t.Fatalf("the hold's event asks for a capture: %+v", ev)
		}
		return a
	}
	a := hold("h1")
	// a v1 view never voids, even a v2 hold
	if _, err := s.Void(ctx, VoidRequest{ID: a.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "h1", 1, "void")}); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("void through the v1 instance: %v", err)
	}
	part := money.New(30000, "BDT")
	ck := key(t, PurposeOrderPrepayment, "h1", 1, "capture-release")
	got, err := v2.Capture(ctx, CaptureRequest{ID: a.ID, IdempotencyKey: ck, Amount: &part})
	if err != nil || got.Status != StatusCaptured || got.AmountCaptured != part {
		t.Fatalf("partial capture: %+v %v", got, err)
	}
	if again, err := v2.Capture(ctx, CaptureRequest{ID: a.ID, IdempotencyKey: ck}); err != nil || again.AmountCaptured != part {
		t.Fatalf("a second capture: %+v %v", again, err)
	}
	if _, err := v2.Refund(ctx, RefundRequest{PaymentID: a.ID, Amount: money.New(30001, "BDT"), IdempotencyKey: key(t, PurposeOrderPrepayment, "h1", 1, "refund-x")}); err == nil {
		t.Fatal("a refund above what the capture took")
	}
	b := hold("h2")
	v, err := v2.Void(ctx, VoidRequest{ID: b.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "h2", 1, "void")})
	if err != nil || v.Status != StatusVoided || h.last().Type != EventPaymentVoided {
		t.Fatalf("void: %+v %v", v, err)
	}
	if _, err := v2.Capture(ctx, CaptureRequest{ID: b.ID, IdempotencyKey: ck}); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("capture of a voided hold: %v", err)
	}
	// a v1.2.0-beta payment cannot be voided through the v2 view either
	old, _ := s.CreatePayment(ctx, payReq(t, "h0", 1000, "BDT"))
	if _, err := v2.Void(ctx, VoidRequest{ID: old.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "h0", 1, "void")}); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("void of a v1 payment through the v2 view: %v", err)
	}
	// approved but never executed, or not approved at all: bKash cannot cancel it
	req := payReq(t, "h3", 1000, "BDT")
	req.CaptureMethod = CaptureManual
	c, _ := v2.CreatePayment(ctx, req)
	vk := key(t, PurposeOrderPrepayment, "h3", 1, "void")
	if _, err := v2.Void(ctx, VoidRequest{ID: c.ID, IdempotencyKey: vk}); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("void of an open payment: %v", err)
	}
	_, _ = s.Complete(ctx, tokenOf(t, c), OutcomeApprove)
	if _, err := v2.Void(ctx, VoidRequest{ID: c.ID, IdempotencyKey: vk}); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("void of an approved, unexecuted payment: %v", err)
	}
}

// BUG-0501: a hold the merchant neither captures nor voids lapses (voided) after simAuthLapse, like every authorisation.
func TestSimulatorBkashV2HoldLapses(t *testing.T) {
	ctx := context.Background()
	s, h, clk := newSim(t, NameBkash)
	v2, _ := s.BkashV2()
	req := payReq(t, "l1", 1000, "BDT")
	req.CaptureMethod = CaptureManual
	a, _ := v2.CreatePayment(ctx, req)
	_, _ = s.Complete(ctx, tokenOf(t, a), OutcomeApprove)
	clk.Advance(3 * 24 * time.Hour) // the execute comes days after the approval: the hold's lapse counts from it
	if got, err := v2.Capture(ctx, CaptureRequest{ID: a.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "l1", 1, "capture"), ConfirmOnly: true}); err != nil || got.Status != StatusAuthorised {
		t.Fatalf("hold: %+v %v", got, err)
	}
	clk.Advance(simAuthLapse - time.Hour)
	if got, _ := v2.Retrieve(ctx, a.ID); got.Status != StatusAuthorised {
		t.Fatalf("before the lapse: %s", got.Status)
	}
	clk.Advance(2 * time.Hour)
	if got, _ := v2.Retrieve(ctx, a.ID); got.Status != StatusVoided || h.last().Type != EventPaymentVoided {
		t.Fatalf("after the lapse: %s", got.Status)
	}
}

// BUG-0501: a v2 payment stays a v2 payment across a restart (the state file) and when another process adopts its TEST
// page token (the token carries the API and a manual capture): an adopted hold is never captured by its approval.
func TestSimulatorBkashV2Persists(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s1, _ := stateSim(t, NameBkash, dir, nil)
	v2, _ := s1.BkashV2()
	req := payReq(t, "p1", 49900, "BDT")
	req.CaptureMethod = CaptureManual
	a, _ := v2.CreatePayment(ctx, req)
	_, _ = s1.Complete(ctx, tokenOf(t, a), OutcomeApprove)
	if _, err := v2.Capture(ctx, CaptureRequest{ID: a.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "p1", 1, "capture"), ConfirmOnly: true}); err != nil {
		t.Fatal(err)
	}
	_ = s1.Close()
	s2, _ := stateSim(t, NameBkash, dir, nil)
	v2b, _ := s2.BkashV2()
	part := money.New(20000, "BDT")
	got, err := v2b.Capture(ctx, CaptureRequest{ID: a.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "p1", 1, "capture-release"), Amount: &part})
	if err != nil || got.Status != StatusCaptured || got.AmountCaptured != part {
		t.Fatalf("the hold after a restart: %+v %v", got, err)
	}
	// adoption: a process without the state directory sees only the token
	s3, _, clk := newSim(t, NameBkash)
	b, _ := s3.BkashV2()
	req2 := payReq(t, "p2", 1000, "BDT")
	req2.CaptureMethod = CaptureManual
	c, _ := b.CreatePayment(ctx, req2)
	s4 := NewSimulator(ikit.Config{Name: NameBkash, Clock: clk, WebhookSecret: testSecret}, SimOptions{})
	if _, err := s4.Complete(ctx, tokenOf(t, c), OutcomeApprove); err != nil {
		t.Fatal(err)
	}
	ck := key(t, PurposeOrderPrepayment, "p2", 1, "capture")
	for range 2 {
		if got, err := s4.Capture(ctx, CaptureRequest{ID: c.ID, IdempotencyKey: ck, ConfirmOnly: true}); err != nil || got.Status != StatusAuthorised {
			t.Fatalf("an adopted v2 hold: %+v %v", got, err)
		}
	}
}
