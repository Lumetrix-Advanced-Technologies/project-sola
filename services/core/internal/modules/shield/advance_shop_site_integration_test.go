package shield_test

import (
	"context"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// fakeShopSite is a Links port that answers only checkout's shop-site questions (contracts.ShopSite, BUG-0600). It
// issues no links (checkout cannot), so the advance is paid on shield's own page, until page is set: then it issues
// that checkout page.
type fakeShopSite struct {
	contracts.Links
	mu       sync.Mutex
	ready    bool
	required bool
	given    map[uuid.UUID]bool
	asked    []uuid.UUID
	page     string
	issued   []contracts.LinkInput
}

func (f *fakeShopSite) IssueOrderLink(_ context.Context, _ uuid.UUID, in contracts.LinkInput) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.page == "" {
		return "", "", errors.New("no checkout links in this test")
	}
	f.issued = append(f.issued, in)
	return f.page, base64.RawURLEncoding.EncodeToString([]byte(`{"jti":"`+uuid.NewString()+`"}`)) + ".sig", nil
}

func (f *fakeShopSite) CardSiteReady(context.Context, uuid.UUID) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ready
}

func (f *fakeShopSite) AdvanceConsent(_ context.Context, _, orderID uuid.UUID) (bool, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, orderID)
	return f.required, f.given[orderID], nil
}

func (f *fakeShopSite) set(fn func(*fakeShopSite)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

// BUG-0600 (review): the advance-fee page follows checkout's rules for the shop's pages. SSLCommerz's website review
// binds the page its card is offered on, so with the card contingency on, shield offers (and …/pay accepts) the card
// only while checkout says the shop's details and policies are complete, as checkout's pay-first does. And when the
// shop publishes terms, refund or privacy policies, …/pay refuses an advance whose payer has not agreed to the versions
// published now, whatever the page did.
func TestAdvancePageFollowsTheShopsSite(t *testing.T) {
	h := newPayHarness(t)
	site := &fakeShopSite{given: map[uuid.UUID]bool{}}
	ports.Replace[contracts.Links](h.env.Deps.Ports, site)
	h.setFlag(t, h.env.Tenant, "payments.bd_card_contingency", true)
	testkit.Status(t, h.env.Do(t, "POST", "/v1/payments/providers/sslcommerz/enable", h.env.Token(t), nil), 200)

	o, token := h.advanceOrder(t, "+8801711000801", 150000, 12000)
	if pv := h.publicView(t, token); strings.Join(pv.Providers, ",") != "bkash" || len(pv.ProviderOptions) != 1 || pv.ProviderOptions[0].Name != "bkash" {
		t.Fatalf("shop's site incomplete: %v %+v", pv.Providers, pv.ProviderOptions)
	}
	if rec := h.env.Do(t, "POST", "/public/v1/shield/advance/"+token+"/pay", "", map[string]any{"provider": "sslcommerz"}); rec.Code != 400 {
		t.Fatalf("card on an incomplete shop's page: %d %s", rec.Code, rec.Body.String())
	}
	site.set(func(f *fakeShopSite) { f.ready = true })
	if pv := h.publicView(t, token); strings.Join(pv.Providers, ",") != "bkash,sslcommerz" {
		t.Fatalf("shop's site complete: %v", pv.Providers)
	}

	// the shop publishes policies: no payment opens before the payer's consent
	site.set(func(f *fakeShopSite) { f.required = true })
	for _, p := range []string{"bkash", "sslcommerz"} {
		rec := h.env.Do(t, "POST", "/public/v1/shield/advance/"+token+"/pay", "", map[string]any{"provider": p})
		if rec.Code != 422 || testkit.ProblemCode(rec) != "consent_required" {
			t.Fatalf("%s without consent: %d %s", p, rec.Code, rec.Body.String())
		}
	}
	if as := h.attemptsOf(t, o.ID); len(as) != 0 {
		t.Fatalf("a payment opened without the payer's consent: %+v", as)
	}
	site.set(func(f *fakeShopSite) { f.given[o.ID] = true })
	if s := h.payWith(t, token, "sslcommerz"); s.Provider != "sslcommerz" || s.AttemptID == nil {
		t.Fatalf("pay after the consent: %+v", s)
	}
	site.mu.Lock()
	asked := slices.Clone(site.asked)
	site.mu.Unlock()
	if !slices.Contains(asked, o.ID) || slices.ContainsFunc(asked, func(id uuid.UUID) bool { return id != o.ID }) {
		t.Fatalf("consent asked for %v, want order %s", asked, o.ID)
	}
}

// BUG-0600 (review): …/pay asks for the payer's consent only where it could be used. An advance that can no longer be
// paid answers 409 payment_closed, as it does without policies, never 422 consent_required. And the consent is recorded
// only through checkout's link, so an advance sent on shield's own link (sa1.…, when checkout could not issue one) gets
// its checkout page when the payer is asked: the refusal names it (payment_url), and the advance keeps it.
func TestAdvanceConsentIsAskedWhereItCanBeGiven(t *testing.T) {
	h := newPayHarness(t)
	site := &fakeShopSite{given: map[uuid.UUID]bool{}, required: true}
	ports.Replace[contracts.Links](h.env.Deps.Ports, site)
	o, token := h.advanceOrder(t, "+8801711000802", 150000, 12000)
	if !strings.HasPrefix(token, "sa1.") {
		t.Fatalf("not shield's own link: %s", token)
	}
	pay := func() (int, string, map[string]any) {
		t.Helper()
		rec := h.env.Do(t, "POST", "/public/v1/shield/advance/"+token+"/pay", "", map[string]any{"provider": "bkash"})
		return rec.Code, testkit.ProblemCode(rec), testkit.JSON[map[string]any](t, rec)
	}
	// checkout still cannot issue the page: refused, with nowhere to send the payer yet
	if n, code, p := pay(); n != 422 || code != "consent_required" || p["payment_url"] != nil {
		t.Fatalf("no checkout page: %d %s %v", n, code, p)
	}
	// now it can: the refusal names the checkout page, which the advance keeps (issued once)
	const page = "https://pay.dhakathreads.test/o/advance-page"
	site.set(func(f *fakeShopSite) { f.page = page })
	for range 2 {
		if n, code, p := pay(); n != 422 || code != "consent_required" || p["payment_url"] != page {
			t.Fatalf("consent page: %d %s %v", n, code, p)
		}
	}
	site.mu.Lock()
	issued := slices.Clone(site.issued)
	site.mu.Unlock()
	if len(issued) != 1 || issued[0].Purpose != contracts.LinkAdvanceFee || issued[0].OrderID == nil || *issued[0].OrderID != o.ID {
		t.Fatalf("checkout pages issued: %+v", issued)
	}
	if a := h.view(t, o.ID).Advances[0]; a.LinkURL == nil || *a.LinkURL != page || a.LinkJTI == nil {
		t.Fatalf("the advance's link: %+v", a)
	}
	if as := h.attemptsOf(t, o.ID); len(as) != 0 {
		t.Fatalf("a payment opened without the payer's consent: %+v", as)
	}

	// agreed on that page: paid
	site.set(func(f *fakeShopSite) { f.given[o.ID] = true })
	h.complete(t, h.payWith(t, token, "bkash"), payment.OutcomeApprove)
	// the shop edits a policy afterwards: the paid advance is closed, not waiting for a consent
	site.set(func(f *fakeShopSite) { f.given[o.ID] = false })
	if n, code, _ := pay(); n != 409 || code != "payment_closed" {
		t.Fatalf("paid advance after a policy change: %d %s", n, code)
	}
}
