package connect_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Run 4 (2026-12-05): in-place reconnect, locations, order-link filters and paging, dismissing failed imports,
// failed runs' error text, the Meta catalog privacy review and the ops read port.

// reconnectRoundTrip renews conn through POST /reconnect and the TEST consent page; other signs in to another
// simulated account. It returns the callback's redirect.
func (w *world) reconnectRoundTrip(conn uuid.UUID, other bool) *url.URL {
	w.t.Helper()
	start, cookie := w.startFlow("/v1/connect/connections/"+conn.String()+"/reconnect",
		map[string]any{"return_path": "/apps/connections/" + conn.String()})
	if !start.Reconnect || start.ConnectionID == nil || *start.ConnectionID != conn {
		w.t.Fatalf("reconnect start %+v", start)
	}
	page := w.env.Do(w.t, "GET", pathOf(w.t, start.AuthorizeURL), "", nil)
	testkit.Status(w.t, page, 200)
	if !strings.Contains(page.Body.String(), "Reconnecting the simulated account") {
		w.t.Fatalf("consent page %s", page.Body.String())
	}
	u, _ := url.Parse(start.AuthorizeURL)
	form := u.Query()
	form.Set("decision", "allow")
	if other {
		form.Set("account_choice", "other")
	}
	dec := w.env.Do(w.t, "POST", commerce.ConsentPath, "", form.Encode(), "Content-Type", "application/x-www-form-urlencoded")
	testkit.Status(w.t, dec, http.StatusSeeOther)
	cb := w.env.Do(w.t, "GET", pathOf(w.t, dec.Header().Get("Location")), "", nil, "Cookie", cookie)
	testkit.Status(w.t, cb, http.StatusSeeOther)
	back, _ := url.Parse(cb.Header().Get("Location"))
	return back
}

