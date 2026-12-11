package shield_test

import (
	"strings"
	"testing"
)

// TestAdvanceFeeNeverOffersNagad: founders, 2026-12-07 — "Nagad only for our subscriptions". New advance fees go
// through payments, whose Bangladesh pack offers bKash only: the advance page lists no Nagad and refuses it. (With
// bKash switched off no provider is usable and the advance goes to manual review instead, never to Nagad:
// TestAdvanceFeeThroughPaymentsDecisionPaths.)
func TestAdvanceFeeNeverOffersNagad(t *testing.T) {
	h := newPayHarness(t)
	_, token := h.advanceOrder(t, "+8801711000603", 150000, 12000)
	pv := h.publicView(t, token)
	if strings.Join(pv.Providers, ",") != "bkash" || pv.Provider != "bkash" {
		t.Fatalf("advance page providers %v (%s)", pv.Providers, pv.Provider)
	}
	for _, o := range pv.ProviderOptions {
		if o.Name == "nagad" {
			t.Fatalf("nagad option %+v", o)
		}
	}
	if rec := h.env.Do(t, "POST", "/public/v1/shield/advance/"+token+"/pay", "", map[string]any{"provider": "nagad"}); rec.Code != 400 {
		t.Fatalf("nagad accepted: %d %s", rec.Code, rec.Body.String())
	}
}
