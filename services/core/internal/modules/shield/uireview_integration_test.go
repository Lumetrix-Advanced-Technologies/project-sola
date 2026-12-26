package shield_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/courier"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// Regressions from the UI review (2026-12-01).

// A customer who chose bKash / Nagad at checkout (sales stores payment_method "prepaid", everything still due)
// is asked to pay the full amount through the advance flow instead of being auto-approved and shipped with
// nothing collected; collect_prepayment off restores the COD-style scoring.
func TestPrepaidOrderCollectsTheFullAmount(t *testing.T) {
	h := newHarness(t)
	h.setSettings(t, h.env.Tenant, map[string]any{"collect_prepayment": true}) // legacy wallet path, opt-in since ADR-0021
	o := h.newOrder(t, "+8801711000041", 663000, 13000)
	o.PaymentMethod = shield.PaymentMethodPrepaid
	h.orders.put(o)
	h.orderEvent(t, o, contracts.StatusPendingVerification, nil)
	h.settle(t)
	if st := h.orders.status(o.ID); st != contracts.StatusAdvanceRequired {
		t.Fatalf("prepaid order is %s, want advance_required", st)
	}
	v := h.view(t, o.ID)
	if len(v.Advances) != 1 || v.Advances[0].AmountMinor != 663000 || v.Advances[0].Mode != shield.FeeModePrepayment {
		t.Fatalf("advances = %+v", v.Advances)
	}
	h.orders.mu.Lock()
	last := h.orders.transitions[len(h.orders.transitions)-1]
	h.orders.mu.Unlock()
	if !strings.Contains(last, "payment of ৳6,630.00 requested") || strings.Contains(last, ", score)") {
		t.Fatalf("history reason %q", last)
	}

	h.setSettings(t, h.env.Tenant, map[string]any{"collect_prepayment": false})
	o2 := h.newOrder(t, "+8801711000042", 663000, 13000)
	o2.PaymentMethod = shield.PaymentMethodPrepaid
	h.orders.put(o2)
	h.orderEvent(t, o2, contracts.StatusPendingVerification, nil)
	h.settle(t)
	if st := h.orders.status(o2.ID); st == contracts.StatusAdvanceRequired {
		t.Fatalf("collect_prepayment off still asked for the full amount")
	}
}

// The history-driven decision carries a summary (reasons only list adjustments), and order history reads
// "risk N" without the internal basis code.
func TestAssessmentSummaryAndReasonWording(t *testing.T) {
	h := newHarness(t)
	sf := h.courierSim(t, "steadfast")
	sf.SetHistory("+8801711000043", courier.History{Delivered: 6, Returned: 24})
	o := h.newOrder(t, "+8801711000043", 198000, 13000)
	h.orderEvent(t, o, contracts.StatusPendingVerification, nil)
	h.settle(t)
	rec := h.do(t, "GET", "/v1/shield/orders/"+o.ID.String(), nil)
	testkit.Status(t, rec, 200)
	var body struct {
		Assessment struct {
			Summary string `json:"summary"`
			Score   int    `json:"score"`
		} `json:"assessment"`
	}
	must.NoErr(t, json.Unmarshal(rec.Body.Bytes(), &body))
	if !strings.Contains(body.Assessment.Summary, "24 refused or returned out of 30") || !strings.Contains(body.Assessment.Summary, "refusal risk") {
		t.Fatalf("summary %q (score %d)", body.Assessment.Summary, body.Assessment.Score)
	}
	// the verification list carries the exact count of its filter (the console's review-queue badge)
	h.orderEvent(t, h.newOrder(t, "+8801711000044", 198000, 13000), contracts.StatusPendingVerification, nil)
	h.settle(t)
	var page struct {
		Data  []json.RawMessage `json:"data"`
		Total int64             `json:"total"`
	}
	rec = h.do(t, "GET", "/v1/shield/verifications?limit=1", nil)
	testkit.Status(t, rec, 200)
	must.NoErr(t, json.Unmarshal(rec.Body.Bytes(), &page))
	if n := h.queryInt(t, h.env.Tenant, `SELECT count(*) FROM shield.verifications`); len(page.Data) != 1 || page.Total != int64(n) || n < 2 {
		t.Fatalf("verifications page: %d rows, total %d, want %d", len(page.Data), page.Total, n)
	}
	h.orders.mu.Lock()
	defer h.orders.mu.Unlock()
	for _, tr := range h.orders.transitions {
		if strings.Contains(tr, ", score)") {
			t.Fatalf("internal basis code in history: %q", tr)
		}
	}
}

// POST /simulate validates what-if evidence and names nested settings fields like the request.
func TestSimulateValidation(t *testing.T) {
	h := newHarness(t)
	rec := h.do(t, "POST", "/v1/shield/simulate", map[string]any{"amount_minor": 1000, "evidence": map[string]any{"q": 3}})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), `"field":"evidence.q"`) {
		t.Fatalf("q out of range: %d %s", rec.Code, rec.Body.String())
	}
	rec = h.do(t, "POST", "/v1/shield/simulate", map[string]any{"amount_minor": 1000, "evidence": map[string]any{"dc": -1}})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), `"field":"evidence.dc"`) {
		t.Fatalf("negative count: %d %s", rec.Code, rec.Body.String())
	}
	rec = h.do(t, "POST", "/v1/shield/simulate", map[string]any{"amount_minor": 1000, "settings": map[string]any{"low_threshold": 80, "high_threshold": 20}})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), `"field":"settings.low_threshold"`) {
		t.Fatalf("nested settings field: %d %s", rec.Code, rec.Body.String())
	}
	testkit.Status(t, h.do(t, "POST", "/v1/shield/simulate", map[string]any{"amount_minor": 1000, "evidence": map[string]any{"q": 0.4}}), 200)
}
