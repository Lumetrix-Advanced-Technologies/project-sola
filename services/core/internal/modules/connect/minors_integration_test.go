package connect_test

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// 2026-12-05 minor fixes ("resolve all the minor issues as well").

// BUG-0698: an invalid Shopify shop answers a sentence naming the accepted forms (not just an example), and the admin
// link an owner copies from the browser is accepted.
func TestShopifyShopFieldExplainsAcceptedForms(t *testing.T) {
	w := newWorld(t)
	rec := w.env.Expect(t, "POST", "/v1/connect/connections", w.owner, map[string]any{"platform": "shopify", "shop_domain": "shop.example.com"}, http.StatusBadRequest)
	body := rec.Body.String()
	for _, want := range []string{"shop_domain", "Enter your Shopify store name", "my-store.myshopify.com", "admin.shopify.com/store/my-store"} {
		if !strings.Contains(body, want) {
			t.Fatalf("the shop_domain error lacks %q: %s", want, body)
		}
	}
	w.call("POST", "/v1/connect/connections", map[string]any{"platform": "shopify", "shop_domain": "https://admin.shopify.com/store/Dhaka-Threads/orders"}, 201)
	shop := testkit.TenantScalar[string](t, w.env.DB, w.tid, `SELECT shop_domain FROM connect.oauth_states ORDER BY created_at DESC, id DESC LIMIT 1`)
	if shop != "dhaka-threads.myshopify.com" {
		t.Fatalf("admin link became %q", shop)
	}
}

// BUG-0699: http and private WooCommerce shop addresses are a development exception (simulator AND OWLETLY_ENV dev /
// test), like the other D-831 exceptions. A simulator-mode staging deployment (OWLETLY_ENV=prod) refuses them at
// Start; dev keeps accepting a local shop.
func TestWooCommerceShopDevExceptionNeedsDevEnv(t *testing.T) {
	prod := []testkit.Option{testkit.WithConfig(func(c *config.Config) { c.Env = config.EnvProd })}
	stg := newWorldOpts(t, prod, connect.New())
	for _, shop := range []string{"http://shop.example.com", "https://10.0.0.5", "http://127.0.0.1:8081", "https://localhost/shop", "https://shop.internal"} {
		rec := stg.env.Do(t, "POST", "/v1/connect/connections", stg.owner, map[string]any{"platform": "woocommerce", "shop_domain": shop})
		if rec.Code != http.StatusUnprocessableEntity || testkit.ProblemCode(rec) != "unsafe_url" {
			t.Fatalf("staging accepted the WooCommerce shop %s: %d %s", shop, rec.Code, rec.Body)
		}
	}
	dev := newWorld(t)
	dev.call("POST", "/v1/connect/connections", map[string]any{"platform": "woocommerce", "shop_domain": "http://127.0.0.1:8081"}, 201)
}

