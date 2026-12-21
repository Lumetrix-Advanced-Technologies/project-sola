package connect_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Consent binding (2026-12-05 review, run 5): a connect round trip completes at once only in the browser that started
// it. Anyone else who approves the consent link (a shop owner sent someone else's link: consent phishing) is sent to
// the console with a one-time confirmation that only the starter, signed in to the starting workspace, can use.

// approve answers the TEST consent page of start (as whoever opens the link) and returns the callback URL.
func (w *world) approve(start connect.StartResult) string {
	w.t.Helper()
	u, _ := url.Parse(start.AuthorizeURL)
	form := u.Query()
	form.Set("decision", "allow")
	form.Set("shop_name", "Victim shop")
	dec := w.env.Do(w.t, "POST", commerce.ConsentPath, "", form.Encode(), "Content-Type", "application/x-www-form-urlencoded")
	testkit.Status(w.t, dec, http.StatusSeeOther)
	return pathOf(w.t, dec.Header().Get("Location"))
}

func (w *world) connectionCount() int {
	w.t.Helper()
	var n int
	if err := w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT count(*) FROM connect.connections`).Scan(&n)
	}); err != nil {
		w.t.Fatal(err)
	}
	return n
}

// callbackWithout follows the platform's redirect in a browser without the binding cookie; it returns the console URL.
func (w *world) callbackWithout(cb string, cookie ...string) *url.URL {
	w.t.Helper()
	var hdr []string
	if len(cookie) > 0 {
		hdr = []string{"Cookie", cookie[0]}
	}
	rec := w.env.Do(w.t, "GET", cb, "", nil, hdr...)
	testkit.Status(w.t, rec, http.StatusSeeOther)
	back, _ := url.Parse(rec.Header().Get("Location"))
	return back
}

func TestConsentBindingRefusesAnotherBrowser(t *testing.T) {
	w := newWorld(t)
	// the attacker's workspace starts a connect flow and sends the consent link to a shop owner, who approves it
	start, _ := w.startFlow("/v1/connect/connections", map[string]any{"platform": "shopify", "shop_domain": "victim-shop", "return_path": "/apps"})
	back := w.callbackWithout(w.approve(start))
	if back.Query().Get("connect") != "confirm" || back.Query().Get("confirm") == "" || back.Path != "/apps" {
		t.Fatalf("a callback without the starting browser's cookie must ask for confirmation, got %s", back)
	}
	if n := w.connectionCount(); n != 0 {
		t.Fatalf("consent phishing: %d connection(s) created from a link approved in another browser", n)
	}
	token := back.Query().Get("confirm")
	// the cookie of another flow does not bind this one
	start2, _ := w.startFlow("/v1/connect/connections", map[string]any{"platform": "daraz"})
	_, cookie3 := w.startFlow("/v1/connect/connections", map[string]any{"platform": "daraz"})
	if b := w.callbackWithout(w.approve(start2), cookie3); b.Query().Get("connect") != "confirm" {
		t.Fatalf("a flow completed with another flow's cookie: %s", b)
	}
	if n := w.connectionCount(); n != 0 {
		t.Fatalf("%d connection(s) created without the flow's own cookie", n)
	}

	// the shop owner's own workspace cannot use the token (RLS: another workspace's request is not found)
	other := w.env.Do(t, "POST", "/public/v1/identity/auth/signup", "", map[string]string{"tenant_name": "Victim Ltd.", "slug": "victim-ltd",
		"email": "owner@victim.test", "password": "long-enough-pass", "name": "Victim", "country": "BD"})
	testkit.Status(t, other, 201)
	victim := testkit.JSON[struct {
		AccessToken string `json:"access_token"`
	}](t, other).AccessToken
	if rec := w.env.Do(t, "POST", "/v1/connect/consent/confirm", victim, map[string]any{"confirm": token}); rec.Code != http.StatusNotFound {
		t.Fatalf("another workspace confirmed: %d %s", rec.Code, rec.Body)
	}
	// someone else in the starting workspace (an admin API key) is not the starter
	key := testkit.JSON[struct {
		Secret string `json:"secret"`
	}](t, w.call("POST", "/v1/identity/api-keys", map[string]any{"name": "zap", "roles": []string{"admin"}}, 201)).Secret
	if rec := w.env.Do(t, "POST", "/v1/connect/consent/confirm", key, map[string]any{"confirm": token}); testkit.ProblemCode(rec) != "not_the_starter" {
		t.Fatalf("not the starter: %d %s", rec.Code, rec.Body)
	}
	// the starter sees what is waiting, never a credential
	pend := w.call("POST", "/v1/connect/consent/pending", map[string]any{"confirm": token}, 200)
	pv := testkit.JSON[connect.PendingConsent](t, pend)
	if pv.Platform != "shopify" || pv.Account == "" || pv.Reconnect {
		t.Fatalf("pending %+v", pv)
	}
	if body := pend.Body.String(); containsAny(body, "simtok", "owv1.") {
		t.Fatalf("a credential leaked into the pending view: %s", body)
	}
	// ... and confirms it: now (and only now) the connection exists
	res := testkit.JSON[connect.ConsentResult](t, w.call("POST", "/v1/connect/consent/confirm", map[string]any{"confirm": token}, 200))
	if res.Outcome != "connected" || res.Connection.ID == uuid.Nil || res.Connection.Status != connect.StatusActive {
		t.Fatalf("confirm %+v", res)
	}
	if n := w.connectionCount(); n != 1 {
		t.Fatalf("%d connections after the confirmation", n)
	}
	// single use
	if rec := w.env.Do(t, "POST", "/v1/connect/consent/confirm", w.owner, map[string]any{"confirm": token}); rec.Code != http.StatusNotFound {
		t.Fatalf("confirmation replayed: %d", rec.Code)
	}
	var pending int
	_ = w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT count(*) FROM connect.oauth_states WHERE sealed_pending <> '' OR confirm_hash <> ''`).Scan(&pending)
	})
	if pending != 1 { // the other (daraz) flow still waits; the confirmed one dropped its grant
		t.Fatalf("%d pending grants, want 1 (the unconfirmed daraz flow)", pending)
	}
}