func (w *world) tokenHint(conn uuid.UUID) string {
	w.t.Helper()
	var hint string
	if err := w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT token_hint FROM connect.credentials WHERE connection_id=$1`, conn).Scan(&hint)
	}); err != nil {
		w.t.Fatal(err)
	}
	return hint
}

// A connection the platform stopped accepting is renewed in place: same id, links, settings, cursors and order links;
// the error is cleared. Another account is refused and changes nothing. A disconnected connection is refused.
func TestConnectInPlaceReconnect(t *testing.T) {
	w := newWorld(t)
	pid := w.product("RC-1", 150000, 10)
	conn := w.connectPlatform(commerce.PlatformShopify)
	w.settle()
	links := w.publishTo(conn, pid)
	w.call("PATCH", "/v1/connect/connections/"+conn.String(), map[string]any{"default_buffer": 2}, 200)
	w.simulate(conn, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(links[0].ExternalVariantID, 1)}})
	w.sync(conn, "orders")
	before := w.conn(conn)
	if len(w.orderLinks(conn)) != 1 {
		t.Fatal("order not imported")
	}
	// the platform stops accepting the token
	if err := w.env.DB.InTenantTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		_, err := tx.Exec(w.ctx, `UPDATE connect.connections SET status='error', last_error_code='reconnect_required',
			last_error='the channel refused the credentials', consecutive_failures=3 WHERE id=$1`, conn)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var cursorsBefore int
	_ = w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT count(*) FROM connect.sync_cursors WHERE connection_id=$1`, conn).Scan(&cursorsBefore)
	})

	// another account: refused, nothing changes
	back := w.reconnectRoundTrip(conn, true)
	if back.Query().Get("connect") != "error" || back.Query().Get("code") != "account_mismatch" || back.Query().Get("connection") != conn.String() {
		t.Fatalf("other account: %s", back)
	}
	if c := w.conn(conn); c.Status != connect.StatusError || c.LastErrorCode != "reconnect_required" {
		t.Fatalf("after a refused reconnect %+v", c)
	}

	// the same account: renewed in place
	back = w.reconnectRoundTrip(conn, false)
	if back.Query().Get("connect") != "reconnected" || back.Query().Get("connection") != conn.String() || back.Path != "/apps/connections/"+conn.String() {
		t.Fatalf("reconnect redirect %s", back)
	}
	c := w.conn(conn)
	if c.Status != connect.StatusActive || c.LastErrorCode != "" || c.ConsecutiveFailures != 0 || c.ReconnectedAt == nil ||
		c.ExternalAccountID != before.ExternalAccountID || c.Settings.DefaultBuffer != 2 || c.ClearingAccountCode != before.ClearingAccountCode {
		t.Fatalf("reconnected %+v", c)
	}
	if len(w.links(conn, "linked")) != len(links) || len(w.orderLinks(conn)) != 1 {
		t.Fatal("links or order links lost")
	}
	var cursorsAfter, conns int
	_ = w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		if err := tx.QueryRow(w.ctx, `SELECT count(*) FROM connect.sync_cursors WHERE connection_id=$1`, conn).Scan(&cursorsAfter); err != nil {
			return err
		}
		return tx.QueryRow(w.ctx, `SELECT count(*) FROM connect.connections`).Scan(&conns)
	})
	if cursorsAfter < cursorsBefore || conns != 1 {
		t.Fatalf("cursors %d → %d, connections %d", cursorsBefore, cursorsAfter, conns)
	}
	// it syncs again with the renewed credentials
	w.simulate(conn, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(links[0].ExternalVariantID, 1)}})
	w.sync(conn, "orders")
	if len(w.orderLinks(conn)) != 2 {
		t.Fatal("no sync after the reconnect")
	}
	// audited
	var n int
	_ = w.env.DB.InPlatformReadTx(w.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT count(*) FROM platform.audit_log WHERE action='connect.connection.reconnected' AND resource_id=$1`, conn.String()).Scan(&n)
	})
	if n != 1 {
		t.Fatalf("reconnect audit rows %d", n)
	}
	// an API-key connection needs a key of the same account; a disconnected connection cannot be reconnected
	if rec := w.env.Do(t, "POST", "/v1/connect/connections/"+uuid.NewString()+"/reconnect", w.owner, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown connection %d", rec.Code)
	}
	w.call("DELETE", "/v1/connect/connections/"+conn.String(), nil, 200)
	if rec := w.env.Do(t, "POST", "/v1/connect/connections/"+conn.String()+"/reconnect", w.owner, nil); testkit.ProblemCode(rec) != "connection_disconnected" {
		t.Fatalf("disconnected %d %s", rec.Code, rec.Body.String())
	}
}

func TestConnectReconnectAPIKey(t *testing.T) {
	w := newWorld(t)
	sim := w.env.Deps.Integr.CommerceSimulator()
	key, acct, _ := sim.APIKey("whop", "Key Biz", "BDT")
	c := testkit.JSON[connect.Connection](t, w.call("POST", "/v1/connect/connections/api-key", map[string]any{"platform": "whop", "api_key": key, "account_id": acct}, 201))
	if rec := w.env.Do(t, "POST", "/v1/connect/connections/"+c.ID.String()+"/reconnect", w.owner, map[string]any{}); rec.Code != http.StatusBadRequest && rec.Code != 422 {
		t.Fatalf("api-key reconnect without a key %d %s", rec.Code, rec.Body.String())
	}
	other, _, _ := sim.APIKey("whop", "Other Biz", "BDT")
	if rec := w.env.Do(t, "POST", "/v1/connect/connections/"+c.ID.String()+"/reconnect", w.owner, map[string]any{"api_key": other}); testkit.ProblemCode(rec) != "account_mismatch" {
		t.Fatalf("other account's key %d %s", rec.Code, rec.Body.String())
	}
	rec := w.call("POST", "/v1/connect/connections/"+c.ID.String()+"/reconnect", map[string]any{"api_key": key}, 200)
	if strings.Contains(rec.Body.String(), key) {
		t.Fatal("the key was returned")
	}
	if got := testkit.JSON[connect.Connection](t, rec); got.ID != c.ID || got.ReconnectedAt == nil || got.Status != connect.StatusActive {
		t.Fatalf("api-key reconnect %+v", got)
	}
	// an OAuth connection refuses a pasted key
	conn := w.connectPlatform(commerce.PlatformDaraz)
	if rec := w.env.Do(t, "POST", "/v1/connect/connections/"+conn.String()+"/reconnect", w.owner, map[string]any{"api_key": key}); testkit.ProblemCode(rec) != "api_key_not_supported" {
		t.Fatalf("oauth with a key %d %s", rec.Code, rec.Body.String())
	}
}

// GET /connections/{id}/locations lists the channel's locations with their warehouse mapping; platforms without
// stock locations answer supported false.
func TestConnectLocations(t *testing.T) {
	w := newWorld(t)
	conn := w.connectPlatform(commerce.PlatformShopify)
	res := testkit.JSON[connect.LocationsResult](t, w.call("GET", "/v1/connect/connections/"+conn.String()+"/locations", nil, 200))
	if !res.Supported || len(res.Data) != 2 || !res.Data[0].Primary || res.Data[0].WarehouseID != nil {
		t.Fatalf("locations %+v", res)
	}
	wh := testkit.JSON[struct {
		Data []struct {
			ID uuid.UUID `json:"id"`
		} `json:"data"`
	}](t, w.call("GET", "/v1/stock/warehouses", nil, 200)).Data[0].ID
	w.call("PATCH", "/v1/connect/connections/"+conn.String(), map[string]any{"location_map": map[string]any{res.Data[1].ExternalID: wh}}, 200)
	res = testkit.JSON[connect.LocationsResult](t, w.call("GET", "/v1/connect/connections/"+conn.String()+"/locations", nil, 200))
	if res.Data[1].WarehouseID == nil || *res.Data[1].WarehouseID != wh || res.Data[0].WarehouseID != nil {
		t.Fatalf("mapped %+v", res.Data)
	}
	whop := w.connectPlatform(commerce.PlatformWhop)
	if res := testkit.JSON[connect.LocationsResult](t, w.call("GET", "/v1/connect/connections/"+whop.String()+"/locations", nil, 200)); res.Supported || len(res.Data) != 0 {
		t.Fatalf("whop locations %+v", res)
	}
	w.call("GET", "/v1/connect/connections/"+uuid.NewString()+"/locations", nil, 404)
}

// GET /orders filters by order_id and pages beyond 100; a failed import can be dismissed (audited) and stays out;
// failed runs carry their error text; a replayed webhook whose order fails to import says so.
func TestConnectOrderLinksDismissAndRunErrors(t *testing.T) {
	w := newWorld(t)
	pid := w.product("OL-1", 90000, 50)
	conn := w.connectPlatform(commerce.PlatformDaraz)
	w.settle()
	links := w.publishTo(conn, pid)
	for i := 0; i < 3; i++ {
		w.simulate(conn, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(links[0].ExternalVariantID, 1)}})
	}
	w.sync(conn, "orders")
	page := testkit.JSON[struct {
		Data       []connect.OrderLink `json:"data"`
		NextCursor *string             `json:"next_cursor"`
	}](t, w.call("GET", "/v1/connect/orders?connection_id="+conn.String()+"&limit=2", nil, 200))
	if len(page.Data) != 2 || page.NextCursor == nil {
		t.Fatalf("page 1 %+v", page)
	}
	rest := testkit.JSON[struct {
		Data       []connect.OrderLink `json:"data"`
		NextCursor *string             `json:"next_cursor"`
	}](t, w.call("GET", "/v1/connect/orders?connection_id="+conn.String()+"&limit=2&cursor="+url.QueryEscape(*page.NextCursor), nil, 200))
	if len(rest.Data) != 1 || rest.NextCursor != nil || rest.Data[0].ID == page.Data[0].ID || rest.Data[0].ID == page.Data[1].ID {
		t.Fatalf("page 2 %+v", rest)
	}
	oid := *page.Data[0].OrderID
	one := testkit.JSON[struct {
		Data []connect.OrderLink `json:"data"`
	}](t, w.call("GET", "/v1/connect/orders?order_id="+oid.String(), nil, 200)).Data
	if len(one) != 1 || *one[0].OrderID != oid {
		t.Fatalf("order_id filter %+v", one)
	}
	w.call("GET", "/v1/connect/orders?state=nope", nil, 400)

	// an order on a channel listing owletly does not know fails: the run says why
	unknown := w.links(conn, "unmatched")
	if len(unknown) == 0 {
		t.Fatal("the seeded Daraz catalog has no unmatched listing")
	}
	w.simulate(conn, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(unknown[0].ExternalVariantID, 1)}})
	w.sync(conn, "orders")
	runs := testkit.JSON[struct {
		Data []connect.SyncRun `json:"data"`
	}](t, w.call("GET", "/v1/connect/connections/"+conn.String()+"/runs", nil, 200)).Data
	var failedRun *connect.SyncRun
	for i := range runs {
		if runs[i].Kind == "orders_pull" && runs[i].ItemsFailed > 0 {
			failedRun = &runs[i]
			break
		}
	}
	if failedRun == nil || !strings.Contains(failedRun.Error, "unlinked_listing") || !strings.Contains(string(failedRun.Detail), "item_errors") {
		t.Fatalf("failed run without error text %+v", failedRun)
	}
	failed := testkit.JSON[struct {
		Data []connect.OrderLink `json:"data"`
	}](t, w.call("GET", "/v1/connect/orders?state=failed&connection_id="+conn.String(), nil, 200)).Data
	if len(failed) != 1 {
		t.Fatalf("failed imports %+v", failed)
	}
	// dismiss: a reason is required; then it is skipped / dismissed, audited, and a retry does not revive it
	if rec := w.env.Do(t, "POST", "/v1/connect/order-links/"+failed[0].ID.String()+"/dismiss", w.owner, map[string]any{"reason": ""}); rec.Code != 400 {
		t.Fatalf("no reason %d", rec.Code)
	}
	// P2n (NEW-33): Daraz collected this order's money (COD), so it may be paid out already: the owner's dismissal
	// becomes a request and ops decides (connect.dismiss_import)
	req := testkit.JSON[struct {
		Requested bool              `json:"requested"`
		OrderLink connect.OrderLink `json:"order_link"`
	}](t, w.call("POST", "/v1/connect/order-links/"+failed[0].ID.String()+"/dismiss", map[string]any{"reason": "test order from the TEST tools"}, 202))
	if !req.Requested || req.OrderLink.State != "failed" || req.OrderLink.DismissRequestedAt == nil || req.OrderLink.DismissRequestReason != "test order from the TEST tools" {
		t.Fatalf("dismissal request %+v", req)
	}
	opsRes, err := w.env.Deps.Platform.Registry.Invoke(w.ctx, module.ActionCall{Key: connect.ActionDismissImport, TenantID: &w.tid,
		Input: []byte(`{"order_link_id":"` + failed[0].ID.String() + `","reason":"test order from the TEST tools"}`), Actor: audit.System("ops-test")}, w.env.Deps.Audit)
	if err != nil {
		t.Fatal(err)
	}
	d := opsRes.(map[string]any)["order_link"].(connect.OrderLink)
	if d.State != "skipped" || d.SkipReason != connect.SkipDismissed || d.DismissedReason != "test order from the TEST tools" || d.DismissedAt == nil || d.DismissedBy == "" {
		t.Fatalf("dismissed %+v", d)
	}
	if rec := w.env.Do(t, "POST", "/v1/connect/order-links/"+failed[0].ID.String()+"/dismiss", w.owner, map[string]any{"reason": "again please"}); testkit.ProblemCode(rec) != "not_failed" {
		t.Fatalf("dismiss twice %d %s", rec.Code, rec.Body.String())
	}
	w.call("POST", "/v1/connect/connections/"+conn.String()+"/sync", map[string]any{"streams": []string{"orders"}, "retry_failed": true, "full": true}, 202)
	w.settle()
	if l := w.orderLinks(conn)[failed[0].ExternalOrderID]; l.State != "skipped" || l.SkipReason != connect.SkipDismissed {
		t.Fatalf("dismissed import revived %+v", l)
	}
	var n int
	_ = w.env.DB.InPlatformReadTx(w.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT count(*) FROM platform.audit_log WHERE action='connect.order.import_dismissed'`).Scan(&n)
	})
	if n != 1 {
		t.Fatalf("dismiss audit rows %d", n)
	}
	w.call("POST", "/v1/connect/order-links/"+uuid.NewString()+"/dismiss", map[string]any{"reason": "nothing there"}, 404)

	// ops can dismiss too (action), and a replayed order webhook whose import fails says so
	w.simulate(conn, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(unknown[0].ExternalVariantID, 1)}})
	w.sync(conn, "orders")
	failed = testkit.JSON[struct {
		Data []connect.OrderLink `json:"data"`
	}](t, w.call("GET", "/v1/connect/orders?state=failed&connection_id="+conn.String(), nil, 200)).Data
	if len(failed) != 1 {
		t.Fatalf("second failed import %+v", failed)
	}
	res, err := w.env.Deps.Platform.Registry.Invoke(w.ctx, module.ActionCall{Key: connect.ActionDismissImport, TenantID: &w.tid,
		Input: []byte(`{"order_link_id":"` + failed[0].ID.String() + `","reason":"ops: duplicate of a manual order"}`), Actor: audit.System("ops-test")}, w.env.Deps.Audit)
	if err != nil {
		t.Fatal(err)
	}
	if l := res.(map[string]any)["order_link"].(connect.OrderLink); l.State != "skipped" || l.DismissedBy == "" {
		t.Fatalf("ops dismiss %+v", l)
	}
}