// Reconnect within seconds (review finding): a disconnect queues the disconnect erasure; connecting the SAME account
// again before it runs cancels it, so the buyers that came only from the channel are kept (the channel shares them
// again). A job that was already picked up re-checks the connection and does not erase either. An erasure that has
// run is never undone.
func TestReconnectCancelsPendingDisconnectErasure(t *testing.T) {
	mod := connect.New()
	w := newWorldWith(t, mod)
	tee := w.product("ERASE-RACE", 50000, 10)
	shop := w.connectPlatform(commerce.PlatformShopify)
	w.settle()
	l := linkFor(t, w.publishTo(shop, tee), tee)
	extID(t, w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1),
		"phone": "+8801711000091", "name": "Only On Shopify"}}))
	w.settle()
	w.sync(shop, "orders")
	contacts := ports.MustGet[contracts.Contacts](w.env.Deps.Ports)
	_, err := contacts.FindByPhone(w.ctx, w.tid, "+8801711000091")
	must.NoErr(t, err, "the channel buyer was not imported")
	before := w.conn(shop)
	w.simCtl(shop).FailNext("revoke", errors.New("simulate: the platform keeps the account installable"))
	// disconnect, and connect the same account again before any job ran (no settle in between)
	w.call("DELETE", "/v1/connect/connections/"+shop.String(), nil, 200)
	back := w.connectSameAccount(commerce.PlatformShopify, before.ExternalAccountID, before.ShopDomain)
	if back.Query().Get("connect") != "connected" || back.Query().Get("connection") != shop.String() {
		t.Fatalf("connect again %s", back)
	}
	w.settle()
	reqs := testkit.Data[connect.PrivacyRequest](t, w.call("GET", "/v1/connect/privacy?connection_id="+shop.String(), nil, 200))
	if len(reqs) != 1 || reqs[0].Kind != "disconnect_erasure" || reqs[0].Status != "cancelled" || reqs[0].CancelledAt == nil ||
		reqs[0].ContactsErased != 0 || !strings.Contains(reqs[0].Error, "connected again") {
		t.Fatalf("privacy requests after connecting again %+v", reqs)
	}
	_, err = contacts.FindByPhone(w.ctx, w.tid, "+8801711000091")
	must.NoErr(t, err, "the buyer was erased after the owner connected again")
	filtered := testkit.Data[connect.PrivacyRequest](t, w.call("GET", "/v1/connect/privacy?status=cancelled", nil, 200))
	if len(filtered) != 1 {
		t.Fatalf("status filter cancelled: %+v", filtered)
	}
	var audits int
	_ = w.env.DB.InPlatformReadTx(w.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT count(*) FROM platform.audit_log WHERE action='connect.privacy.cancelled' AND resource_id=$1`,
			reqs[0].ID.String()).Scan(&audits)
	})
	if audits != 1 {
		t.Fatalf("cancellation audit rows %d", audits)
	}

	// a job picked up before the revive committed (it read the request as received) re-checks the connection
	must.NoErr(t, w.env.DB.InTenantTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		_, err := tx.Exec(w.ctx, `UPDATE connect.privacy_requests SET status='received', cancelled_at=NULL, error='' WHERE id=$1`, reqs[0].ID)
		return err
	}))
	must.NoErr(t, connect.ProcessPrivacy(w.ctx, mod, w.tid, reqs[0].ID))
	if again := privacyByID(t, w, reqs[0].ID); again.Status != "cancelled" {
		t.Fatalf("a job of a revived connection erased: %+v", again)
	}
	_, err = contacts.FindByPhone(w.ctx, w.tid, "+8801711000091")
	must.NoErr(t, err, "the buyer was erased by the late job")

	// a disconnect whose erasure ran stays erased: connecting again later does not bring the request back
	w.simCtl(shop).FailNext("revoke", errors.New("simulate: the platform keeps the account installable"))
	w.call("DELETE", "/v1/connect/connections/"+shop.String(), nil, 200)
	w.settle()
	var done connect.PrivacyRequest
	for _, r := range testkit.Data[connect.PrivacyRequest](t, w.call("GET", "/v1/connect/privacy?connection_id="+shop.String()+"&status=completed", nil, 200)) {
		done = r
	}
	if done.Status != "completed" || done.ContactsErased != 1 {
		t.Fatalf("second disconnect erasure %+v", done)
	}
	w.connectSameAccount(commerce.PlatformShopify, before.ExternalAccountID, before.ShopDomain)
	w.settle()
	if got := privacyByID(t, w, done.ID); got.Status != "completed" {
		t.Fatalf("a completed erasure changed on connecting again: %+v", got)
	}
}

func privacyByID(t *testing.T, w *world, id uuid.UUID) connect.PrivacyRequest {
	t.Helper()
	for _, r := range testkit.Data[connect.PrivacyRequest](t, w.call("GET", "/v1/connect/privacy", nil, 200)) {
		if r.ID == id {
			return r
		}
	}
	t.Fatalf("privacy request %s not listed", id)
	return connect.PrivacyRequest{}
}

// Cross-origin consent binding (2026-12-05): a console served from another origin than the API
// (VITE_OWLETLY_API_URL) calls Start with credentials 'include'. The API answers credentialed CORS to the console's
// origins only (OWLETLY_CORS_CREDENTIAL_ORIGINS), and the binding cookie is SameSite=None; Secure when the Start
// came from another site (Sec-Fetch-Site, else Origin) — still HttpOnly and scoped to the callback path — so the
// callback is bound to the starting browser and connects at once, without the owner's confirmation.
func TestCrossOriginConsentBinding(t *testing.T) {
	w := newWorld(t)
	_, err := w.env.Deps.Settings.Set(w.ctx, nil, connect.ModuleID, map[string]any{"callback_base_url": "https://api.owletly.test",
		"console_url": "https://app.owletly.example/apps"}, "test")
	must.NoErr(t, err)
	start := func(hdr ...string) (*http.Cookie, connect.StartResult) {
		t.Helper()
		rec := w.env.Do(t, "POST", "/v1/connect/connections", w.owner, map[string]any{"platform": "shopify", "return_path": "/apps"}, hdr...)
		testkit.Status(t, rec, http.StatusCreated)
		var bind *http.Cookie
		for _, c := range rec.Result().Cookies() {
			if strings.HasPrefix(c.Name, "owletly_connect_") && c.MaxAge > 0 {
				bind = c
			}
		}
		if bind == nil || !bind.HttpOnly || !bind.Secure || bind.Path != connect.CallbackPath {
			t.Fatalf("binding cookie %+v (headers %v)", bind, rec.Header().Values("Set-Cookie"))
		}
		return bind, testkit.JSON[connect.StartResult](t, rec)
	}
	for _, c := range []struct {
		name string
		hdr  []string
		want http.SameSite
	}{
		{"cross-site console", []string{"Origin", "https://app.owletly.example", "Sec-Fetch-Site", "cross-site"}, http.SameSiteNoneMode},
		{"cross-origin, no fetch metadata", []string{"Origin", "https://console.other.test"}, http.SameSiteNoneMode},
		{"same-site console", []string{"Origin", "https://app.owletly.test", "Sec-Fetch-Site", "same-site"}, http.SameSiteLaxMode},
		{"same origin", []string{"Origin", "https://api.owletly.test", "Sec-Fetch-Site", "same-origin"}, http.SameSiteLaxMode},
		{"no origin (server to server)", nil, http.SameSiteLaxMode},
	} {
		if got, _ := start(c.hdr...); got.SameSite != c.want {
			t.Errorf("%s: SameSite %v, want %v", c.name, got.SameSite, c.want)
		}
	}
	// the round trip of a cross-site Start: the browser brings the SameSite=None cookie back to the callback
	cookie, res := start("Origin", "https://app.owletly.example", "Sec-Fetch-Site", "cross-site")
	u, _ := url.Parse(res.AuthorizeURL)
	form := u.Query()
	form.Set("decision", "allow")
	dec := w.env.Do(t, "POST", commerce.ConsentPath, "", form.Encode(), "Content-Type", "application/x-www-form-urlencoded")
	testkit.Status(t, dec, http.StatusSeeOther)
	cb := w.env.Do(t, "GET", pathOf(t, dec.Header().Get("Location")), "", nil, "Cookie", cookie.Name+"="+cookie.Value)
	testkit.Status(t, cb, http.StatusSeeOther)
	back, _ := url.Parse(cb.Header().Get("Location"))
	if back.Query().Get("connect") != "connected" || back.Host != "app.owletly.example" {
		t.Fatalf("a bound cross-origin consent did not connect at once: %s", back)
	}
	// EDGE-12 (hosting-topology.md): the callback expires the cookie with the attributes Start set it with (Secure from
	// the https callback, SameSite=None), not from the request, which reached the API without TLS here as it does
	// behind a TLS-terminating load balancer
	var gone *http.Cookie
	for _, c := range cb.Result().Cookies() {
		if c.Name == cookie.Name {
			gone = c
		}
	}
	if gone == nil || gone.MaxAge >= 0 || !gone.Secure || gone.SameSite != http.SameSiteNoneMode || gone.Path != connect.CallbackPath || !gone.HttpOnly {
		t.Fatalf("binding cookie not expired with its own attributes: %+v (headers %v)", gone, cb.Header().Values("Set-Cookie"))
	}

	// credentialed CORS: the console's origin (testkit: the dev default http://localhost:5173) only
	pre := w.env.Do(t, "OPTIONS", "/v1/connect/connections", "", nil, "Origin", "http://localhost:5173", "Access-Control-Request-Method", "POST",
		"Access-Control-Request-Headers", "authorization, content-type")
	if pre.Code != http.StatusNoContent || pre.Header().Get("Access-Control-Allow-Credentials") != "true" ||
		pre.Header().Get("Access-Control-Allow-Origin") != "http://localhost:5173" {
		t.Fatalf("console preflight %d %v", pre.Code, pre.Header())
	}
	ops := w.env.Do(t, "OPTIONS", "/v1/connect/connections", "", nil, "Origin", "http://localhost:5174", "Access-Control-Request-Method", "POST")
	if ops.Header().Get("Access-Control-Allow-Origin") != "http://localhost:5174" || ops.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Fatalf("ops origin got credentialed CORS: %v", ops.Header())
	}
}

// E2E finding (2026-12-05 minor fixes): resuming a paused connection (also: ops un-kill, an in-place reconnect)
// queues the catch-up of the shipments and supplier orders it owes AT ONCE, instead of leaving them to the next tick
// (up to 30 s later). No tick runs in this test.
func TestResumeQueuesTheCatchUpAtOnce(t *testing.T) {
	w := newWorld(t)
	tee := w.product("RESUME-NOW", 50000, 10)
	shop := w.connectPlatform(commerce.PlatformShopify)
	w.settle()
	l := linkFor(t, w.publishTo(shop, tee), tee)
	ext := extID(t, w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1)}}))
	w.settle()
	oid := *w.orderLinks(shop)[ext].OrderID
	shipped := func(tracking string) bool {
		o, err := w.simCtlProvider(shop).GetOrder(w.ctx, ext)
		must.NoErr(t, err)
		for _, f := range o.Fulfillments {
			if f.TrackingNumber == tracking {
				return true
			}
		}
		return false
	}
	w.call("POST", "/v1/connect/connections/"+shop.String()+"/pause", nil, 200)
	w.dispatch(oid, "SF-RESUME-NOW")
	if ol := w.orderLinks(shop)[ext]; ol.FulfillmentPushedAt != nil || !strings.HasPrefix(ol.FulfillmentError, "waiting:") {
		t.Fatalf("paused: %+v", ol)
	}
	w.call("POST", "/v1/connect/connections/"+shop.String()+"/resume", nil, 200)
	w.settle() // the jobs resume queued, no tick
	if ol := w.orderLinks(shop)[ext]; ol.FulfillmentPushedAt == nil || ol.FulfillmentError != "" || !shipped("SF-RESUME-NOW") {
		t.Fatalf("resume left the owed shipment to the next tick: %+v", ol)
	}
	// a resume with nothing owed queues no catch-up
	w.call("POST", "/v1/connect/connections/"+shop.String()+"/pause", nil, 200)
	w.call("POST", "/v1/connect/connections/"+shop.String()+"/resume", nil, 200)
	var queued int
	if err := w.env.DB.InPlatformReadTx(w.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT count(*) FROM platform.jobs WHERE kind=$1 AND status IN ('queued','retrying')`, connect.JobCatchUp).Scan(&queued)
	}); err != nil || queued != 0 {
		t.Fatalf("catch-up jobs queued with nothing owed: %d (%v)", queued, err)
	}
}

