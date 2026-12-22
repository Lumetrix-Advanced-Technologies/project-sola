package shield_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// TestBUG1136ShieldsOwnAdvanceLinkIsAShopperPage: when checkout cannot issue an advance-fee link (not installed, as in
// this harness, killed, or a transient failure), the shopper's message carries shield's own link
// (/public/v1/shield/advance/sa1.…), which answered JSON only, so a person could not pay from it. A browser now gets
// a page there: the seller, the order, the amount, the disclosures and a button per provider that calls …/pay; after
// paying, the same page says so. API clients and the checkout page (no text/html in Accept) keep the JSON view, and a
// revoked or unknown token is refused on the page too.
func TestBUG1136ShieldsOwnAdvanceLinkIsAShopperPage(t *testing.T) {
	h := newHarness(t)
	o, token := h.advanceOrder(t, "+8801711001136", 250000, 12500)
	adv := h.view(t, o.ID).Advances[0]
	if !strings.HasPrefix(token, "sa1.") || !strings.Contains(*adv.LinkURL, "/public/v1/shield/advance/sa1.") || adv.LinkJTI != nil {
		t.Fatalf("setup: the link should be shield's own: %s", *adv.LinkURL)
	}
	if n := h.msgr.count(); n != 1 || !strings.Contains(h.msgr.sent[0].Link, "/public/v1/shield/advance/"+token) {
		t.Fatalf("the shopper's message should carry the link: %d %+v", n, h.msgr.sent)
	}
	path := "/public/v1/shield/advance/" + token

	// a browser: the page
	rec := h.env.Do(t, "GET", path, "", nil, "Accept", "text/html,application/xhtml+xml,*/*;q=0.8")
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("browser GET: %d %s %s", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{"<!doctype html>", o.Number, `data-provider="bkash"`, `data-pay="` + path + `/pay"`, "অগ্রিম", "বিক্রেতা"} {
		if !strings.Contains(body, want) {
			t.Fatalf("page without %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, `"amount_minor"`) {
		t.Fatalf("the page is JSON:\n%s", body)
	}
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'nonce-") || !strings.Contains(body, `<script nonce="`) || rec.Header().Get("Cache-Control") != "no-store" ||
		rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("page headers: csp %q cache %q", csp, rec.Header().Get("Cache-Control"))
	}
	// an API client (the checkout page, the SDK): the JSON view as before
	rec = h.env.Do(t, "GET", path, "", nil, "Accept", "application/json")
	testkit.Status(t, rec, 200)
	if v := testkit.JSON[shield.AdvanceView](t, rec); v.AmountMinor != adv.AmountMinor || v.Status != "awaiting_payment" {
		t.Fatalf("JSON view %+v", v)
	}
	if v := testkit.JSON[shield.AdvanceView](t, h.env.Do(t, "GET", path, "", nil)); v.AmountMinor != adv.AmountMinor { // no Accept at all
		t.Fatalf("JSON view without Accept %+v", v)
	}

	// paid on the page's button (…/pay, as the script calls it): the page says so, the buttons are gone
	h.payWithBkash(t, token)
	rec = h.env.Do(t, "GET", path+"?payment=paid", "", nil, "Accept", "text/html")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Paid, thank you") || strings.Contains(rec.Body.String(), `data-provider=`) {
		t.Fatalf("page after paying: %d\n%s", rec.Code, rec.Body.String())
	}

	// an unknown token: refused on the page as in JSON, never a blank page
	rec = h.env.Do(t, "GET", "/public/v1/shield/advance/sa1.nope", "", nil, "Accept", "text/html")
	if rec.Code != http.StatusNotFound || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") || !strings.Contains(rec.Body.String(), "<!doctype html>") {
		t.Fatalf("unknown token on the page: %d %s", rec.Code, rec.Body.String())
	}
}
