package integrations

import (
	"context"
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// BUG-0501: in simulator mode the bKash credential api_version v2 resolves to the bkash simulator's BkashV2 view (Auth &
// Capture, Void of a hold), sharing the one instance's sessions and TEST pages; without it (or with v1.2.0-beta) the
// instance itself, as before. Other names ignore it.
func TestHubPaymentBkashAPIVersionInSimulatorMode(t *testing.T) {
	h := NewHub(Options{Mode: config.ModeSimulator, WebhookSecret: hubSecret, PublicBaseURL: "http://localhost:5175/"})
	v1, _ := h.Payment(payment.NameBkash, nil)
	named, _ := h.Payment(payment.NameBkash, map[string]string{payment.CredAPIVersion: payment.BkashAPIV1})
	v2, err := h.Payment(payment.NameBkash, map[string]string{payment.CredAPIVersion: payment.BkashAPIV2})
	if err != nil || named != v1 {
		t.Fatalf("v1: %v (%T vs %T)", err, named, v1)
	}
	if c := v2.Capabilities(); !c.AuthCapture || !c.Void || !c.ConfirmRequired {
		t.Fatalf("v2 view capabilities %+v", c)
	}
	if v1.Capabilities().AuthCapture {
		t.Fatal("the v1 instance must keep v1.2.0-beta's capabilities")
	}
	sim1, _ := payment.AsSimulator(v1)
	sim2, err := payment.AsSimulator(v2)
	if err != nil || sim1 != sim2 {
		t.Fatalf("the v2 view must be the same simulator: %v", err)
	}
	req := hubPayReq(t, "hub-v2", "BDT")
	req.CaptureMethod = payment.CaptureManual
	a, err := v2.CreatePayment(context.Background(), req)
	must.NoErr(t, err, "manual capture on the v2 view")
	if g, err := v1.Retrieve(context.Background(), a.ID); err != nil || g.Amount != money.New(150000, "BDT") {
		t.Fatalf("the v1 instance sees the v2 payment: %+v %v", g, err)
	}
	st, _ := h.Payment(payment.NameStripe, map[string]string{payment.CredAPIVersion: payment.BkashAPIV2})
	if _, err := payment.AsSimulator(st); err != nil || !st.Capabilities().Recurring {
		t.Fatalf("stripe ignores the bKash version: %v", err)
	}
}