// Review of the minor fixes (2026-12-05): a revive that commits WHILE a disconnect erasure job runs. Before, the job
// checked the connection, erased in separate transactions and then marked the request completed — overwriting the
// revive's "cancelled" and erasing the buyers of a channel the owner had just connected again. Now the job runs in
// one transaction that locks the connection (FOR SHARE) first, like the revive: here the revive holds the
// connection and has cancelled the request, the job waits, then sees the request cancelled and erases nothing.
func TestDisconnectErasureWaitsForAConcurrentRevive(t *testing.T) {
	mod := connect.New()
	w := newWorldWith(t, mod)
	tee := w.product("ERASE-LOCK", 50000, 10)
	shop := w.connectPlatform(commerce.PlatformShopify)
	w.settle()
	l := linkFor(t, w.publishTo(shop, tee), tee)
	extID(t, w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1),
		"phone": "+8801711000092", "name": "Revived Meanwhile"}}))
	w.settle()
	w.sync(shop, "orders")
	contacts := ports.MustGet[contracts.Contacts](w.env.Deps.Ports)
	_, err := contacts.FindByPhone(w.ctx, w.tid, "+8801711000092")
	must.NoErr(t, err, "the channel buyer was not imported")
	w.simCtl(shop).FailNext("revoke", errors.New("simulate: the platform keeps the account installable"))
	w.call("DELETE", "/v1/connect/connections/"+shop.String(), nil, 200) // queues the erasure; no settle
	reqs := testkit.Data[connect.PrivacyRequest](t, w.call("GET", "/v1/connect/privacy?connection_id="+shop.String(), nil, 200))
	if len(reqs) != 1 || reqs[0].Status != "received" {
		t.Fatalf("disconnect erasure %+v", reqs)
	}

	// the revive: holds the connection, brings it back and cancels the pending erasure, then commits a moment later
	locked, release, revived := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		revived <- w.env.DB.InTenantTx(w.ctx, w.tid, func(tx pgx.Tx) error {
			if _, err := tx.Exec(w.ctx, `SELECT 1 FROM connect.connections WHERE id=$1 FOR UPDATE`, shop); err != nil {
				return err
			}
			if _, err := tx.Exec(w.ctx, `UPDATE connect.connections SET status='active', disconnected_at=NULL WHERE id=$1`, shop); err != nil {
				return err
			}
			if _, err := tx.Exec(w.ctx, `UPDATE connect.privacy_requests SET status='cancelled', cancelled_at=now(),
				error='cancelled: the account was connected again before the erasure ran' WHERE id=$1 AND status='received'`, reqs[0].ID); err != nil {
				return err
			}
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked
	job := make(chan error, 1)
	go func() { job <- connect.ProcessPrivacy(w.ctx, mod, w.tid, reqs[0].ID) }()
	select {
	case err := <-job:
		close(release)
		<-revived
		t.Fatalf("the erasure job did not wait for the revive holding the connection (err %v): %+v", err, privacyByID(t, w, reqs[0].ID))
	case <-time.After(400 * time.Millisecond):
	}
	close(release)
	must.NoErr(t, <-revived)
	must.NoErr(t, <-job)
	if got := privacyByID(t, w, reqs[0].ID); got.Status != "cancelled" || got.ContactsErased != 0 {
		t.Fatalf("the erasure overwrote the revive's cancellation: %+v", got)
	}
	_, err = contacts.FindByPhone(w.ctx, w.tid, "+8801711000092")
	must.NoErr(t, err, "the buyer was erased although the owner connected again")
}