// fakeMetaPrivacy plays closer's user hash for connect's tests.
type fakeMetaPrivacy struct{}

func (fakeMetaPrivacy) MetaUserHash(_ context.Context, id string) (string, error) {
	sum := sha256.Sum256([]byte("fake-meta-user:" + id))
	return hex.EncodeToString(sum[:]), nil
}

func testkitJSON[T any](t *testing.T, raw []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return v
}

func (fakeMetaPrivacy) MetaDataDeletions(context.Context, contracts.MetaDataDeletionQuery) ([]contracts.MetaDataDeletion, error) {
	return nil, nil
}

func fakeHash(id string) string {
	h, _ := fakeMetaPrivacy{}.MetaUserHash(context.Background(), id)
	return h
}

// A Meta catalog connection keeps the granting Facebook user's hash; a data deletion request of that user flags it
// for review; ops resolves it in one action (keep clears the flag, disconnect disconnects).
func TestConnectMetaCatalogPrivacyReview(t *testing.T) {
	w := newWorld(t)
	ports.Replace[contracts.MetaPrivacy](w.env.Deps.Ports, fakeMetaPrivacy{})
	// the operator decides by hand (P2i's automatic disconnect switched off: TestMetaDeletionDisconnectsTheCatalog)
	w.openSettings(map[string]any{"meta_deletion_auto_disconnect": false})
	conn := w.connectPlatform(commerce.PlatformMetaCatalog)
	c := w.conn(conn)
	want := fakeHash(commerce.SimMetaUserID(c.ExternalAccountID))
	var stored string
	_ = w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT meta_user_hash FROM connect.connections WHERE id=$1`, conn).Scan(&stored)
	})
	if stored != want {
		t.Fatalf("meta user hash %q, want %q", stored, want)
	}
	if strings.Contains(w.call("GET", "/v1/connect/connections/"+conn.String(), nil, 200).Body.String(), want) {
		t.Fatal("the user hash is returned by the API")
	}
	rv := ports.MustGet[contracts.MetaCatalogReview](w.env.Deps.Ports)
	flagged, err := rv.FlagMetaCatalogUser(w.ctx, want, "ABCDEFGHIJKLMNOPQRST")
	if err != nil || len(flagged) != 1 || flagged[0].ConnectionID != conn || flagged[0].TenantID != w.tid {
		t.Fatalf("flag %+v %v", flagged, err)
	}
	if again, _ := rv.FlagMetaCatalogUser(w.ctx, strings.Repeat("f", 64), "ZZZZZZZZZZZZZZZZZZZZ"); len(again) != 0 {
		t.Fatal("another user's request flagged the catalog")
	}
	if c := w.conn(conn); c.PrivacyReview == nil || c.PrivacyReview.Reason != connect.ReviewMetaDataDeletion || c.PrivacyReview.Ref != "ABCDEFGHIJKLMNOPQRST" {
		t.Fatalf("review flag %+v", c.PrivacyReview)
	}
	ops := ports.MustGet[contracts.ConnectOps](w.env.Deps.Ports)
	if rows, err := ops.OpsPrivacyReviews(w.ctx, "abcdefghijklmnopqrst", 10); err != nil || len(rows) != 1 || rows[0].ConnectionID != conn {
		t.Fatalf("ops reviews %+v %v", rows, err)
	}
	run := func(input string) (any, error) {
		return w.env.Deps.Platform.Registry.Invoke(w.ctx, module.ActionCall{Key: connect.ActionResolveReview, TenantID: &w.tid, Confirm: true,
			Input: []byte(input), Actor: audit.System("ops-test")}, w.env.Deps.Audit)
	}
	if _, err := run(`{"connection_id":"` + conn.String() + `","decision":"keep","reason":"the shop reconnected with another admin"}`); err != nil {
		t.Fatal(err)
	}
	if c := w.conn(conn); c.PrivacyReview != nil || c.Status != connect.StatusActive {
		t.Fatalf("kept %+v", c)
	}
	if _, err := run(`{"connection_id":"` + conn.String() + `","decision":"keep","reason":"nothing to review"}`); err == nil {
		t.Fatal("resolving an unflagged connection")
	}
	_, _ = rv.FlagMetaCatalogUser(w.ctx, want, "ABCDEFGHIJKLMNOPQRST")
	if _, err := run(`{"connection_id":"` + conn.String() + `","decision":"disconnect","reason":"privacy ticket 42"}`); err != nil {
		t.Fatal(err)
	}
	c = w.conn(conn)
	_ = w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT meta_user_hash FROM connect.connections WHERE id=$1`, conn).Scan(&stored)
	})
	if c.Status != connect.StatusDisconnected || c.PrivacyReview != nil || stored != "" {
		t.Fatalf("disconnected by review %+v hash %q", c, stored)
	}
	// a disconnected catalog is never flagged again
	if again, _ := rv.FlagMetaCatalogUser(w.ctx, want, "ABCDEFGHIJKLMNOPQRST"); len(again) != 0 {
		t.Fatal("disconnected connection flagged")
	}
}

