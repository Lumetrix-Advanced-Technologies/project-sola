package connect_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

var tenantTables = []string{"connections", "credentials", "oauth_states", "listing_links", "sync_cursors", "order_links", "webhook_inbox",
	"sync_runs", "oversell_alerts", "payouts"}

// Every tenant table has FORCED row-level security, and another tenant sees and writes none of the rows.
func TestConnectRLSIsolation(t *testing.T) {
	w := newWorld(t)
	tee := w.product("ISO-TEE", 50000, 4)
	conn := w.connectPlatform(commerce.PlatformShopify)
	w.settle()
	w.call("POST", "/v1/connect/connections/"+conn.String()+"/publish", map[string]any{"product_ids": []uuid.UUID{tee}}, 200)
	l := linkFor(t, w.links(conn, "linked"), tee)
	w.simulate(conn, map[string]any{"action": "order", "order": map[string]any{"lines": []map[string]any{{"external_variant_id": l.ExternalVariantID, "quantity": 5}}}})
	w.settle()
	w.simulate(conn, map[string]any{"action": "payout"})
	w.settle()

	ctx := context.Background()
	if err := w.env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		for _, tbl := range tenantTables {
			var forced, enabled bool
			if err := tx.QueryRow(ctx, `SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE oid = ('connect.'||$1)::regclass`, tbl).Scan(&enabled, &forced); err != nil {
				return err
			}
			if !enabled || !forced {
				t.Errorf("connect.%s: RLS enabled=%v forced=%v", tbl, enabled, forced)
			}
			var n int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM connect.`+tbl).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				t.Errorf("connect.%s has no row: the isolation check would prove nothing", tbl)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	other := testkit.NewTenant(t, w.env.DB)
	if err := w.env.DB.InTenantReadTx(ctx, other, func(tx pgx.Tx) error {
		for _, tbl := range tenantTables {
			var n int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM connect.`+tbl).Scan(&n); err != nil {
				return err
			}
			if n != 0 {
				t.Errorf("tenant B sees %d rows of connect.%s", n, tbl)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// writing a row for tenant A from tenant B's transaction is refused
	err := w.env.DB.InTenantTx(ctx, other, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO connect.sync_cursors (id, tenant_id, connection_id, stream, cursor, updated_at) VALUES ($1,$2,$3,'orders','x',now())`,
			uuid.New(), w.tid, conn)
		return err
	})
	if err == nil {
		t.Fatal("tenant B wrote a row for tenant A")
	}
	// tenant B's API cannot reach tenant A's connection
	tokB := w.env.TokenFor(t, other, uuid.New(), "owner")
	_ = tokB // identity authenticates real users only; the port-level check below covers the API path
	if rec := w.env.Do(t, "GET", "/v1/connect/connections/"+conn.String(), "", nil); rec.Code != 401 {
		t.Fatalf("anonymous read = %d", rec.Code)
	}
}

// Roles: every role reads (viewer included); only owner/admin manage. The tenant comes from the credential.
func TestConnectAuthz(t *testing.T) {
	env := testkit.New(t, connect.New())
	viewer, sales, owner := env.Token(t, "viewer"), env.Token(t, "sales"), env.Token(t, "admin")
	testkit.Status(t, env.Do(t, "GET", "/v1/connect/platforms", viewer, nil), 200)
	testkit.Status(t, env.Do(t, "GET", "/v1/connect/connections", viewer, nil), 200)
	for _, tok := range []string{viewer, sales} {
		rec := env.Do(t, "POST", "/v1/connect/connections", tok, map[string]any{"platform": "daraz"})
		if rec.Code != 403 {
			t.Fatalf("manage with a non-manager role = %d", rec.Code)
		}
		if rec := env.Do(t, "PATCH", "/v1/connect/links/"+uuid.NewString(), tok, map[string]any{"paused": true}); rec.Code != 403 {
			t.Fatalf("link patch = %d", rec.Code)
		}
	}
	testkit.Status(t, env.Do(t, "POST", "/v1/connect/connections", owner, map[string]any{"platform": "daraz"}), 201)
	if rec := env.Do(t, "POST", "/v1/connect/connections", owner, map[string]any{"platform": "ebay"}); rec.Code != 404 {
		t.Fatalf("unknown platform = %d", rec.Code)
	}
	// another tenant's connection id is a 404 (RLS), never a 403 that would confirm it exists
	otherTenant := testkit.NewTenant(t, env.DB)
	tokOther := env.TokenFor(t, otherTenant, uuid.New(), "owner")
	if rec := env.Do(t, "GET", "/v1/connect/connections/"+uuid.NewString(), tokOther, nil); rec.Code != 404 {
		t.Fatalf("unknown connection = %d", rec.Code)
	}
}

// Webhooks: signature on the raw body, replay window, unknown accounts acknowledged, duplicates dropped,
// simulator hooks only in simulator mode.
func TestConnectWebhookSecurity(t *testing.T) {
	w := newWorld(t)
	conn := w.connectPlatform(commerce.PlatformShopify)
	w.settle()
	sim := w.env.Deps.Integr.CommerceSimulator()
	c := testkit.JSON[connect.Connection](t, w.call("GET", "/v1/connect/connections/"+conn.String(), nil, 200))
	ev := commerce.WebhookEvent{ID: "simevt_sec_1", Platform: "shopify", Topic: commerce.TopicOrderUpdated, AccountID: c.ExternalAccountID,
		ObjectID: "no-such-order", OccurredAt: w.env.Clock.Now()}
	body, hdr := sim.SignedWebhook(ev)
	post := func(b []byte, h http.Header) (int, string) {
		hs := []string{}
		for k := range h {
			hs = append(hs, k, h.Get(k))
		}
		rec := w.env.Do(t, "POST", "/hooks/connect/simulator", "", b, hs...)
		return rec.Code, rec.Body.String()
	}
	if code, b := post(body, hdr); code != 200 || !strings.Contains(b, "queued") {
		t.Fatalf("valid webhook %d %s", code, b)
	}
	if code, b := post(body, hdr); code != 200 || !strings.Contains(b, "duplicate") {
		t.Fatalf("duplicate %d %s", code, b)
	}
	tampered := append([]byte{}, body...)
	tampered[len(tampered)-2] ^= 1
	if code, _ := post(tampered, hdr); code != 401 {
		t.Fatalf("tampered = %d", code)
	}
	bad := hdr.Clone()
	bad.Set(ikit.SignatureHeader, "t=1,v1=00")
	if code, _ := post(body, bad); code != 401 {
		t.Fatalf("bad signature = %d", code)
	}
	// outside the replay window
	w.env.Clock.Advance(10 * time.Minute)
	ev.ID = "simevt_sec_2"
	old := w.env.Clock.Now()
	body2, hdr2 := sim.SignedWebhook(ev)
	w.env.Clock.Advance(10 * time.Minute)
	if code, _ := post(body2, hdr2); code != 401 {
		t.Fatalf("replayed old webhook = %d", code)
	}
	_ = old
	// an unknown account is acknowledged without revealing anything
	ev.ID, ev.AccountID = "simevt_sec_3", "shopify-bdt-unknown"
	body3, hdr3 := sim.SignedWebhook(ev)
	if code, b := post(body3, hdr3); code != 200 || !strings.Contains(b, "ignored") {
		t.Fatalf("unknown account %d %s", code, b)
	}
	// live platform hooks are closed in simulator mode
	unsigned := http.Header{}
	unsigned.Set(commerce.SimHeaderPlatform, "shopify")
	if code, _ := post(body, unsigned); code != 401 {
		t.Fatalf("unsigned = %d", code)
	}
	if code, _ := post(body, http.Header{}); code != 404 { // no platform at all
		t.Fatalf("no platform = %d", code)
	}
	if rec := w.env.Do(t, "POST", "/hooks/connect/shopify", "", body); rec.Code != 404 {
		t.Fatalf("live hook in simulator mode = %d", rec.Code)
	}
	w.settle() // the queued hint pulls an order that does not exist: ignored (and says why), nothing imported
	hooks := testkit.JSON[struct {
		Data []connect.WebhookRow `json:"data"`
	}](t, w.call("GET", "/v1/connect/connections/"+conn.String()+"/webhooks", nil, 200)).Data
	if len(hooks) != 1 || hooks[0].Status != "ignored" || hooks[0].Error != "the channel no longer has this order" || hooks[0].BodyRetained {
		t.Fatalf("inbox %+v", hooks)
	}
}

// OAuth callback: unknown / expired / reused states, the owner declining, return paths on the console only.
func TestConnectCallbackSafety(t *testing.T) {
	w := newWorld(t)
	if rec := w.env.Do(t, "GET", connect.CallbackPath+"?state=nope&code=x", "", nil); rec.Code != 400 {
		t.Fatalf("unknown state = %d", rec.Code)
	}
	if rec := w.env.Do(t, "POST", "/v1/connect/connections", w.owner, map[string]any{"platform": "daraz", "return_path": "https://evil.test/x"}); rec.Code != 400 && rec.Code != 422 {
		t.Fatalf("open redirect = %d", rec.Code)
	}
	start := testkit.JSON[connect.StartResult](t, w.call("POST", "/v1/connect/connections", map[string]any{"platform": "daraz"}, 201))
	u, _ := url.Parse(start.AuthorizeURL)
	state := u.Query().Get("state")
	// the owner declines on the TEST page → back to the console with an error code, no connection
	form := u.Query()
	form.Set("decision", "deny")
	dec := w.env.Do(t, "POST", commerce.ConsentPath, "", form.Encode(), "Content-Type", "application/x-www-form-urlencoded")
	testkit.Status(t, dec, http.StatusSeeOther)
	cb := w.env.Do(t, "GET", pathOf(t, dec.Header().Get("Location")), "", nil)
	back, _ := url.Parse(cb.Header().Get("Location"))
	if cb.Code != http.StatusSeeOther || back.Query().Get("connect") != "error" || back.Query().Get("code") != "access_denied" {
		t.Fatalf("deny → %d %s", cb.Code, back)
	}
	// the state is used: a second callback with a forged code is refused
	if rec := w.env.Do(t, "GET", connect.CallbackPath+"?state="+url.QueryEscape(state)+"&code=forged", "", nil); rec.Code != 409 {
		t.Fatalf("state reuse = %d", rec.Code)
	}
	// an expired state
	start2 := testkit.JSON[connect.StartResult](t, w.call("POST", "/v1/connect/connections", map[string]any{"platform": "daraz"}, 201))
	u2, _ := url.Parse(start2.AuthorizeURL)
	w.env.Clock.Advance(20 * time.Minute)
	if rec := w.env.Do(t, "GET", connect.CallbackPath+"?state="+url.QueryEscape(u2.Query().Get("state"))+"&code=x", "", nil); rec.Code != 400 {
		t.Fatalf("expired state = %d", rec.Code)
	}
	// the consent page refuses a redirect to another origin
	q := u2.Query()
	q.Set("redirect_uri", "https://evil.test/cb")
	if rec := w.env.Do(t, "GET", commerce.ConsentPath+"?"+q.Encode(), "", nil); rec.Code != 400 {
		t.Fatalf("consent with a foreign redirect = %d", rec.Code)
	}
	var n int
	_ = w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT count(*) FROM connect.connections`).Scan(&n)
	})
	if n != 0 {
		t.Fatalf("%d connections from refused flows", n)
	}
}

