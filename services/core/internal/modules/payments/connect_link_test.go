package payments_test

import (
	"net/url"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// linkReturn follows the Stripe OAuth return for code and the state of authorizeURL, and returns the console redirect.
func (h *harness) linkReturn(t *testing.T, authorizeURL, code string) *url.URL {
	t.Helper()
	u, err := url.Parse(authorizeURL)
	if err != nil {
		t.Fatal(err)
	}
	rec := h.do(t, "GET", "/public/v1/payments/stripe/oauth?code="+url.QueryEscape(code)+"&state="+url.QueryEscape(u.Query().Get("state")), "", nil)
	if rec.Code != 303 {
		t.Fatalf("oauth return %d %s", rec.Code, rec.Body.String())
	}
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// C-15 option 2 (D-1093): an international merchant links its EXISTING Stripe account at launch; only the merchant's own
// Standard account is kept (D-587), the code is used once, the state binds the workspace.
func TestLinkExistingStripeAccount(t *testing.T) {
	h, _ := newLiveHarness(t)
	cur, err := h.env.Deps.Settings.Get(h.ctx, nil, payments.ModuleID)
	if err != nil {
		t.Fatal(err)
	}
	st := cur["stripe"].(map[string]any)
	st["connect_client_id"] = "ca_test123"
	h.setGlobal(t, map[string]any{"stripe": st})
	au := h.tenant(t, "AU")
	tok := h.owner(t, au)
	h.enable(t, au, "stripe")

	rec := h.do(t, "POST", "/v1/payments/providers/stripe/link", tok, nil)
	testkit.Status(t, rec, 200)
	res := testkit.JSON[payments.LinkResult](t, rec)
	u, _ := url.Parse(res.AuthorizeURL)
	q := u.Query()
	if u.Path != "/oauth/authorize" || q.Get("client_id") != "ca_test123" || q.Get("scope") != "read_write" || q.Get("response_type") != "code" ||
		!strings.HasSuffix(q.Get("redirect_uri"), "/public/v1/payments/stripe/oauth") || len(q.Get("state")) < 40 || !res.Test ||
		res.Relationship.Seller != "merchant" {
		t.Fatalf("authorize %s %+v", res.AuthorizeURL, res)
	}
	// an Express account (the platform would be liable) is refused and never stored
	loc := h.linkReturn(t, res.AuthorizeURL, "ac_express")
	if loc.Query().Get("result") != "not_merchant_owned" {
		t.Fatalf("express linked: %s", loc)
	}
	pv := providerOf(t, testkit.JSON[providersResp](t, h.do(t, "GET", "/v1/payments/providers", tok, nil)).Data, "stripe")
	if pv.Account != nil && pv.Account.ExternalAccountID != "" {
		t.Fatalf("a refused account was stored %+v", pv.Account)
	}
	// the merchant's own Standard account is linked and ready
	loc = h.linkReturn(t, res.AuthorizeURL, "ac_standard")
	if loc.Query().Get("result") != "linked" || loc.Query().Get("stripe") != "link" {
		t.Fatalf("standard: %s", loc)
	}
	pv = providerOf(t, testkit.JSON[providersResp](t, h.do(t, "GET", "/v1/payments/providers", tok, nil)).Data, "stripe")
	if pv.Account == nil || !strings.HasPrefix(pv.Account.ExternalAccountID, "acct_linked") || pv.Account.Status != "active" || !pv.Ready {
		t.Fatalf("linked account %+v %+v", pv, pv.Account)
	}
	if n := auditCount(t, h, `SELECT count(*) FROM platform.audit_log WHERE tenant_id = $1 AND action = 'payments.provider.linked'`, au); n != 1 {
		t.Fatalf("linked audited %d times", n)
	}
	if n := auditCount(t, h, `SELECT count(*) FROM platform.audit_log WHERE tenant_id = $1 AND action = 'payments.provider.link_refused'`, au); n != 1 {
		t.Fatalf("refusal audited %d times", n)
	}
	// the deprecated tokens Stripe still returns are never kept
	if n := auditCount(t, h, `SELECT count(*) FROM platform.audit_log WHERE tenant_id = $1 AND (after::text LIKE '%never_stored%' OR before::text LIKE '%never_stored%')`, au); n != 0 {
		t.Fatal("an OAuth token was written to the audit log")
	}
	// a reused or unknown code fails without changing the link
	if loc = h.linkReturn(t, res.AuthorizeURL, "ac_used"); loc.Query().Get("result") != "failed" {
		t.Fatalf("bad code: %s", loc)
	}
	// a forged or tampered state is refused (it binds the workspace)
	if rec := h.do(t, "GET", "/public/v1/payments/stripe/oauth?code=ac_standard&state=AAAA", "", nil); rec.Code != 400 {
		t.Fatalf("forged state %d", rec.Code)
	}
	state := q.Get("state")
	tampered := state[:len(state)-2] + "AA"
	if rec := h.do(t, "GET", "/public/v1/payments/stripe/oauth?code=ac_standard&state="+url.QueryEscape(tampered), "", nil); rec.Code != 400 {
		t.Fatalf("tampered state %d", rec.Code)
	}
	// only the workspace's managers start a link; the kill switch stops it
	testkit.Status(t, h.do(t, "POST", "/v1/payments/providers/stripe/link", h.owner(t, au, "viewer"), nil), 403)
	h.setFlag(t, nil, payments.FlagLinkExisting, false)
	rec = h.do(t, "POST", "/v1/payments/providers/stripe/link", tok, nil)
	if rec.Code != 503 || testkit.ProblemCode(rec) != "stripe_link_disabled" {
		t.Fatalf("kill switch %d %s", rec.Code, rec.Body.String())
	}
}

// In simulator mode the link is approved at once with a TEST Standard account; Bangladesh has no Stripe (pack).
func TestLinkExistingStripeAccountInSimulatorMode(t *testing.T) {
	h := newHarness(t)
	au := h.tenant(t, "AU")
	tok := h.owner(t, au)
	h.enable(t, au, "stripe")
	res := testkit.JSON[payments.LinkResult](t, h.do(t, "POST", "/v1/payments/providers/stripe/link", tok, nil))
	u, _ := url.Parse(res.AuthorizeURL)
	code := u.Query().Get("code")
	if code == "" || !strings.HasSuffix(u.Path, "/public/v1/payments/stripe/oauth") {
		t.Fatalf("simulator authorize %s", res.AuthorizeURL)
	}
	rec := h.do(t, "GET", "/public/v1/payments/stripe/oauth?"+u.RawQuery, "", nil)
	if rec.Code != 303 || !strings.Contains(rec.Header().Get("Location"), "result=linked") {
		t.Fatalf("simulator link %d %s", rec.Code, rec.Header().Get("Location"))
	}
	st := providerOf(t, testkit.JSON[providersResp](t, h.do(t, "GET", "/v1/payments/providers", tok, nil)).Data, "stripe")
	if st.Account == nil || st.Account.Status != "active" {
		t.Fatalf("simulator account %+v", st.Account)
	}
	// BUG-0491: the linked account replaces the simulator-mode placeholder row: connected with its id, never a disconnect
	if evs := h.events(t, au, contracts.EventProviderConnected); len(evs) == 0 || evs[len(evs)-1]["external_account_id"] != st.Account.ExternalAccountID {
		t.Fatalf("connected events %+v", evs)
	}
	if evs := h.events(t, au, contracts.EventProviderDisconnect); len(evs) != 0 {
		t.Fatalf("linking published disconnected: %+v", evs)
	}
	// the code is single use
	if rec := h.do(t, "GET", "/public/v1/payments/stripe/oauth?"+u.RawQuery, "", nil); !strings.Contains(rec.Header().Get("Location"), "result=failed") {
		t.Fatalf("reused code %s", rec.Header().Get("Location"))
	}
	bd := h.tenant(t, "BD")
	if rec := h.do(t, "POST", "/v1/payments/providers/stripe/link", h.owner(t, bd), nil); rec.Code < 400 {
		t.Fatalf("Bangladesh linked Stripe %d", rec.Code)
	}
}
