package billing

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Modules on the Bangladesh card contingency (review 2026-12-11, reported gap; billing.md §3.10, §12 item 9). The
// contingency sold plans only (422 modules_not_on_card_contingency), while the catalogue sells modules: a Bangladeshi
// workspace whose wallets were rejected could not buy the product the console offers. With the switch on it now pays
// its module selection by card exactly as it pays a plan: a USD quote from the international issuer (a GST-free export
// with the evidence), a Stripe checkout on the team's account, adoption onto the card rail with the selected modules
// (priced in USD), module changes in place on the card rail, and nothing new while the switch is off.
func TestCardContingencySellsModules(t *testing.T) {
	h := newHarness(t)
	bd := h.env.Tenant
	h.setFlag(&bd, FlagBDCardContingency, true)
	h.bdBusiness(bd)
	owner := h.token(bd)
	trialEnd := *h.view(bd).TrialEnd

	// the card quote: USD, the international issuer, a GST-free export (base Tk → US$19, shield US$25)
	rec := h.do("POST", "/v1/billing/quote", owner, map[string]any{"modules": []string{"shield"}, "provider": "stripe"})
	testkit.Status(t, rec, 200)
	pq := testkit.JSON[TenantQuoteResult](t, rec)
	if pq.Quote.Currency != "USD" || pq.Quote.TotalMinor != 1_900+2_500 || pq.Quote.Issuer != "Lumetrix · Owletly team" ||
		pq.Quote.Tax.Code != "GST_EXPORT" || pq.Quote.Tax.Held || pq.Preview.Kind != ChangePurchase || pq.Preview.RenewalMinor != 4_400 {
		t.Fatalf("card quote %+v", pq)
	}
	// without the card the same quote stays a BDT one on the Bangladesh rail
	if q := testkit.JSON[TenantQuoteResult](t, h.do("POST", "/v1/billing/quote", owner, map[string]any{"modules": []string{"shield"}})); q.Quote.Currency != "BDT" {
		t.Fatalf("wallet quote %+v", q.Quote)
	}

	rec = h.do("POST", "/v1/billing/subscription/modules", owner, map[string]any{"modules": []string{"shield"}, "provider": "stripe"})
	testkit.Status(t, rec, 200)
	res := testkit.JSON[ModulesResult](t, rec)
	if res.NextAction.Type != NextRedirect || !strings.Contains(res.NextAction.URL, payment.SimPagePath) || res.Invoice != nil ||
		res.Change.Kind != ChangePurchase || !slices.Equal(res.Change.Added, []string{"base", "shield"}) || res.Change.RenewalMinor != 4_400 ||
		res.Quote.Currency != "USD" || res.Quote.Tax.Code != "GST_EXPORT" || res.Quote.Issuer != "Lumetrix · Owletly team" {
		t.Fatalf("card modules checkout %+v", res)
	}
	if s := h.sub(bd); s.Rail != countrypack.RailBkash || s.Currency != "BDT" || s.Contingency != "" || s.ProviderCustomerID == "" {
		t.Fatalf("before the verified subscription the workspace stays on its rail: %+v", s)
	}
	if len(h.invoices(bd)) != 0 {
		t.Fatal("a card purchase issued a BDT invoice")
	}
	ss := h.complete(payment.NameStripe, res.NextAction.URL, payment.OutcomeApprove)
	if ss.TrialDays != 14 {
		t.Fatalf("the rest of the Owletly trial: %d days", ss.TrialDays)
	}
	s := h.sub(bd)
	if s.Rail != countrypack.RailStripe || s.Contingency != ContingencyBDCard || s.PlanCode != PlanModules || s.Currency != "USD" ||
		s.AmountMinor != 4_400 || s.Status != StatusTrialing || s.TrialEnd == nil || !s.TrialEnd.Equal(trialEnd) || s.ProviderSubscriptionID == "" {
		t.Fatalf("adopted %+v", s)
	}
	items := h.items(bd)
	if len(items) != 2 || items["shield"].Status != ItemActive || items["shield"].Currency != "USD" || items["shield"].UnitAmountMinor != 2_500 ||
		items["base"].Currency != "USD" || items["base"].UnitAmountMinor != 1_900 {
		t.Fatalf("items on the card rail %+v", items)
	}
	if v := h.view(bd); !slices.Contains(v.Entitlements.Modules, "shield") || v.CardContingency == nil || !v.CardContingency.Active {
		t.Fatalf("view %+v", v)
	}
	if h.auditCount("billing.card_contingency.checkout") != 1 || h.auditCount("billing.card_contingency.adopted") != 1 {
		t.Fatal("contingency checkout / adoption not audited")
	}

	// a change on the card rail: the running card subscription is updated in place (no second subscription)
	res = testkit.JSON[ModulesResult](t, h.do("POST", "/v1/billing/subscription/modules", owner, map[string]any{"modules": []string{"shield", "connect"}}))
	if !slices.Equal(res.Change.Added, []string{"connect"}) || res.Quote.Currency != "USD" || res.Quote.Tax.Code != "GST_EXPORT" {
		t.Fatalf("change on the card rail %+v", res)
	}
	if n := len(h.sim(payment.NameStripe).Subscriptions()); n != 1 {
		t.Fatalf("a module change opened a second card subscription (%d)", n)
	}
	if s := h.sub(bd); s.AmountMinor != 1_900+2_500+2_900 || s.Contingency != ContingencyBDCard || h.items(bd)["connect"].Currency != "USD" {
		t.Fatalf("after the change %+v items %+v", s, h.items(bd))
	}

	// the switch off: no module change by card; the running card subscription continues
	h.setFlag(&bd, FlagBDCardContingency, false)
	rec = h.do("POST", "/v1/billing/subscription/modules", owner, map[string]any{"modules": []string{"connect"}})
	if c := problemCode(t, rec); rec.Code != http.StatusServiceUnavailable || c != "card_contingency_off" {
		t.Fatalf("module change with the switch off: %d %s", rec.Code, c)
	}
	if s := h.sub(bd); s.AmountMinor != 7_300 || s.Contingency != ContingencyBDCard {
		t.Fatalf("a refused change touched the card subscription %+v", s)
	}
}