// The ops read port: platforms (flag, live adapter, counts), app credentials (masked, env source and drift), a
// workspace's connections with disconnected ones, the connection detail, runs and webhooks paged with replay
// eligibility — never a secret.
func TestConnectOpsReadPort(t *testing.T) {
	w := newWorld(t)
	ops := ports.MustGet[contracts.ConnectOps](w.env.Deps.Ports)
	conn := w.connectPlatform(commerce.PlatformShopify)
	gone := w.connectPlatform(commerce.PlatformDaraz)
	w.call("DELETE", "/v1/connect/connections/"+gone.String(), nil, 200)
	t.Setenv("OWLETLY_CONNECT_SHOPIFY_SECRET", "shopify-app-secret-value-9876")
	t.Setenv("OWLETLY_CONNECT_META_VERIFY", "meta-verify-token-value-5555")
	for _, in := range []string{`{"platform":"shopify","client_id":"shop-app-1","client_secret_env":"OWLETLY_CONNECT_SHOPIFY_SECRET","extra":{"scopes_note":"public-value-abcd"}}`,
		`{"platform":"meta_catalog","client_id":"1234567890","extra":{"config_id":"9988776655"},"extra_secret_env":{"verify_token":"OWLETLY_CONNECT_META_VERIFY"}}`} {
		if _, err := w.env.Deps.Platform.Registry.Invoke(w.ctx, module.ActionCall{Key: connect.ActionSetAppCreds, Confirm: true, Input: []byte(in),
			Actor: audit.System("test")}, w.env.Deps.Audit); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := ops.OpsAppCredentials(w.ctx)
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	for _, secret := range []string{"shopify-app-secret-value-9876", "meta-verify-token-value-5555", "public-value-abcd", "9988776655"} {
		if strings.Contains(body, secret) {
			t.Fatalf("a secret or extra value is shown: %s", secret)
		}
	}
	creds := testkitJSON[struct {
		Data []connect.OpsAppCredentialView `json:"data"`
	}](t, raw).Data
	byPlatform := map[string]connect.OpsAppCredentialView{}
	for _, c := range creds {
		byPlatform[c.Platform] = c
	}
	sh := byPlatform["shopify"]
	if !sh.Configured || sh.ClientID != "shop-app-1" || sh.ClientSecret.Hint != "••••9876" || sh.ClientSecret.Source != "env" ||
		sh.ClientSecret.Env != "OWLETLY_CONNECT_SHOPIFY_SECRET" || sh.ClientSecret.EnvMatches == nil || !*sh.ClientSecret.EnvMatches ||
		sh.WebhookSecret.Set || sh.Extras["scopes_note"].Hint != "••••abcd" || sh.Source != "db" {
		t.Fatalf("shopify app %+v", sh)
	}
	mc := byPlatform["meta_catalog"]
	if !mc.MetaApp || mc.Extras["verify_token"].Hint != "••••5555" || mc.Extras["verify_token"].Env != "OWLETLY_CONNECT_META_VERIFY" || !mc.Extras["config_id"].Set {
		t.Fatalf("meta app %+v", mc)
	}
	if byPlatform["amazon"].Configured || byPlatform["amazon"].Source != "none" {
		t.Fatal("amazon configured?")
	}
	// the variable changed since: drift is visible
	t.Setenv("OWLETLY_CONNECT_SHOPIFY_SECRET", "rotated-elsewhere-0000")
	raw, _ = ops.OpsAppCredentials(w.ctx)
	for _, c := range testkitJSON[struct {
		Data []connect.OpsAppCredentialView `json:"data"`
	}](t, raw).Data {
		if c.Platform == "shopify" && (c.ClientSecret.EnvMatches == nil || *c.ClientSecret.EnvMatches) {
			t.Fatalf("drift not shown %+v", c.ClientSecret)
		}
	}

	raw, err = ops.OpsPlatforms(w.ctx)
	if err != nil {
		t.Fatal(err)
	}
	plats := testkitJSON[struct {
		Data []connect.OpsPlatformView `json:"data"`
	}](t, raw).Data
	if len(plats) != len(commerce.Profiles()) {
		t.Fatalf("platforms %d", len(plats))
	}
	for _, p := range plats {
		if p.Platform == "shopify" && (!p.AppConfigured || p.Connections != 1 || p.Flag.Key != "connect.shopify.enabled" || !p.Flag.Effective || p.APIVersion == "" || p.LiveGate == "") {
			t.Fatalf("shopify platform %+v", p)
		}
		if p.Platform == "daraz" && p.Connections != 0 {
			t.Fatalf("daraz counts a disconnected connection %+v", p)
		}
	}

	raw, err = ops.OpsConnections(w.ctx, w.tid, true)
	if err != nil {
		t.Fatal(err)
	}
	if list := testkitJSON[struct {
		Data []connect.Connection `json:"data"`
	}](t, raw).Data; len(list) != 2 {
		t.Fatalf("with disconnected %d", len(list))
	}
	raw, _ = ops.OpsConnections(w.ctx, w.tid, false)
	if list := testkitJSON[struct {
		Data []connect.Connection `json:"data"`
	}](t, raw).Data; len(list) != 1 || list[0].ID != conn {
		t.Fatalf("live only %+v", list)
	}
	raw, err = ops.OpsConnection(w.ctx, w.tid, gone)
	if err != nil {
		t.Fatal(err)
	}
	det := testkitJSON[struct {
		Connection connect.Connection          `json:"connection"`
		Counts     connect.OpsConnectionCounts `json:"counts"`
	}](t, raw)
	if det.Connection.Status != connect.StatusDisconnected || det.Counts.OrderLinks == nil {
		t.Fatalf("disconnected detail %+v", det)
	}
	if _, err := ops.OpsConnection(w.ctx, uuid.New(), conn); err == nil {
		t.Fatal("a connection read under another workspace")
	}

	// runs and webhooks, paged
	w.sync(conn, "orders")
	w.sync(conn, "orders")
	raw, err = ops.OpsSyncRuns(w.ctx, w.tid, conn, contracts.ConnectOpsQuery{Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	runs := testkitJSON[struct {
		Data       []connect.SyncRun `json:"data"`
		NextCursor *string           `json:"next_cursor"`
	}](t, raw)
	if len(runs.Data) != 1 || runs.NextCursor == nil {
		t.Fatalf("runs page %+v", runs)
	}
	raw, _ = ops.OpsSyncRuns(w.ctx, w.tid, conn, contracts.ConnectOpsQuery{Limit: 1, Cursor: *runs.NextCursor})
	if next := testkitJSON[struct {
		Data []connect.SyncRun `json:"data"`
	}](t, raw).Data; len(next) != 1 || next[0].ID == runs.Data[0].ID {
		t.Fatalf("runs page 2 %+v", next)
	}
	if _, err := ops.OpsSyncRuns(w.ctx, w.tid, conn, contracts.ConnectOpsQuery{Status: "nope"}); err == nil {
		t.Fatal("bad status accepted")
	}
	links := w.links(conn, "")
	w.simulate(conn, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(links[0].ExternalVariantID, 1)}})
	w.settle()
	raw, err = ops.OpsWebhooks(w.ctx, w.tid, conn, contracts.ConnectOpsQuery{})
	if err != nil {
		t.Fatal(err)
	}
	hooks := testkitJSON[struct {
		Data []connect.OpsWebhookView `json:"data"`
	}](t, raw).Data
	if len(hooks) == 0 || hooks[0].Topic == "" || !hooks[0].Replayable {
		t.Fatalf("webhooks %+v", hooks)
	}
	raw, _ = ops.OpsWebhooks(w.ctx, w.tid, gone, contracts.ConnectOpsQuery{})
	for _, h := range testkitJSON[struct {
		Data []connect.OpsWebhookView `json:"data"`
	}](t, raw).Data {
		if h.Replayable || h.ReplayBlocked != "connection_disconnected" {
			t.Fatalf("disconnected webhook replayable %+v", h)
		}
	}
}

// Workspace settings may not set the platform-wide MCP limit per address.
func TestOpenPlatformIPLimitIsGlobalOnly(t *testing.T) {
	w := newWorld(t)
	if _, err := w.env.Deps.Settings.Set(w.ctx, &w.tid, connect.ModuleID, map[string]any{"open_platform": map[string]any{"mcp_ip_rate_per_minute": 5}}, "test"); err == nil {
		t.Fatal("a workspace set mcp_ip_rate_per_minute")
	}
	if _, err := w.env.Deps.Settings.Set(w.ctx, &w.tid, connect.ModuleID, map[string]any{"open_platform": map[string]any{"mcp_rate_per_minute": 30}}, "test"); err != nil {
		t.Fatalf("workspace per-key limit: %v", err)
	}
	if _, err := w.env.Deps.Settings.Set(w.ctx, nil, connect.ModuleID, map[string]any{"open_platform": map[string]any{"mcp_ip_rate_per_minute": 50}}, "test"); err != nil {
		t.Fatalf("global: %v", err)
	}
	rec := w.call("GET", "/v1/connect/mcp/tools", nil, 200)
	if !strings.Contains(rec.Body.String(), `"endpoint":"http://localhost:`) && !strings.Contains(rec.Body.String(), `"endpoint":"http`) {
		t.Fatalf("MCP endpoint is not absolute: %s", rec.Body.String()[:200])
	}
}

// A Daraz COD order (Daraz collects the cash on delivery) imports platform-collected with the buyer's method: nothing
// due from the buyer to the merchant, the total owed by Daraz; the merchant cannot hand it to a courier.
func TestConnectDarazCODImport(t *testing.T) {
	w := newWorld(t)
	pid := w.product("DZ-COD-1", 120000, 10)
	conn := w.connectPlatform(commerce.PlatformDaraz)
	w.settle()
	links := w.publishTo(conn, pid)
	ext := extID(t, w.simulate(conn, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(links[0].ExternalVariantID, 1)}}))
	w.sync(conn, "orders")
	l := w.orderLinks(conn)[ext]
	if l.OrderID == nil || !l.PlatformCollected || l.PaymentStatus != commerce.PaymentCOD {
		t.Fatalf("order link %+v", l)
	}
	o := testkit.JSON[map[string]any](t, w.call("GET", "/v1/sales/orders/"+l.OrderID.String(), nil, 200))
	src := o["source"].(map[string]any)["marketplace"].(map[string]any)
	if o["due_minor"] != float64(0) || o["channel_due_minor"] != o["total_minor"] || src["payment_method"] != "cod" || src["platform_collected"] != true {
		t.Fatalf("daraz COD order due %v channel_due %v total %v source %v", o["due_minor"], o["channel_due_minor"], o["total_minor"], src)
	}
	if rec := w.env.Do(t, "POST", "/v1/sales/orders/"+l.OrderID.String()+"/transition", w.owner, map[string]any{"to": "dispatched"}); testkit.ProblemCode(rec) != "channel_fulfilled" {
		t.Fatalf("hand to courier %d %s", rec.Code, rec.Body.String())
	}
}

