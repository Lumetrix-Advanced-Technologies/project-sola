package billing

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// fakeNotifier records notices (contracts.Notifier).
type fakeNotifier struct {
	mu   sync.Mutex
	sent []contracts.Notice
	to   []uuid.UUID
}

func (f *fakeNotifier) Notify(_ context.Context, tid uuid.UUID, n contracts.Notice) (contracts.NoticeResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, x := range f.sent { // like notify: one message per dedupe key
		if n.DedupeKey != "" && x.DedupeKey == n.DedupeKey {
			return contracts.NoticeResult{Skipped: 1}, nil
		}
	}
	f.sent, f.to = append(f.sent, n), append(f.to, tid)
	return contracts.NoticeResult{Queued: 1}, nil
}

// P2-07 (D-1053, alpha-plan P2u): withholding needs a BIN and an operator's review; the Mushak-6.6 certificate is due
// 30 days after payment with owner alerts, and the named chaser gets the late ones.
func TestWithholdingNeedsBINReviewAndCertificates(t *testing.T) {
	h := newHarness(t)
	notes := &fakeNotifier{}
	if ports.Has[contracts.Notifier](h.env.Deps.Ports) {
		ports.Replace[contracts.Notifier](h.env.Deps.Ports, contracts.Notifier(notes))
	} else {
		ports.ProvideAs[contracts.Notifier](h.env.Deps.Ports, "test", contracts.Notifier(notes))
	}
	tid := h.env.Tenant
	owner := h.token(tid)
	// a BIN is required to declare withholding
	for _, bin := range []string{"", "ABC-12", "12345"} {
		rec := h.do("PUT", "/v1/billing/tax-profile", owner, map[string]any{"legal_name": "Dhaka Threads Ltd", "address": "Banani, Dhaka",
			"tax_id": bin, "withholding_entity": true})
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), "bin_required") {
			t.Fatalf("BIN %q: %d %s", bin, rec.Code, rec.Body)
		}
	}
	rec := h.do("PUT", "/v1/billing/tax-profile", owner, map[string]any{"legal_name": "Dhaka Threads Ltd", "address": "Banani, Dhaka",
		"tax_id": "000123456-0101", "withholding_entity": true})
	testkit.Status(t, rec, 200)
	if v := testkit.JSON[TaxProfileView](t, rec); v.WithholdingReview != "" || !strings.Contains(strings.Join(v.Notes, " "), "waits for Owletly's check") {
		t.Fatalf("declared %+v", v)
	}
	// not reviewed: the invoice carries the full VAT, with a warning
	_, inv := h.checkoutInvoice(tid, "growth", nil)
	if inv.VDSWithheldMinor != 0 || inv.Tax.WithholdingAtSource || !strings.Contains(strings.Join(inv.Tax.Warnings, " "), "not approved") {
		t.Fatalf("unreviewed declaration lowered the invoice %+v", inv)
	}
	// the queue lists it; a review without a declaration is refused
	q, err := h.mod.RunAction(h.ctx, actionCall(ActionWithholdingQueue, nil, `{}`))
	if err != nil || !strings.Contains(mustJSON(q), tid.String()) || !strings.Contains(mustJSON(q), `"named":false`) {
		t.Fatalf("queue %s %v", mustJSON(q), err)
	}
	other := h.tenant("BD", "BDT")
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionReviewWithholding, &other, `{"approve":true}`)); err == nil {
		t.Fatal("approved a workspace that declared nothing")
	}

	// a reviewed declaration (another workspace): invoices net of VAT; the certificate deadline runs from payment
	b := h.tenant("BD", "BDT")
	bo := h.token(b)
	testkit.Status(t, h.do("PUT", "/v1/billing/tax-profile", bo, map[string]any{"legal_name": "Chittagong Ltd", "address": "Agrabad",
		"tax_id": "0001234567890", "withholding_entity": true}), 200)
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionReviewWithholding, &b, `{"approve":true,"note":"BIN checked"}`)); err != nil {
		t.Fatal(err)
	}
	res, inv := h.checkoutInvoice(b, "growth", nil)
	if inv.VDSWithheldMinor == 0 || inv.VDSStatus != VDSPending {
		t.Fatalf("reviewed declaration %+v", inv)
	}
	h.complete(payment.NameBkash, res.NextAction.URL, payment.OutcomeApprove)
	if _, err := h.env.Deps.Settings.Set(h.ctx, nil, ModuleID, map[string]any{"withholding": map[string]any{"require_review": true,
		"certificate_days": 30, "reminder_days_before": 7, "chaser_name": "Rahim (finance)", "chaser_email": "rahim@lumetrix.example"}}, "test"); err != nil {
		t.Fatal(err)
	}
	run := func() {
		t.Helper()
		if err := h.s.runVDSAlerts(h.ctx, jobs.Job{}); err != nil {
			t.Fatal(err)
		}
	}
	run()
	if len(notes.sent) != 0 {
		t.Fatalf("alerts before the reminder window %+v", notes.sent)
	}
	h.env.Clock.Advance(24 * 24 * time.Hour) // 6 days before the due date
	run()
	run() // once only
	if len(notes.sent) != 1 || notes.to[0] != b || !strings.Contains(notes.sent[0].Data["body"], inv.Number) || notes.sent[0].Audience != "" {
		t.Fatalf("owner reminder %+v", notes.sent)
	}
	h.env.Clock.Advance(7 * 24 * time.Hour) // a day late
	run()
	run()
	if len(notes.sent) != 3 {
		t.Fatalf("late: owner notice + chaser digest %+v", notes.sent)
	}
	var chaser *contracts.Notice
	for i := range notes.sent {
		if notes.sent[i].Audience == contracts.NoticeEmail {
			chaser = &notes.sent[i]
		}
	}
	if chaser == nil || chaser.Email != "rahim@lumetrix.example" || !strings.Contains(chaser.Data["body"], inv.Number) {
		t.Fatalf("chaser %+v", notes.sent)
	}
	q, _ = h.mod.RunAction(h.ctx, actionCall(ActionWithholdingQueue, nil, `{}`))
	var view struct {
		Late []pendingCertificate `json:"late_certificates"`
	}
	_ = json.Unmarshal([]byte(mustJSON(q)), &view)
	if len(view.Late) != 1 || view.Late[0].InvoiceID != inv.ID || view.Late[0].RemindedAt == nil || view.Late[0].OverdueAt == nil {
		t.Fatalf("late certificates %+v", view.Late)
	}
	// changing the BIN clears the review: the next invoice carries the full VAT again
	testkit.Status(t, h.do("PUT", "/v1/billing/tax-profile", h.token(b), map[string]any{"tax_id": "0009876543210"}), 200)
	p, _ := h.mod.RunAction(h.ctx, actionCall(ActionWithholdingQueue, nil, `{}`))
	if !strings.Contains(mustJSON(p), "0009876543210") {
		t.Fatalf("a changed BIN is not back in the review queue: %s", mustJSON(p))
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// BUG-0993: the tax details' withholding note names only the wallets a payment can use now, like the collection
// notice of the subscription view: an ops kill flag (billing.provider.nagad or .bkash) removes one from both.
func TestTaxProfileNoteNamesOnlyUsableWallets(t *testing.T) {
	h := newHarness(t)
	tid := h.tenant("BD", "BDT")
	owner := h.token(tid)
	note := func(rec *httptest.ResponseRecorder) string {
		t.Helper()
		testkit.Status(t, rec, 200)
		return strings.Join(testkit.JSON[TaxProfileView](t, rec).Notes, " ")
	}
	if n := note(h.do("GET", "/v1/billing/tax-profile", owner, nil)); !strings.Contains(n, "net of VAT by bKash or Nagad and record") {
		t.Fatalf("both wallets: %s", n)
	}
	h.setFlag(nil, FlagProviderNagad, false)
	if n := note(h.do("GET", "/v1/billing/tax-profile", owner, nil)); !strings.Contains(n, "net of VAT by bKash and record") || strings.Contains(n, "Nagad") {
		t.Fatalf("Nagad off (GET): %s", n)
	}
	if n := note(h.do("PUT", "/v1/billing/tax-profile", owner, map[string]any{"legal_name": "Dhaka Threads Ltd"})); !strings.Contains(n, "net of VAT by bKash and record") || strings.Contains(n, "Nagad") {
		t.Fatalf("Nagad off (PUT): %s", n)
	}
	if cn := h.view(tid).CollectionNotice; cn == nil || strings.Contains(cn.Text, "Nagad") || len(cn.Providers) != 1 {
		t.Fatalf("the collection notice disagrees: %+v", cn)
	}
	h.setFlag(nil, FlagProviderNagad, true)
	h.setFlag(&tid, FlagProviderBkash, false)
	if n := note(h.do("GET", "/v1/billing/tax-profile", owner, nil)); !strings.Contains(n, "net of VAT by Nagad and record") || strings.Contains(n, "bKash") {
		t.Fatalf("bKash off for the workspace: %s", n)
	}
	// a workspace outside Bangladesh has no wallet note at all
	if n := note(h.do("GET", "/v1/billing/tax-profile", h.token(h.tenant("GB", "GBP")), nil)); strings.Contains(n, "net of VAT") {
		t.Fatalf("international: %s", n)
	}
}
