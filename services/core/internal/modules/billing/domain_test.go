package billing

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
)

func TestRailSelectionFollowsTheCountryPack(t *testing.T) {
	cases := []struct {
		country, currency     string
		rail, billingCurrency string
	}{
		{"BD", "BDT", countrypack.RailBkash, "BDT"},
		{"BD", "USD", countrypack.RailBkash, "BDT"}, // the tenant's operating currency never changes the billing currency
		{"AU", "AUD", countrypack.RailStripe, "AUD"},
		{"US", "USD", countrypack.RailStripe, "USD"},
		{"GB", "GBP", countrypack.RailStripe, "USD"},
		{"NP", "", countrypack.RailStripe, "USD"}, // no dedicated pack: international
	}
	for _, c := range cases {
		rail, cur := railFor(countrypack.ForTenant(c.country, c.currency))
		if rail != c.rail || cur != c.billingCurrency {
			t.Fatalf("%s/%s: rail %s %s, want %s %s", c.country, c.currency, rail, cur, c.rail, c.billingCurrency)
		}
	}
	// collection degrades on capabilities, never on the provider name
	if collectionFor(payment.Capabilities{Recurring: true}) != contracts.CollectionProviderManaged ||
		collectionFor(payment.Capabilities{ConfirmRequired: true}) != contracts.CollectionOwletlyManaged {
		t.Fatal("collection")
	}
	bk := payment.NewSimulator(simCfg(payment.NameBkash), payment.SimOptions{})
	st := payment.NewSimulator(simCfg(payment.NameStripe), payment.SimOptions{})
	if collectionFor(bk.Capabilities()) != contracts.CollectionOwletlyManaged || collectionFor(st.Capabilities()) != contracts.CollectionProviderManaged {
		t.Fatal("bKash must be owletly_managed (pay link per cycle), Stripe provider_managed")
	}
}

var t0 = time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC)

func day(n int) time.Time { return t0.Add(time.Duration(n) * 24 * time.Hour) }

func TestDunningStateMachineWithFixedClock(t *testing.T) {
	cfg := decodeDefaults(t) // reminders 0, 3, 7; grace 7 → suspension on day 14
	sub := Subscription{Status: StatusActive}
	sent := map[int]bool{}
	apply := func(st dunningStep, at time.Time) {
		if st.PastDue {
			sub.Status = StatusPastDue
			d := t0
			sub.PastDueSince = &d
		}
		for _, r := range st.Reminders {
			sent[r] = true
		}
		if st.Grace {
			sub.Status = StatusGrace
		}
		if st.Suspend {
			sub.Status = StatusSuspended
		}
	}
	steps := []struct {
		at        time.Time
		pastDue   bool
		reminders []int
		grace     bool
		suspend   bool
		status    string
	}{
		{t0.Add(-time.Hour), false, nil, false, false, StatusActive},
		{t0, false, []int{0}, false, false, StatusActive}, // due date: reminder, still active
		{t0.Add(12 * time.Hour), false, nil, false, false, StatusActive},
		{day(1), true, nil, false, false, StatusPastDue},
		{day(2), false, nil, false, false, StatusPastDue},
		{day(3), false, []int{3}, false, false, StatusPastDue},
		{day(7), false, []int{7}, true, false, StatusGrace},
		{day(13), false, nil, false, false, StatusGrace},
		{day(14), false, nil, false, true, StatusSuspended},
		{day(20), false, nil, false, false, StatusSuspended}, // suspended: nothing more
	}
	for _, s := range steps {
		st := evaluateDunning(sub, t0, cfg, s.at, sent, false)
		if st.PastDue != s.pastDue || !slices.Equal(st.Reminders, s.reminders) || st.Grace != s.grace || st.Suspend != s.suspend {
			t.Fatalf("at %s: %+v, want pastDue=%v reminders=%v grace=%v suspend=%v", s.at, st, s.pastDue, s.reminders, s.grace, s.suspend)
		}
		apply(st, s.at)
		if sub.Status != s.status {
			t.Fatalf("at %s: status %s, want %s", s.at, sub.Status, s.status)
		}
	}

	// a late sweep takes every overdue step at once
	late := evaluateDunning(Subscription{Status: StatusActive}, t0, cfg, day(15), map[int]bool{}, false)
	if !late.PastDue || !slices.Equal(late.Reminders, []int{0, 3, 7}) || !late.Grace || !late.Suspend {
		t.Fatalf("late sweep %+v", late)
	}
	// an ops extension (grace_until) postpones suspension
	until := day(20)
	since := t0
	ext := Subscription{Status: StatusGrace, PastDueSince: &since, GraceUntil: &until}
	if st := evaluateDunning(ext, t0, cfg, day(15), map[int]bool{0: true, 3: true, 7: true}, false); st.Suspend {
		t.Fatal("suspended before grace_until")
	}
	if st := evaluateDunning(ext, t0, cfg, day(20), map[int]bool{0: true, 3: true, 7: true}, false); !st.Suspend {
		t.Fatal("not suspended at grace_until")
	}
	// provider-managed: no Owletly reminders, past_due at once, same suspension clock
	pm := evaluateDunning(Subscription{Status: StatusActive}, t0, cfg, t0, nil, true)
	if !pm.PastDue || len(pm.Reminders) != 0 {
		t.Fatalf("provider managed %+v", pm)
	}
	if at := suspendAt(Subscription{Status: StatusPastDue, PastDueSince: &since}, cfg); at == nil || !at.Equal(day(14)) {
		t.Fatalf("suspend at %v", at)
	}
	if suspendAt(Subscription{Status: StatusActive}, cfg) != nil {
		t.Fatal("active subscriptions have no suspension date")
	}
}