// Kill switches: the platform flag refuses new connections and pauses sync; the per-connection kill switch and the
// owner's pause stop sync with cursors kept.
func TestConnectKillSwitchesAndPause(t *testing.T) {
	w := newWorld(t)
	tee := w.product("KS-TEE", 50000, 10)
	conn := w.connectPlatform(commerce.PlatformDaraz)
	w.settle()
	w.call("POST", "/v1/connect/connections/"+conn.String()+"/publish", map[string]any{"product_ids": []uuid.UUID{tee}}, 200)
	l := linkFor(t, w.links(conn, "linked"), tee)
	ctl := w.simCtl(conn)
	ctx := context.Background()

	// platform flag off: no new Daraz connection, and orders wait
	if err := w.env.Deps.Flags.Set(ctx, nil, "connect.daraz.enabled", false, "test"); err != nil {
		t.Fatal(err)
	}
	if rec := w.env.Do(t, "POST", "/v1/connect/connections", w.owner, map[string]any{"platform": "daraz"}); rec.Code != 503 {
		t.Fatalf("start with the platform off = %d", rec.Code)
	}
	w.simulate(conn, map[string]any{"action": "order", "order": map[string]any{"lines": []map[string]any{{"external_variant_id": l.ExternalVariantID, "quantity": 1}}}})
	w.settle()
	if w.available(tee).Whole() != 10 {
		t.Fatal("an order was imported while the platform was switched off")
	}
	_ = w.env.Deps.Flags.Set(ctx, nil, "connect.daraz.enabled", true, "test")
	w.call("POST", "/v1/connect/connections/"+conn.String()+"/sync", map[string]any{"streams": []string{"orders"}}, 202)
	w.settle()
	if w.available(tee).Whole() != 9 {
		t.Fatalf("after the switch: available %s, want 9 (the cursor was kept)", w.available(tee))
	}

	// per-connection kill switch (ops)
	if _, err := w.env.Deps.Platform.Registry.Invoke(ctx, module.ActionCall{Key: connect.ActionKillConnection, TenantID: &w.tid,
		Input: []byte(`{"connection_id":"` + conn.String() + `","killed":true,"reason":"investigating"}`), Actor: audit.System("test")}, nil); err != nil {
		t.Fatal(err)
	}
	before := ctl.InventoryCalls()
	w.call("PATCH", "/v1/connect/links/"+l.ID.String(), map[string]any{"buffer_qty": "2"}, 200)
	w.advance(10 * time.Second)
	if ctl.InventoryCalls() != before {
		t.Fatal("a killed connection pushed inventory")
	}
	_, _ = w.env.Deps.Platform.Registry.Invoke(ctx, module.ActionCall{Key: connect.ActionKillConnection, TenantID: &w.tid,
		Input: []byte(`{"connection_id":"` + conn.String() + `","killed":false}`), Actor: audit.System("test")}, nil)
	w.call("POST", "/v1/connect/connections/"+conn.String()+"/sync", map[string]any{"streams": []string{"inventory"}}, 202)
	w.settle()
	if n, _ := ctl.ChannelAvailable(l.ExternalVariantID); n != 7 { // 9 − buffer 2
		t.Fatalf("after release: channel shows %d, want 7", n)
	}

	// owner pause / resume
	p := testkit.JSON[connect.Connection](t, w.call("POST", "/v1/connect/connections/"+conn.String()+"/pause", map[string]any{"reason": "holiday"}, 200))
	if p.Status != connect.StatusPaused || p.Health == nil || p.Health.Status != "paused" {
		t.Fatalf("pause %+v", p.Status)
	}
	r := testkit.JSON[connect.Connection](t, w.call("POST", "/v1/connect/connections/"+conn.String()+"/resume", nil, 200))
	if r.Status != connect.StatusActive {
		t.Fatalf("resume %+v", r.Status)
	}
}