// PATCH /listing-drafts/{id} accepts per-channel attributes (validated); on publish they fill only the attributes the
// owner's channel details leave empty.
func TestListingDraftAttributes(t *testing.T) {
	w := newWorld(t)
	pid := testkit.JSON[struct {
		ID uuid.UUID `json:"id"`
	}](t, w.call("POST", "/v1/stock/products", map[string]any{"sku": "ATTR-1", "name": "Cotton Panjabi", "list_price_minor": 150000,
		"cost_minor": 60000, "description": "Hand-stitched.", "attributes": map[string]string{"material": "Cotton"}}, 201)).ID
	w.receive(pid, 5)
	conn := w.connectPlatform(commerce.PlatformDaraz)
	w.settle()
	drafts := testkit.JSON[struct {
		Data []connect.ListingDraft `json:"data"`
	}](t, w.call("POST", "/v1/connect/listing-drafts/generate", map[string]any{"product_ids": []uuid.UUID{pid},
		"connection_ids": []uuid.UUID{conn}, "languages": []string{"en"}}, 201)).Data
	if len(drafts) != 1 {
		t.Fatalf("drafts %+v", drafts)
	}
	id := drafts[0].ID.String()
	w.call("PATCH", "/v1/connect/listing-drafts/"+id, map[string]any{"attributes": map[string]string{"bad key!": "x"}}, 400)
	d := testkit.JSON[connect.ListingDraft](t, w.call("PATCH", "/v1/connect/listing-drafts/"+id,
		map[string]any{"attributes": map[string]string{"brand": "Dhaka Threads", "color_family": "White", "warranty_type": ""}}, 200))
	if d.Attributes["brand"] != "Dhaka Threads" || d.Attributes["color_family"] != "White" || len(d.Attributes) != 2 || !d.Edited || d.Status != "draft" {
		t.Fatalf("edited attributes %+v", d)
	}
	// the owner's channel details win: brand stays the owner's, color_family comes from the draft
	w.call("PUT", "/v1/connect/connections/"+conn.String()+"/listings/"+pid.String(), map[string]any{"category": "10002019",
		"attributes": map[string]string{"brand": "No Brand"}}, 200)
	w.call("POST", "/v1/connect/listing-drafts/"+id+"/approve", nil, 200)
	w.call("POST", "/v1/connect/listing-drafts/"+id+"/publish", nil, 200)
	if links := w.links(conn, "linked"); len(links) == 0 {
		t.Fatal("not published")
	}
	// what the channel receives: the owner's brand, the draft's colour, Daraz bullets in short_description
	in := connect.ApplyDraft(commerce.PlatformDaraz, commerce.ListingInput{Title: "x", Attributes: map[string]string{"brand": "No Brand"}},
		connect.ListingDraft{Title: "Cotton Panjabi", Description: "Soft.", Bullets: []string{"Hand-stitched"}, Attributes: d.Attributes})
	if in.Attributes["brand"] != "No Brand" || in.Attributes["color_family"] != "White" || in.Attributes["short_description"] == "" || in.Title != "Cotton Panjabi" {
		t.Fatalf("applied draft %+v", in.Attributes)
	}
	shop := connect.ApplyDraft(commerce.PlatformShopify, commerce.ListingInput{Title: "x"}, connect.ListingDraft{Title: "T", Description: "D"})
	if len(shop.Attributes) != 0 {
		t.Fatalf("a draft without attributes added some %+v", shop.Attributes)
	}
}