func TestConsentBindingDeclineAndExpiry(t *testing.T) {
	w := newWorld(t)
	tokenOf := func() string {
		start, _ := w.startFlow("/v1/connect/connections", map[string]any{"platform": "daraz"})
		back := w.callbackWithout(w.approve(start))
		if back.Query().Get("connect") != "confirm" {
			t.Fatalf("no confirmation asked: %s", back)
		}
		return back.Query().Get("confirm")
	}
	tok := tokenOf()
	if rec := w.env.Do(t, "POST", "/v1/connect/consent/decline", w.owner, map[string]any{"confirm": tok}); rec.Code != http.StatusNoContent {
		t.Fatalf("decline %d %s", rec.Code, rec.Body)
	}
	if rec := w.env.Do(t, "POST", "/v1/connect/consent/confirm", w.owner, map[string]any{"confirm": tok}); rec.Code != http.StatusNotFound {
		t.Fatalf("declined request confirmed: %d", rec.Code)
	}
	tok = tokenOf()
	w.env.Clock.Advance(16 * time.Minute)
	if rec := w.env.Do(t, "POST", "/v1/connect/consent/confirm", w.owner, map[string]any{"confirm": tok}); testkit.ProblemCode(rec) != "consent_expired" {
		t.Fatalf("expired confirmation: %d %s", rec.Code, rec.Body)
	}
	var sealed int
	_ = w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT count(*) FROM connect.oauth_states WHERE sealed_pending <> ''`).Scan(&sealed)
	})
	if sealed != 0 || w.connectionCount() != 0 {
		t.Fatalf("declined / expired grants kept: sealed=%d connections=%d", sealed, w.connectionCount())
	}
	if rec := w.env.Do(t, "POST", "/v1/connect/consent/confirm", w.owner, map[string]any{}); rec.Code != 400 && rec.Code != 422 {
		t.Fatalf("empty confirmation %d", rec.Code)
	}
}

// A reconnect follows the same rule: renewed at once in the starting browser only.
func TestConsentBindingReconnect(t *testing.T) {
	w := newWorld(t)
	conn := w.connectPlatform(commerce.PlatformDaraz)
	start, _ := w.startFlow("/v1/connect/connections/"+conn.String()+"/reconnect", map[string]any{"return_path": "/apps"})
	back := w.callbackWithout(w.approve(start))
	if back.Query().Get("connect") != "confirm" || back.Query().Get("connection") != conn.String() {
		t.Fatalf("reconnect without the cookie: %s", back)
	}
	pv := testkit.JSON[connect.PendingConsent](t, w.call("POST", "/v1/connect/consent/pending", map[string]any{"confirm": back.Query().Get("confirm")}, 200))
	if !pv.Reconnect || pv.ConnectionID == nil || *pv.ConnectionID != conn {
		t.Fatalf("pending reconnect %+v", pv)
	}
	res := testkit.JSON[connect.ConsentResult](t, w.call("POST", "/v1/connect/consent/confirm", map[string]any{"confirm": back.Query().Get("confirm")}, 200))
	if res.Outcome != "reconnected" || res.Connection.ID != conn {
		t.Fatalf("reconnect confirm %+v", res)
	}
}

// Key-grant platforms (WooCommerce) post the keys server-to-server: they wait on the state. The first browser that
// returns settles the request: the starting one completes it, any other gets the confirmation; a later return is refused.
func TestConsentBindingKeyGrantReturn(t *testing.T) {
	w := newWorld(t)
	park := func() (string, string) { // a started WooCommerce flow whose keys were posted; returns callback URL + cookie
		start, cookie := w.startFlow("/v1/connect/connections", map[string]any{"platform": "woocommerce", "return_path": "/apps"})
		cb := w.approve(start) // the simulator hands a code; exchange it the way the key POST would deliver the keys
		u, _ := url.Parse(cb)
		au, err := w.env.Deps.Integr.CommerceAuthorizer("woocommerce", commerce.Config{})
		if err != nil {
			t.Fatal(err)
		}
		g, err := au.Exchange(w.ctx, commerce.Callback{Code: u.Query().Get("code"), State: u.Query().Get("state"), RedirectURI: u.Query().Get("redirect_uri"), Query: u.Query()})
		if err != nil {
			t.Fatal(err)
		}
		state := u.Query().Get("state")
		var id uuid.UUID
		if err := w.env.DB.InTenantTx(w.ctx, w.tid, func(tx pgx.Tx) error {
			if err := tx.QueryRow(w.ctx, `SELECT id FROM connect.oauth_states ORDER BY created_at DESC, id DESC LIMIT 1`).Scan(&id); err != nil {
				return err
			}
			sealed, err := w.env.Deps.Vault.SealJSON(w.tid, "connect:pending:"+id.String(), map[string]any{"access_token": g.AccessToken,
				"account_id": g.AccountID, "account_name": g.AccountName, "shop_domain": g.ShopDomain, "extra": g.Extra})
			if err != nil {
				return err
			}
			_, err = tx.Exec(w.ctx, `UPDATE connect.oauth_states SET used_at=$2, sealed_pending=$3, pending_account='Woo shop', pending_at=$2 WHERE id=$1`,
				id, w.env.Clock.Now(), sealed)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return connect.CallbackPath + "?state=" + url.QueryEscape(state) + "&success=1&user_id=" + url.QueryEscape(state), cookie
	}
	// the starting browser returns: connected
	ret, cookie := park()
	if b := w.callbackWithout(ret, cookie); b.Query().Get("connect") != "connected" {
		t.Fatalf("starting browser's return %s", b)
	}
	// another browser returns first: confirmation; the starting browser coming later is refused
	ret, cookie = park()
	b := w.callbackWithout(ret)
	if b.Query().Get("connect") != "confirm" || b.Query().Get("confirm") == "" {
		t.Fatalf("foreign return %s", b)
	}
	if rec := w.env.Do(t, "GET", ret, "", nil, "Cookie", cookie); rec.Code != http.StatusConflict {
		t.Fatalf("a second return must be refused, got %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if n := w.connectionCount(); n != 1 {
		t.Fatalf("%d connections", n)
	}
	res := testkit.JSON[connect.ConsentResult](t, w.call("POST", "/v1/connect/consent/confirm", map[string]any{"confirm": b.Query().Get("confirm")}, 200))
	if res.Outcome != "connected" {
		t.Fatalf("confirm %+v", res)
	}
}

func containsAny(s string, subs ...string) bool {
	for _, x := range subs {
		if strings.Contains(s, x) {
			return true
		}
	}
	return false
}