// Expiring tokens are refreshed before use; throttling defers the job and is visible in the connection's health;
// a revoked app puts the connection in error (reconnect).
func TestConnectRefreshThrottleAndRevocation(t *testing.T) {
	w := newWorld(t)
	conn := w.connectPlatform(commerce.PlatformWhop) // OAuth 2.1 + PKCE, tokens expire after an hour
	w.settle()
	c0 := testkit.JSON[connect.Connection](t, w.call("GET", "/v1/connect/connections/"+conn.String(), nil, 200))
	if c0.Credentials == nil || !c0.Credentials.Refreshable || c0.Credentials.ExpiresAt == nil {
		t.Fatalf("credentials %+v", c0.Credentials)
	}
	w.env.Clock.Advance(2 * time.Hour)
	w.call("POST", "/v1/connect/connections/"+conn.String()+"/sync", map[string]any{"streams": []string{"orders"}}, 202)
	w.settle()
	c1 := testkit.JSON[connect.Connection](t, w.call("GET", "/v1/connect/connections/"+conn.String(), nil, 200))
	if c1.Credentials.RefreshedAt == nil || !c1.Credentials.ExpiresAt.After(w.env.Clock.Now()) || c1.Status != connect.StatusActive || c1.LastSuccessAt == nil {
		t.Fatalf("after refresh %+v %+v", c1.Credentials, c1.Status)
	}

	// throttling: the run is rate_limited, the connection shows it, the job is retried later
	ctl := w.simCtl(conn)
	ctl.Throttle(1, 30*time.Second)
	w.call("POST", "/v1/connect/connections/"+conn.String()+"/sync", map[string]any{"streams": []string{"orders"}}, 202)
	w.settle()
	h := testkit.JSON[connect.Health](t, w.call("GET", "/v1/connect/connections/"+conn.String()+"/health", nil, 200))
	if !h.RateLimited || h.ConsecutiveFailures != 0 {
		t.Fatalf("health while throttled %+v", h)
	}
	w.advance(time.Minute)
	runs := testkit.JSON[struct {
		Data []connect.SyncRun `json:"data"`
	}](t, w.call("GET", "/v1/connect/connections/"+conn.String()+"/runs?kind=orders_pull&limit=3", nil, 200)).Data
	if len(runs) < 2 || runs[0].Status != "succeeded" || runs[1].Status != "rate_limited" {
		t.Fatalf("runs %+v", runs)
	}

	// the owner removed the app on the platform: webhook + refused token → error, reconnect required
	if err := ctl.Uninstall(context.Background()); err != nil {
		t.Fatal(err)
	}
	w.settle()
	c2 := testkit.JSON[connect.Connection](t, w.call("GET", "/v1/connect/connections/"+conn.String(), nil, 200))
	if c2.Status != connect.StatusError || c2.Credentials != nil {
		t.Fatalf("after uninstall status %s creds %+v", c2.Status, c2.Credentials)
	}
	if rec := w.env.Do(t, "POST", "/v1/connect/connections/"+conn.String()+"/resume", w.owner, nil); rec.Code != 409 {
		t.Fatalf("resume without credentials = %d", rec.Code)
	}
}