// Dormant (switch off) and live without counsel: a card request for modules changes nothing, as for plans.
func TestCardContingencyModulesDormantAndCounselGate(t *testing.T) {
	h := newHarness(t)
	bd := h.env.Tenant
	h.bdBusiness(bd)
	rec := h.do("POST", "/v1/billing/subscription/modules", h.token(bd), map[string]any{"modules": []string{"shield"}, "provider": "stripe"})
	testkit.Status(t, rec, http.StatusBadRequest) // unchanged: stripe is not a provider of the Bangladesh rail
	if s := h.sub(bd); s.ProviderCustomerID != "" || s.CheckoutRef != "" || s.Rail != countrypack.RailBkash {
		t.Fatalf("a dormant card request changed the subscription: %+v", s)
	}
	if q := testkit.JSON[TenantQuoteResult](t, h.do("POST", "/v1/billing/quote", h.token(bd), map[string]any{"modules": []string{"shield"}, "provider": "stripe"})); q.Quote.Currency != "BDT" {
		t.Fatalf("a dormant card quote %+v", q.Quote)
	}

	h.s.integrationsLive = func() bool { return true }
	h.setSettings(map[string]any{"mode": ModeLive})
	h.setFlag(nil, FlagLiveMode, true)
	h.setFlag(nil, FlagBDCardContingency, true)
	rec = h.do("POST", "/v1/billing/subscription/modules", h.token(bd), map[string]any{"modules": []string{"shield"}, "provider": "stripe"})
	if c := problemCode(t, rec); rec.Code != http.StatusServiceUnavailable || c != "provider_disabled" || !strings.Contains(rec.Body.String(), cardReasonCounsel) {
		t.Fatalf("live without counsel: %d %s", rec.Code, rec.Body)
	}
	if s := h.sub(bd); s.ProviderCustomerID != "" || s.CheckoutRef != "" {
		t.Fatalf("a refused card request changed the subscription %+v", s)
	}
}