func TestInvoiceNumberAndMoneyHelpers(t *testing.T) {
	if got := invoiceNumber("OWL-BD", 2026, 1); got != "OWL-BD-2026-000001" {
		t.Fatal(got)
	}
	if got := invoiceNumber("OWL-INT", 2027, 1234567); got != "OWL-INT-2027-1234567" {
		t.Fatal(got)
	}
	for _, c := range []struct {
		amount   int64
		interval string
		want     int64
	}{{499_000, IntervalMonth, 499_000}, {1200, IntervalYear, 100}, {18, IntervalYear, 2}, {6, IntervalYear, 0}, {30, IntervalYear, 2}} {
		if got := monthlyMinor(c.amount, c.interval); got != c.want {
			t.Fatalf("monthly(%d %s) = %d, want %d", c.amount, c.interval, got, c.want)
		}
	}
	jan31 := time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC)
	if got := addInterval(jan31, IntervalYear); !got.Equal(time.Date(2027, 1, 31, 0, 0, 0, 0, time.UTC)) {
		t.Fatal(got)
	}
	if remainingDays(t0, t0) != 0 || remainingDays(t0, t0.Add(time.Minute)) != 1 || remainingDays(t0, day(14)) != 14 {
		t.Fatal("remaining days")
	}
}

func TestClassifyPlanChange(t *testing.T) {
	paying := Subscription{PlanCode: "growth", Status: StatusActive, AmountMinor: 499_000}
	if classifyChange(paying, "growth", "free") != changeNone || classifyChange(paying, "scale", "free") != changeScheduled ||
		classifyChange(paying, "free", "free") != changeScheduled {
		t.Fatal("paying customer: next cycle")
	}
	trial := Subscription{PlanCode: "growth", Status: StatusTrialing, AmountMinor: 499_000}
	if classifyChange(trial, "growth", "free") != changeImmediate || classifyChange(trial, "closer", "free") != changeImmediate {
		t.Fatal("trial: buy now")
	}
	free := Subscription{PlanCode: "free", Status: StatusActive}
	if classifyChange(free, "closer", "free") != changeImmediate {
		t.Fatal("free: buy now")
	}
}

func TestBanner(t *testing.T) {
	cfg := decodeDefaults(t)
	end := day(14)
	trial := Subscription{PlanCode: "growth", Status: StatusTrialing, TrialEnd: &end}
	if b := bannerFor(trial, nil, cfg, t0); b.State != BannerTrial || b.TrialEnd == nil {
		t.Fatalf("%+v", b)
	}
	if b := bannerFor(trial, nil, cfg, day(11)); b.State != BannerTrialEnding || b.Severity != SeverityWarning {
		t.Fatalf("%+v", b)
	}
	inv := &Invoice{ID: uuid.New(), Number: "OWL-BD-2026-000007", Kind: KindRenewal, AmountMinor: 499_000, Currency: "BDT", DueAt: t0, PayURL: "https://pay"}
	since := t0
	if b := bannerFor(Subscription{Status: StatusActive}, inv, cfg, t0); b.State != BannerInvoiceDue || b.PayURL != "https://pay" {
		t.Fatalf("%+v", b)
	}
	if b := bannerFor(Subscription{Status: StatusPastDue, PastDueSince: &since}, inv, cfg, day(2)); b.State != BannerPastDue ||
		b.SuspendAt == nil || !b.SuspendAt.Equal(day(14)) || !strings.Contains(b.Message, "OWL-BD-2026-000007") {
		t.Fatalf("%+v", b)
	}
	if b := bannerFor(Subscription{Status: StatusGrace, PastDueSince: &since}, inv, cfg, day(8)); b.State != BannerGrace || b.Severity != SeverityCritical {
		t.Fatalf("%+v", b)
	}
	if b := bannerFor(Subscription{Status: StatusSuspended}, inv, cfg, day(15)); b.State != BannerSuspended || b.PayURL == "" {
		t.Fatalf("%+v", b)
	}
	if b := bannerFor(Subscription{Status: StatusActive}, nil, cfg, t0); b.State != BannerNone || b.PayURL != "" {
		t.Fatalf("%+v", b)
	}
	if b := bannerFor(Subscription{Status: StatusActive, CancelAtPeriodEnd: true, CurrentPeriodEnd: day(30)}, nil, cfg, t0); b.State != BannerCancelScheduled {
		t.Fatalf("%+v", b)
	}
}

func TestLinkTokens(t *testing.T) {
	secret := "test-secret-test-secret-test-secret-00"
	c := linkClaims{K: tokenPay, T: uuid.New(), I: uuid.New(), E: day(30).Unix()}
	tok := signLink(secret, c)
	got, err := parseLink(secret, tok, tokenPay, t0)
	if err != nil || got.T != c.T || got.I != c.I {
		t.Fatalf("round trip: %+v %v", got, err)
	}
	if _, err := parseLink(secret, tok, tokenReturn, t0); err == nil {
		t.Fatal("a pay token must not work as a return token")
	}
	if _, err := parseLink("another-secret-another-secret-another", tok, tokenPay, t0); err == nil {
		t.Fatal("forged (other key)")
	}
	if _, err := parseLink(secret, tok, tokenPay, day(31)); err == nil {
		t.Fatal("expired")
	}
	body, sig, _ := strings.Cut(tok, ".")
	tampered := strings.Replace(body, body[len(body)-3:], "AAA", 1) + "." + sig
	for _, bad := range []string{"", "x", tampered, body + ".", "." + sig, strings.Repeat("a", 2000)} {
		if _, err := parseLink(secret, bad, tokenPay, t0); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}
