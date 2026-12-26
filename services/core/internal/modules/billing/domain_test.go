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
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"github.com/patihash/owletly/core/internal/platform/testkit/tamper"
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

// BUG-0474: a plan switched in the customer portal changes the price charged but not the subscription's owletly_plan
// metadata, so the mirror and the mirrored invoices take the plan from the price; a price code that is no plan
// (another product's lookup key) or no price code at all falls back to the metadata.
func TestPlanFollowsThePriceCharged(t *testing.T) {
	cfg := Settings{Plans: []Plan{{Code: "starter"}, {Code: "growth"}}}
	meta := map[string]string{"owletly_plan": "starter"}
	cases := []struct {
		name, price, want string
		ok                bool
	}{
		{"portal switch", "growth", "growth", true},
		{"inline price without a code", "", "starter", true},
		{"lookup key that is no plan", "some_lookup_key", "starter", true},
	}
	for _, c := range cases {
		ps := payment.Subscription{Price: &payment.Price{Code: c.price}, Metadata: meta}
		if p, ok := planOf(cfg, ps); ok != c.ok || p.Code != c.want {
			t.Fatalf("%s: %q %v, want %q", c.name, p.Code, ok, c.want)
		}
	}
	if p, ok := planOf(cfg, payment.Subscription{Metadata: meta}); !ok || p.Code != "starter" {
		t.Fatalf("no price: %q %v", p.Code, ok)
	}
	if _, ok := planOf(cfg, payment.Subscription{Price: &payment.Price{Code: "nope"}, Metadata: map[string]string{"owletly_plan": "gone"}}); ok {
		t.Fatal("no known plan named: the mirror must keep the workspace's plan")
	}
	// a mirrored invoice follows the same rule: the prices it charges, then the subscription metadata it carries (stale
	// after a portal switch), then (mirroredInvoice) the workspace's plan
	invoices := []struct {
		name string
		ev   payment.Event
		want string
	}{
		{"portal switch", payment.Event{PriceCodes: []string{"growth"}, Metadata: meta}, "growth"},
		{"first charged code that is a plan", payment.Event{PriceCodes: []string{"addon_pack", "growth"}, Metadata: meta}, "growth"},
		{"inline price without a code", payment.Event{Metadata: meta}, "starter"},
		{"lookup key that is no plan", payment.Event{PriceCodes: []string{"some_lookup_key"}, Metadata: meta}, "starter"},
		{"simulator: the subscription's price", payment.Event{Subscription: &payment.Subscription{Price: &payment.Price{Code: "growth"},
			Metadata: meta}, Metadata: meta}, "growth"},
		{"no plan named", payment.Event{PriceCodes: []string{"nope"}, Metadata: map[string]string{"owletly_tenant": "t"}}, ""},
	}
	for _, c := range invoices {
		if p, ok := firstPlan(cfg, invoicePlanCodes(c.ev)); ok != (c.want != "") || p.Code != c.want {
			t.Fatalf("invoice, %s: %q %v, want %q", c.name, p.Code, ok, c.want)
		}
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
	// BUG-0462: a trial whose card plan is bought (Stripe subscription) stays an info "trial" banner inside the reminder
	// window and never asks the owner to choose a plan; a cancelled card plan is a scheduled cancellation (BUG-0495)
	// that says the workspace moves to free
	card := trial
	card.Rail, card.Collection, card.ProviderSubscriptionID = countrypack.RailStripe, contracts.CollectionProviderManaged, "sub_1"
	if !card.hasProviderSubscription() || trial.hasProviderSubscription() {
		t.Fatal("hasProviderSubscription")
	}
	if b := bannerFor(card, nil, cfg, day(11)); b.State != BannerTrial || b.Severity != SeverityInfo || b.TrialEnd == nil ||
		strings.Contains(b.Message, "Choose a plan") || !strings.Contains(b.Message, "card plan starts") {
		t.Fatalf("card trial %+v", b)
	}
	card.CancelAtPeriodEnd = true
	if b := bannerFor(card, nil, cfg, day(11)); b.State != BannerCancelScheduled || strings.Contains(b.Message, "Choose a plan") ||
		!strings.Contains(b.Message, "free plan") {
		t.Fatalf("cancelled card trial %+v", b)
	}
	// BUG-0495: a trial the owner ended at its end date (POST /subscription/cancel while trialing) says it will not
	// continue and that the workspace moves to the free plan, before and inside the reminder window, never "choose a
	// plan"; an uncancelled trial keeps its trial / trial_ending banners
	ended := trial
	ended.CancelAtPeriodEnd = true
	for _, now := range []time.Time{t0, day(11)} {
		b := bannerFor(ended, nil, cfg, now)
		if b.State != BannerCancelScheduled || b.Severity != SeverityInfo || b.TrialEnd == nil || !b.TrialEnd.Equal(end) ||
			!strings.Contains(b.Message, "will not continue") || !strings.Contains(b.Message, "free plan") ||
			!strings.Contains(b.Message, "15 Dec 2026") || strings.Contains(b.Message, "Choose a plan") {
			t.Fatalf("cancelled trial at %s: %+v", now, b)
		}
	}
	ended.TrialEnd = nil
	if b := bannerFor(ended, nil, cfg, t0); b.State != BannerCancelScheduled || !strings.Contains(b.Message, "will not continue") {
		t.Fatalf("cancelled trial without an end date: %+v", b)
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
	got, err := parseLink([]string{secret}, tok, tokenPay, t0)
	if err != nil || got.T != c.T || got.I != c.I {
		t.Fatalf("round trip: %+v %v", got, err)
	}
	if _, err := parseLink([]string{secret}, tok, tokenReturn, t0); err == nil {
		t.Fatal("a pay token must not work as a return token")
	}
	if _, err := parseLink([]string{"another-secret-another-secret-another"}, tok, tokenPay, t0); err == nil {
		t.Fatal("forged (other key)")
	}
	if _, err := parseLink([]string{secret}, tok, tokenPay, day(31)); err == nil {
		t.Fatal("expired")
	}
	body, sig, _ := strings.Cut(tok, ".")
	tampered := strings.Replace(body, body[len(body)-3:], "AAA", 1) + "." + sig
	aliases := tamper.Aliases(tok) // the same bytes spelled otherwise: a token has one spelling (BUG-1554)
	if len(aliases) == 0 {
		t.Fatalf("no alias of %q", tok)
	}
	for _, bad := range append(aliases, "", "x", tampered, body+".", "."+sig, strings.Repeat("a", 2000)) {
		if _, err := parseLink([]string{secret}, bad, tokenPay, t0); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

// BUG-0479: rotating OWLETLY_LINK_SECRET keeps the pay and return links signed before it working while the old secret
// is listed in OWLETLY_LINK_SECRET_PREVIOUS; kind and expiry are still checked, and dropping the old secret ends them.
func TestLinkTokensSurviveRotation(t *testing.T) {
	oldSecret, newSecret := "old-secret-old-secret-old-secret-0000", "new-secret-new-secret-new-secret-0000"
	c := linkClaims{K: tokenPay, T: uuid.New(), I: uuid.New(), E: day(30).Unix()}
	tok := signLink(oldSecret, c)
	rotated := []string{newSecret, oldSecret}
	if got, err := parseLink(rotated, tok, tokenPay, t0); err != nil || got.T != c.T || got.I != c.I {
		t.Fatalf("an old pay link after the rotation: %+v %v", got, err)
	}
	if _, err := parseLink(rotated, tok, tokenReturn, t0); err == nil {
		t.Fatal("an old pay link worked as a return link")
	}
	if _, err := parseLink(rotated, tok, tokenPay, day(31)); err == nil {
		t.Fatal("an expired old link accepted")
	}
	if _, err := parseLink([]string{newSecret}, tok, tokenPay, t0); err == nil {
		t.Fatal("an old link still works after the previous secret was dropped")
	}
	_, err := parseLink(rotated, signLink(newSecret, c), tokenPay, t0)
	must.NoErr(t, err, "a new link")
}

// BUG-0989: which transitions make the trial's "choose a plan" reminder outdated (txn.save dismisses it).
func TestTrialNoticeOutdated(t *testing.T) {
	end := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	later := end.AddDate(0, 0, 10)
	trial := Subscription{Status: StatusTrialing, TrialEnd: &end, PlanCode: "growth"}
	with := func(f func(*Subscription)) Subscription { s := trial; f(&s); return s }
	for name, c := range map[string]struct {
		prev, next Subscription
		want       bool
	}{
		"bought (paid plan)":           {trial, with(func(s *Subscription) { s.Status, s.TrialEnd = StatusActive, nil }), true},
		"card plan keeps the trial":    {trial, with(func(s *Subscription) { s.ProviderSubscriptionID = "sub_1" }), true},
		"trial extended":               {trial, with(func(s *Subscription) { s.TrialEnd = &later }), true},
		"trial ended on the free plan": {trial, with(func(s *Subscription) { s.Status, s.PlanCode = StatusActive, "free" }), true},
		"plan code changed only":       {trial, with(func(s *Subscription) { s.PlanCode = "closer" }), false},
		"cancel scheduled":             {trial, with(func(s *Subscription) { s.CancelAtPeriodEnd = true }), false},
		"cancel withdrawn":             {with(func(s *Subscription) { s.CancelAtPeriodEnd = true }), trial, true},
		"provider trial unchanged": {with(func(s *Subscription) { s.ProviderSubscriptionID = "sub_1" }),
			with(func(s *Subscription) { s.ProviderSubscriptionID = "sub_1" }), false},
		"not a trial": {Subscription{Status: StatusActive}, Subscription{Status: StatusPastDue}, false},
	} {
		if got := trialNoticeOutdated(c.prev, c.next); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// BUG-0991: a remembered card checkout counts as pending until a card subscription is adopted from it.
func TestCheckoutPending(t *testing.T) {
	wallet := Subscription{Rail: countrypack.RailBkash, Collection: contracts.CollectionOwletlyManaged, CheckoutRef: "chk_1", CheckoutSessionID: "cs_1"}
	card := Subscription{Rail: countrypack.RailStripe, Collection: contracts.CollectionProviderManaged, CheckoutRef: "chk_1", CheckoutSessionID: "cs_1"}
	adopted := card
	adopted.ProviderSubscriptionID = "sub_1"
	noSession := wallet
	noSession.CheckoutSessionID = ""
	for name, c := range map[string]struct {
		sub  Subscription
		want bool
	}{
		"contingency checkout on the wallet rail": {wallet, true},
		"first card checkout":                     {card, true},
		"adopted":                                 {adopted, false},
		"session not remembered":                  {noSession, false},
		"no checkout":                             {Subscription{Rail: countrypack.RailBkash}, false},
	} {
		if got := c.sub.checkoutPending(); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