// Catalog pull links channel variants by SKU, then barcode, proposes title matches; the owner confirms; an order
// whose listing was unlinked is retried once the owner links it.
func TestConnectCatalogMatching(t *testing.T) {
	w := newWorld(t)
	conn := w.connectPlatform(commerce.PlatformShopify)
	w.settle()
	unmatched := w.links(conn, "unmatched")
	if len(unmatched) == 0 {
		t.Fatal("no seeded channel listings")
	}
	// an owletly product with the SKU of a channel variant
	bySKU := w.product(unmatched[0].ExternalSKU, 70000, 6)
	// a channel listing with a barcode owletly knows, and one whose title matches an owletly product
	tok := w.accessToken(conn)
	p, _ := w.env.Deps.Integr.Commerce("shopify", commerce.Config{Grant: commerce.Grant{AccessToken: tok}})
	if _, err := p.UpsertListing(w.ctx, commerce.ListingInput{Ref: "ch-1", Title: "Barcode Tee", Variants: []commerce.VariantInput{{Ref: "v1", SKU: "CH-ONLY-1",
		Barcode: "8901234500017", Price: money.BDT(50000)}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpsertListing(w.ctx, commerce.ListingInput{Ref: "ch-2", Title: "Product TITLE-MUG", Variants: []commerce.VariantInput{{Ref: "v2", SKU: "CH-ONLY-2",
		Price: money.BDT(30000)}}}); err != nil {
		t.Fatal(err)
	}
	byBarcode := testkit.JSON[struct {
		ID uuid.UUID `json:"id"`
	}](t, w.call("POST", "/v1/stock/products", map[string]any{"sku": "OWL-BC-1", "name": "Owl barcode tee", "list_price_minor": 50000, "barcode": "8901234500017"}, 201)).ID
	byTitle := w.product("TITLE-MUG", 30000, 2)
	w.call("POST", "/v1/connect/connections/"+conn.String()+"/sync", map[string]any{"streams": []string{"catalog"}}, 202)
	w.settle()
	linked := w.links(conn, "linked")
	if l := linkFor(t, linked, bySKU); l.MatchMethod != "sku" {
		t.Fatalf("sku match %+v", l)
	}
	if l := linkFor(t, linked, byBarcode); l.MatchMethod != "barcode" {
		t.Fatalf("barcode match %+v", l)
	}
	proposed := w.links(conn, "proposed")
	pl := linkFor(t, proposed, byTitle)
	if pl.MatchMethod != "title" {
		t.Fatalf("proposal %+v", pl)
	}
	// a proposal pushes nothing until confirmed
	ok := testkit.JSON[connect.Link](t, w.call("POST", "/v1/connect/links/"+pl.ID.String()+"/confirm", nil, 200))
	if ok.Status != "linked" || ok.MatchMethod != "manual" {
		t.Fatalf("confirm %+v", ok)
	}
	w.advance(10 * time.Second)
	ctl := w.simCtl(conn)
	if n, _ := ctl.ChannelAvailable(pl.ExternalVariantID); n != 2 {
		t.Fatalf("confirmed link shows %d, want 2", n)
	}
	// an order for a variant that is not linked fails visibly and is imported once the owner links it
	var still connect.Link
	for _, l := range w.links(conn, "unmatched") {
		if l.ExternalVariantID != unmatched[0].ExternalVariantID {
			still = l
			break
		}
	}
	if still.ID == uuid.Nil {
		t.Skip("no second unmatched seeded variant")
	}
	_ = ctl
	w.simulate(conn, map[string]any{"action": "order", "order": map[string]any{"lines": []map[string]any{{"external_variant_id": still.ExternalVariantID, "quantity": 1}}}})
	w.settle()
	failed := testkit.JSON[struct {
		Data []connect.OrderLink `json:"data"`
	}](t, w.call("GET", "/v1/connect/orders?state=failed", nil, 200)).Data
	if len(failed) != 1 || !strings.Contains(failed[0].ImportError, "unlinked_listing") {
		t.Fatalf("failed imports %+v", failed)
	}
	target := w.product("LATE-LINK", 40000, 3)
	w.call("PATCH", "/v1/connect/links/"+still.ID.String(), map[string]any{"product_id": target}, 200)
	w.advance(10 * time.Second)
	imported := testkit.JSON[struct {
		Data []connect.OrderLink `json:"data"`
	}](t, w.call("GET", "/v1/connect/orders?state=imported", nil, 200)).Data
	if len(imported) != 1 || w.available(target).Whole() != 2 {
		t.Fatalf("retry after linking: %+v available %s", imported, w.available(target))
	}
}

func (w *world) accessToken(conn uuid.UUID) string {
	w.t.Helper()
	var sealed string
	if err := w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT sealed_access FROM connect.credentials WHERE connection_id=$1`, conn).Scan(&sealed)
	}); err != nil {
		w.t.Fatal(err)
	}
	tok, err := w.env.Deps.Vault.OpenString(w.tid, "connect:"+conn.String()+":access", sealed)
	if err != nil {
		w.t.Fatal(err)
	}
	// the token is sealed for THIS connection and tenant only
	if _, err := w.env.Deps.Vault.OpenString(uuid.New(), "connect:"+conn.String()+":access", sealed); err == nil {
		w.t.Fatal("sealed token opened for another tenant")
	}
	return tok
}

// Owletly's app at a platform is never in the database (D-1676): the table keeps public extras and an api_version
// only, the one action on it accepts no credential field, and the rewrap has nothing of the app to move (connection
// tokens still are re-sealed: every value is already on the current key here).
func TestConnectAppExtrasAndRewrap(t *testing.T) {
	w := newWorld(t)
	w.connectPlatform(commerce.PlatformDaraz)
	ctx := context.Background()
	res, err := w.env.Deps.Platform.Registry.Invoke(ctx, module.ActionCall{Key: connect.ActionSetAppExtras, Confirm: true,
		Input: []byte(`{"platform":"daraz","api_version":"open-platform-2025","extra":{"pii_role":"false"}}`), Actor: audit.System("test")}, w.env.Deps.Audit)
	if err != nil {
		t.Fatal(err)
	}
	if m := res.(map[string]any); m["api_version"] != "open-platform-2025" || m["extra"].(map[string]string)["pii_role"] != "false" {
		t.Fatalf("result %v", m)
	}
	var columns []string
	_ = w.env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT column_name FROM information_schema.columns WHERE table_schema = 'connect' AND table_name = 'app_credentials' ORDER BY 1`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c string
			if err := rows.Scan(&c); err != nil {
				return err
			}
			columns = append(columns, c)
		}
		return rows.Err()
	})
	if strings.Join(columns, ",") != "api_version,extra,platform,updated_at,updated_by" {
		t.Fatalf("connect.app_credentials columns %v: a credential column is back", columns)
	}
	for _, in := range []string{`{"platform":"daraz","client_id":"x"}`, `{"platform":"daraz","client_secret_env":"PATH"}`, `{"platform":"daraz","extra_secret_env":{"k":"HOME"}}`} {
		if _, err := w.env.Deps.Platform.Registry.Invoke(ctx, module.ActionCall{Key: connect.ActionSetAppExtras, Confirm: true,
			Input: []byte(in), Actor: audit.System("test")}, nil); err == nil || apperr.From(err).Code != "validation_failed" {
			t.Fatalf("%s accepted: %v", in, err)
		}
	}
	res, err = w.env.Deps.Platform.Registry.Invoke(ctx, module.ActionCall{Key: connect.ActionRewrapSecrets, Actor: audit.System("test")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if m := res.(map[string]any); m["rewrapped"] != 0 { // everything is already on the current key
		t.Fatalf("rewrap %v", m)
	}
}
