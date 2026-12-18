package billing

import (
	"net/http"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// BUG-0479: an invoice pay link e-mailed before OWLETLY_LINK_SECRET was rotated, and the bKash return link of an
// attempt opened before it, keep working while the old secret is listed in OWLETLY_LINK_SECRET_PREVIOUS (the pay link
// opens the provider page, the payer's unsigned bKash callback and return are accepted and verified); once the old
// secret is dropped they are a 404. Before, every outstanding billing link died at a rotation.
func TestBillingLinksSurviveALinkSecretRotation(t *testing.T) {
	h := newHarness(t)
	owner := h.token(h.env.Tenant)
	res := testkit.JSON[CheckoutResult](t, h.do("POST", "/v1/billing/subscription/checkout", owner, map[string]any{"plan_code": "closer"}))
	if res.Invoice == nil || res.Invoice.PayURL == "" || res.NextAction.Type != NextRedirect {
		t.Fatalf("checkout %+v", res)
	}
	payPath := res.Invoice.PayURL[strings.Index(res.Invoice.PayURL, "/public/v1/billing/pay/"):]

	// the rotation: a new current secret, the old one verify only (billing reads its Deps copy's config on every request)
	cfg := &h.s.d.Config
	old := cfg.LinkSecret
	cfg.LinkSecret, cfg.LinkSecretPrevious = "new-link-secret-after-the-rotation-00000", []string{old}

	rec := h.do("GET", payPath, "", nil)
	// the still-open attempt of before the rotation is reused: its return link was signed with the old secret
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != res.NextAction.URL {
		t.Fatalf("an old pay link after the rotation: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	ss := h.complete(payment.NameBkash, rec.Header().Get("Location"), payment.OutcomeApprove)
	if sub := h.sub(h.env.Tenant); sub.Status != StatusActive || sub.PlanCode != "closer" {
		t.Fatalf("paid through an old link: %+v", sub)
	}
	retPath := ss.RedirectURL[strings.Index(ss.RedirectURL, "/public/v1/billing/return/"):]
	ret := h.do("GET", retPath, "", nil)
	if ret.Code != http.StatusSeeOther || queryParam(t, ret.Header().Get("Location"), "result") != resultPaid {
		t.Fatalf("the return after the rotation: %d %s", ret.Code, ret.Header().Get("Location"))
	}

	// the old secret dropped: its links are dead, like any forged link
	cfg.LinkSecretPrevious = nil
	for _, p := range []string{payPath, retPath} {
		if rec := h.do("GET", p, "", nil); rec.Code != http.StatusNotFound {
			t.Fatalf("%s after the old secret was dropped: %d", p, rec.Code)
		}
	}
}
