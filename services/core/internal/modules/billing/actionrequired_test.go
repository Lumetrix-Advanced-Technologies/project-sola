package billing

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/payment"
)

type modeProvider struct {
	payment.Provider
	name, mode string
}

func (m modeProvider) Name() string { return m.name }
func (m modeProvider) Mode() string { return m.mode }

func TestValidActionURL(t *testing.T) {
	live := modeProvider{name: payment.NameStripe, mode: payment.ModeLive}
	test := modeProvider{name: payment.NameStripe, mode: payment.ModeTest}
	sim := modeProvider{name: payment.NameStripe, mode: payment.ModeSimulator}
	for _, c := range []struct {
		url  string
		p    payment.Provider
		want bool
	}{
		{"https://invoice.stripe.com/i/acct_1/test_abc", live, true},
		{"https://stripe.com/x", live, true},
		{"https://invoice.stripe.com.evil.example/i/1", live, false},
		{"https://evil.example/i/1", live, false},
		{"http://invoice.stripe.com/i/1", live, false},
		{"https://invoice.stripe.test/i/1", test, true}, // test mode against a fake
		{"http://localhost:5174/pay/sim/abc", sim, true},
		{"http://localhost:5174/pay/sim/abc", test, false},
		{"https://user:pw@invoice.stripe.com/i/1", live, false},
		{"javascript:alert(1)", sim, false},
		{"/relative", sim, false},
		{"https://invoice.stripe.com/i/1 x", live, false},
		{"", live, false},
		{"https://invoice.stripe.com/" + strings.Repeat("a", 2001), live, false},
	} {
		if got := validActionURL(c.url, c.p); got != c.want {
			t.Errorf("%q (%s): %v, want %v", c.url, c.p.Mode(), got, c.want)
		}
	}
}

func TestBannerForARenewalWaitingForConfirmation(t *testing.T) {
	now := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	at := now.Add(-time.Hour)
	inv := Invoice{ID: uuid.New(), Number: "OWL-INT-2026-000042", Kind: KindProvider, Status: InvoiceOpen, AmountMinor: 2900, Currency: "USD",
		DueAt: now, ActionRequiredAt: &at, ActionURL: "https://invoice.stripe.com/i/x"}
	cfg := Settings{}
	for _, c := range []struct {
		status, state string
	}{
		{StatusActive, BannerInvoiceDue}, // the action event came before payment_failed
		{StatusPastDue, BannerPastDue},
		{StatusGrace, BannerGrace},
		{StatusSuspended, BannerSuspended},
	} {
		past := now.Add(-48 * time.Hour)
		b := bannerFor(Subscription{Status: c.status, PastDueSince: &past}, &inv, cfg, now)
		if b.State != c.state || b.ActionURL != inv.ActionURL || b.PayURL != inv.ActionURL || !strings.Contains(b.Message, "confirm the card payment") ||
			!strings.Contains(b.Message, inv.Number) || b.Severity == SeverityInfo {
			t.Errorf("%s: %+v", c.status, b)
		}
	}
	// paid, or never waiting: the ordinary banner, no action link
	plain := inv
	plain.ActionRequiredAt, plain.ActionURL = nil, ""
	if b := bannerFor(Subscription{Status: StatusActive}, &plain, cfg, now); b.ActionURL != "" || b.State != BannerNone {
		t.Errorf("not waiting: %+v", b)
	}
	paid := inv
	paid.Status = InvoicePaid
	if paid.needsAction() {
		t.Error("a paid invoice needs no action")
	}
	if s := confirmText(inv, inv.ActionURL); !strings.Contains(s, inv.ActionURL) || !strings.Contains(s, "3-D Secure") || !strings.Contains(s, "OWL-INT-2026-000042") {
		t.Errorf("confirm text %q", s)
	}
	if s := confirmText(inv, ""); strings.Contains(s, "http") {
		t.Errorf("confirm text without a link %q", s)
	}
}
