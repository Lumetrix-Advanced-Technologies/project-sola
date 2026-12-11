package connect_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/modules/books"
	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/modules/crm"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

type world struct {
	t     *testing.T
	env   *testkit.Env
	tid   uuid.UUID
	owner string
	ctx   context.Context
}

func (w *world) call(method, path string, body any, want int) *httptest.ResponseRecorder {
	w.t.Helper()
	rec := w.env.Do(w.t, method, path, w.owner, body)
	if rec.Code != want {
		w.t.Fatalf("%s %s = %d, want %d: %s", method, path, rec.Code, want, rec.Body.String())
	}
	return rec
}

func (w *world) settle() {
	w.t.Helper()
	for i := 0; i < 20; i++ {
		if w.env.Drain(w.t)+w.env.RunJobs(w.t) == 0 {
			return
		}
	}
}

// advance moves the clock past the inventory debounce and settles.
func (w *world) advance(d time.Duration) {
	w.t.Helper()
	w.env.Clock.Advance(d)
	w.settle()
}

func newWorld(t *testing.T) *world {
	t.Helper()
	return newWorldWith(t, connect.New())
}

// newWorldWith is newWorld with a given connect module (tests that install hooks on it) and extra modules.
func newWorldWith(t *testing.T, conn module.Module, extra ...module.Module) *world {
	t.Helper()
	return newWorldOpts(t, nil, conn, extra...)
}

// newWorldOpts is newWorldWith with testkit options (e.g. another OWLETLY_ENV).
func newWorldOpts(t *testing.T, opts []testkit.Option, conn module.Module, extra ...module.Module) *world {
	t.Helper()
	env := testkit.NewWith(t, append([]module.Module{identity.New(), books.New(), stock.New(), crm.New(), sales.New(), conn}, extra...), opts)
	env.Deps.Integr.SetCommerceDeliverer(func(_ context.Context, body []byte, hdr http.Header) error {
		req := httptest.NewRequest(http.MethodPost, "/hooks/connect/simulator", bytes.NewReader(body))
		req.Header = hdr.Clone()
		rec := httptest.NewRecorder()
		env.Handler.ServeHTTP(rec, req)
		if rec.Code >= 300 {
			return fmt.Errorf("hook: HTTP %d %s", rec.Code, rec.Body.String())
		}
		return nil
	})
	signup := env.Do(t, "POST", "/public/v1/identity/auth/signup", "", map[string]string{"tenant_name": "Connect Test Ltd.", "slug": "connect-test",
		"email": "owner@connect.test", "password": "long-enough-pass", "name": "Owner", "country": "BD"})
	testkit.Status(t, signup, 201)
	sess := testkit.JSON[struct {
		AccessToken string `json:"access_token"`
		Tenant      struct {
			ID uuid.UUID `json:"id"`
		} `json:"tenant"`
	}](t, signup)
	w := &world{t: t, env: env, tid: sess.Tenant.ID, owner: sess.AccessToken, ctx: context.Background()}
	if _, err := env.Deps.Platform.Registry.Invoke(w.ctx, module.ActionCall{Key: stock.ActionProvision, TenantID: &w.tid, Actor: audit.System("test")}, nil); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *world) product(sku string, priceMinor int64, stockQty int) uuid.UUID {
	w.t.Helper()
	p := testkit.JSON[struct {
		ID uuid.UUID `json:"id"`
	}](w.t, w.call("POST", "/v1/stock/products", map[string]any{"sku": sku, "name": "Product " + sku, "list_price_minor": priceMinor,
		"cost_minor": priceMinor / 2}, 201))
	wh := testkit.JSON[struct {
		Data []struct {
			ID uuid.UUID `json:"id"`
		} `json:"data"`
	}](w.t, w.call("GET", "/v1/stock/warehouses", nil, 200))
	w.call("POST", "/v1/stock/moves", map[string]any{"kind": "receipt", "ref": "RCPT-" + sku, "lines": []map[string]any{{"product_id": p.ID,
		"qty": stockQty, "warehouse_id": wh.Data[0].ID, "unit_cost_minor": priceMinor / 2}}}, 201)
	return p.ID
}

func (w *world) available(pid uuid.UUID) qty.Qty {
	w.t.Helper()
	q, err := ports.MustGet[contracts.Inventory](w.env.Deps.Ports).Available(w.ctx, w.tid, pid, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	return q
}

func pathOf(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.RequestURI()
}

// bindCookie is the "Cookie" header the starting browser sends back to the callback: the consent-binding cookie a
// Start response sets (HttpOnly, SameSite=Lax, scoped to the callback path).
func bindCookie(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var parts []string
	for _, c := range rec.Result().Cookies() {
		if !strings.HasPrefix(c.Name, "owletly_connect_") || c.Value == "" || c.MaxAge <= 0 {
			continue
		}
		if !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != connect.CallbackPath {
			t.Fatalf("binding cookie attributes %+v", c)
		}
		parts = append(parts, c.Name+"="+c.Value)
	}
	if len(parts) != 1 {
		t.Fatalf("Start set %d binding cookies: %v", len(parts), rec.Header().Values("Set-Cookie"))
	}
	return parts[0]
}

// startFlow POSTs a Start (path: /v1/connect/connections or .../reconnect) and returns its answer and the binding cookie.
func (w *world) startFlow(path string, body map[string]any) (connect.StartResult, string) {
	w.t.Helper()
	rec := w.call("POST", path, body, 201)
	return testkit.JSON[connect.StartResult](w.t, rec), bindCookie(w.t, rec)
}

// connectPlatform runs the full consent round trip and returns the new connection id.
func (w *world) connectPlatform(platform string) uuid.UUID {
	w.t.Helper()
	start, cookie := w.startFlow("/v1/connect/connections", map[string]any{"platform": platform,
		"display_name": "My " + platform, "return_path": "/apps"})
	if start.Mode != "simulator" || !strings.Contains(start.AuthorizeURL, commerce.ConsentPath) {
		w.t.Fatalf("start %+v", start)
	}
	page := w.env.Do(w.t, "GET", pathOf(w.t, start.AuthorizeURL), "", nil)
	testkit.Status(w.t, page, 200)
	if !strings.Contains(page.Body.String(), "TEST MODE") || page.Header().Get("Content-Security-Policy") == "" {
		w.t.Fatalf("consent page %s", page.Body.String())
	}
	u, _ := url.Parse(start.AuthorizeURL)
	form := u.Query()
	form.Set("decision", "allow")
	form.Set("shop_name", "Dhaka Threads on "+platform)
	dec := w.env.Do(w.t, "POST", commerce.ConsentPath, "", form.Encode(), "Content-Type", "application/x-www-form-urlencoded")
	testkit.Status(w.t, dec, http.StatusSeeOther)
	cb := w.env.Do(w.t, "GET", pathOf(w.t, dec.Header().Get("Location")), "", nil, "Cookie", cookie)
	testkit.Status(w.t, cb, http.StatusSeeOther)
	back, _ := url.Parse(cb.Header().Get("Location"))
	if back.Query().Get("verify") == "1" { // WooCommerce (P2k): the starter types the code placed in the shop
		back = w.confirmShopCode(back)
	}
	if back.Query().Get("connect") != "connected" || back.Path != "/apps" {
		w.t.Fatalf("callback redirect %s", back)
	}
	// the state is single use: a replay of the callback lands on the same connection, never a second one
	again := w.env.Do(w.t, "GET", pathOf(w.t, dec.Header().Get("Location")), "", nil)
	if l, _ := url.Parse(again.Header().Get("Location")); again.Code != http.StatusSeeOther || l.Query().Get("connection") != back.Query().Get("connection") {
		w.t.Fatalf("callback replay %d %s", again.Code, again.Header().Get("Location"))
	}
	id, err := uuid.Parse(back.Query().Get("connection"))
	if err != nil {
		w.t.Fatal(err)
	}
	return id
}

// confirmShopCode answers a WooCommerce confirmation (P2k) with the code the simulated shop shows and returns the
// console URL the connection would land on.
func (w *world) confirmShopCode(back *url.URL) *url.URL {
	w.t.Helper()
	code := w.env.Deps.Integr.CommerceSimulator().SimLatestVerificationCode(commerce.PlatformWooCommerce)
	if code == "" {
		w.t.Fatal("no shop verification code was placed")
	}
	res := testkit.JSON[connect.ConsentResult](w.t, w.call("POST", "/v1/connect/consent/confirm",
		map[string]any{"confirm": back.Query().Get("confirm"), "code": code}, 200))
	u, _ := url.Parse("/apps?connect=" + res.Outcome + "&platform=woocommerce&connection=" + res.Connection.ID.String())
	return u
}

func (w *world) simulate(conn uuid.UUID, body map[string]any) map[string]any {
	w.t.Helper()
	return testkit.JSON[map[string]any](w.t, w.call("POST", "/v1/connect/connections/"+conn.String()+"/simulate", body, 200))
}

func (w *world) links(conn uuid.UUID, status string) []connect.Link {
	w.t.Helper()
	return testkit.JSON[struct {
		Data []connect.Link `json:"data"`
	}](w.t, w.call("GET", "/v1/connect/connections/"+conn.String()+"/links?status="+status, nil, 200)).Data
}

func (w *world) simCtl(conn uuid.UUID) commerce.SimControl {
	w.t.Helper()
	var c connect.Connection
	c = testkit.JSON[connect.Connection](w.t, w.call("GET", "/v1/connect/connections/"+conn.String(), nil, 200))
	// rebuild the provider from the sealed token the way the module does (white-box through the hub)
	var access string
	if err := w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT sealed_access FROM connect.credentials WHERE connection_id=$1`, conn).Scan(&access)
	}); err != nil {
		w.t.Fatal(err)
	}
	tok, err := w.env.Deps.Vault.OpenString(w.tid, "connect:"+conn.String()+":access", access)
	if err != nil {
		w.t.Fatal(err)
	}
	p, err := w.env.Deps.Integr.Commerce(c.Platform, commerce.Config{Grant: commerce.Grant{AccessToken: tok}})
	if err != nil {
		w.t.Fatal(err)
	}
	ctl, ok := commerce.AsSimControl(p)
	if !ok {
		w.t.Fatal("not simulated")
	}
	return ctl
}

func linkFor(t *testing.T, ls []connect.Link, pid uuid.UUID) connect.Link {
	t.Helper()
	for _, l := range ls {
		if l.ProductID != nil && *l.ProductID == pid {
			return l
		}
	}
	t.Fatalf("no link for %s in %+v", pid, ls)
	return connect.Link{}
}

// TestConnect is ADR-0025's confirmation scenario on the simulator: connect two channels, publish, import an order
// idempotently, push stock to both, pause on oversell, a payout reaching books, disconnect.
func TestConnect(t *testing.T) {
	w := newWorld(t)
	tee := w.product("OWL-TEE-M", 99000, 10)
	mug := w.product("OWL-MUG", 45000, 3)

	plats := testkit.JSON[struct {
		Data []connect.PlatformView `json:"data"`
		Mode string                 `json:"mode"`
	}](t, w.call("GET", "/v1/connect/platforms", nil, 200))
	if len(plats.Data) != 8 || plats.Mode != "simulator" {
		t.Fatalf("platforms %d %s", len(plats.Data), plats.Mode)
	}
	for _, p := range plats.Data {
		if !p.Available || !p.Enabled {
			t.Fatalf("%s not available in simulator mode", p.Platform)
		}
	}

	daraz := w.connectPlatform(commerce.PlatformDaraz)
	shop := w.connectPlatform(commerce.PlatformShopify)
	w.settle()
	// the seeded channel catalogs were pulled: nothing matches owletly's SKUs, so they wait unmatched
	if ls := w.links(daraz, "unmatched"); len(ls) == 0 {
		t.Fatal("catalog pull recorded no channel listings")
	}
	detail := testkit.JSON[connect.Connection](t, w.call("GET", "/v1/connect/connections/"+daraz.String(), nil, 200))
	if detail.Credentials == nil || !strings.HasPrefix(detail.Credentials.TokenHint, "••••") || detail.ClearingAccountCode == "" {
		t.Fatalf("detail %+v", detail)
	}
	if body := w.call("GET", "/v1/connect/connections/"+daraz.String(), nil, 200).Body.String(); strings.Contains(body, "simtok") || strings.Contains(body, "owv1.") {
		t.Fatal("a token or sealed value leaked into the API")
	}

	// publish both products to both channels: links + initial quantities
	for _, c := range []uuid.UUID{daraz, shop} {
		res := testkit.JSON[map[string]any](t, w.call("POST", "/v1/connect/connections/"+c.String()+"/publish", map[string]any{"product_ids": []uuid.UUID{tee, mug}}, 200))
		if res["published"] != float64(2) {
			t.Fatalf("publish %v", res)
		}
	}
	dz, sh := w.simCtl(daraz), w.simCtl(shop)
	dTee, sTee := linkFor(t, w.links(daraz, "linked"), tee), linkFor(t, w.links(shop, "linked"), tee)
	sMug := linkFor(t, w.links(shop, "linked"), mug)
	if n, _ := dz.ChannelAvailable(dTee.ExternalVariantID); n != 10 {
		t.Fatalf("daraz tee shows %d", n)
	}

	// a buyer orders 2 tees on Daraz → signed webhook → import → stock held → pushed to BOTH channels
	o := w.simulate(daraz, map[string]any{"action": "order", "order": map[string]any{"lines": []map[string]any{{"external_variant_id": dTee.ExternalVariantID, "quantity": 2}}}})
	ext := o["order"].(map[string]any)["external_id"].(string)
	w.settle()
	if a := w.available(tee); a != qty.Int(8) {
		t.Fatalf("available after import = %s, want 8", a)
	}
	w.advance(10 * time.Second) // past the inventory debounce
	if n, _ := sh.ChannelAvailable(sTee.ExternalVariantID); n != 8 {
		t.Fatalf("shopify tee shows %d after the Daraz order, want 8", n)
	}
	if n, _ := dz.ChannelAvailable(dTee.ExternalVariantID); n != 8 {
		t.Fatalf("daraz tee shows %d, want 8", n)
	}
	imported := testkit.JSON[struct {
		Data []connect.OrderLink `json:"data"`
	}](t, w.call("GET", "/v1/connect/orders?connection_id="+daraz.String(), nil, 200)).Data
	if len(imported) != 1 || imported[0].State != "imported" || imported[0].OrderID == nil || imported[0].ExternalOrderID != ext {
		t.Fatalf("order links %+v", imported)
	}
	orders := ports.MustGet[contracts.Orders](w.env.Deps.Ports)
	so, err := orders.GetOrder(w.ctx, w.tid, *imported[0].OrderID)
	if err != nil || so.Channel != contracts.ChannelMarketplace || so.Status != contracts.StatusReadyForDispatch || so.Source.Marketplace == nil {
		t.Fatalf("sales order %+v %v", so.Status, err)
	}

	// idempotent: a full resync and a webhook replay change nothing
	w.call("POST", "/v1/connect/connections/"+daraz.String()+"/sync", map[string]any{"streams": []string{"orders"}, "full": true}, 202)
	w.settle()
	var count int
	_ = w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT count(*) FROM sales.orders WHERE channel='marketplace'`).Scan(&count)
	})
	if count != 1 || w.available(tee) != qty.Int(8) {
		t.Fatalf("resync duplicated: %d orders, available %s", count, w.available(tee))
	}
	hooks := testkit.JSON[struct {
		Data []connect.WebhookRow `json:"data"`
	}](t, w.call("GET", "/v1/connect/connections/"+daraz.String()+"/webhooks", nil, 200)).Data
	if len(hooks) != 1 || hooks[0].Status != "processed" || hooks[0].BodyRetained {
		t.Fatalf("inbox %+v", hooks)
	}
	if _, err := w.env.Deps.Platform.Registry.Invoke(w.ctx, module.ActionCall{Key: connect.ActionReplayWebhook, TenantID: &w.tid,
		Input: []byte(`{"inbox_id":"` + hooks[0].ID.String() + `"}`), Actor: audit.System("test")}, nil); err != nil {
		t.Fatal(err)
	}
	w.settle()
	_ = w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT count(*) FROM sales.orders WHERE channel='marketplace'`).Scan(&count)
	})
	if count != 1 {
		t.Fatalf("replay duplicated: %d", count)
	}

	// oversell: 3 mugs in stock, Shopify sells 5 → recorded, alert, mug paused on EVERY channel (0 pushed)
	w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": []map[string]any{{"external_variant_id": sMug.ExternalVariantID, "quantity": 5}}}})
	w.settle()
	w.advance(10 * time.Second)
	alerts := testkit.JSON[struct {
		Data []connect.Alert `json:"data"`
	}](t, w.call("GET", "/v1/connect/alerts?status=open", nil, 200)).Data
	if len(alerts) != 1 || alerts[0].ProductID != mug || alerts[0].LinksPaused != 2 {
		t.Fatalf("alerts %+v", alerts)
	}
	dMug := linkFor(t, w.links(daraz, "linked"), mug)
	if n, _ := dz.ChannelAvailable(dMug.ExternalVariantID); n != 0 || !dMug.Paused {
		t.Fatalf("daraz mug shows %d paused=%v", n, dMug.Paused)
	}
	if n, _ := sh.ChannelAvailable(sMug.ExternalVariantID); n != 0 {
		t.Fatalf("shopify mug shows %d", n)
	}

	// the owner resumes the listing after restocking: the pushed quantity follows stock again
	w.call("PATCH", "/v1/connect/links/"+dMug.ID.String(), map[string]any{"paused": false, "buffer_qty": "1"}, 200)
	w.advance(10 * time.Second)
	if n, _ := dz.ChannelAvailable(dMug.ExternalVariantID); n != 2 { // 3 on hand − 0 reserved (oversold, no hold) − buffer 1
		t.Fatalf("daraz mug after resume = %d, want 2", n)
	}

	// money: Daraz delivers (collects COD) → payment recorded on the clearing account → payout posts to books
	w.simulate(daraz, map[string]any{"action": "status", "external_order_id": ext, "status": "delivered"})
	w.settle()
	so, _ = orders.GetOrder(w.ctx, w.tid, *imported[0].OrderID)
	if so.Status != contracts.StatusDelivered || so.Totals.Paid.Minor != so.Totals.Total.Minor {
		t.Fatalf("delivered order %s paid %d/%d", so.Status, so.Totals.Paid.Minor, so.Totals.Total.Minor)
	}
	w.simulate(daraz, map[string]any{"action": "payout"})
	w.settle()
	pos := testkit.JSON[struct {
		Data []connect.Payout `json:"data"`
	}](t, w.call("GET", "/v1/connect/payouts?connection_id="+daraz.String(), nil, 200)).Data
	if len(pos) != 1 || pos[0].PostingStatus != "posted" || pos[0].JournalEntryID == nil || pos[0].GrossMinor != so.Totals.Total.Minor {
		t.Fatalf("payouts %+v", pos)
	}
	led := ports.MustGet[contracts.Ledger](w.env.Deps.Ports)
	bal, err := led.BalanceOf(w.ctx, w.tid, detail.ClearingAccountCode, w.env.Clock.Now())
	if err != nil || bal.Balance.Minor != 0 {
		t.Fatalf("clearing balance %+v %v (collected then paid out → 0)", bal.Balance, err)
	}
	fees, _ := led.BalanceOf(w.ctx, w.tid, "6330", w.env.Clock.Now())
	if fees.Balance.Minor != pos[0].FeesMinor || fees.Balance.Minor == 0 {
		t.Fatalf("fees %d, payout fees %d", fees.Balance.Minor, pos[0].FeesMinor)
	}

	// health and runs for the console
	h := testkit.JSON[connect.Health](t, w.call("GET", "/v1/connect/connections/"+daraz.String()+"/health", nil, 200))
	if h.Runs24h == 0 || h.LastSuccessAt == nil {
		t.Fatalf("health %+v", h)
	}
	runs := testkit.JSON[struct {
		Data []connect.SyncRun `json:"data"`
	}](t, w.call("GET", "/v1/connect/connections/"+daraz.String()+"/runs?limit=5", nil, 200))
	if len(runs.Data) != 5 {
		t.Fatalf("runs %d", len(runs.Data))
	}

	// disconnect: credentials gone, orders and books stay, the channel no longer syncs
	dc := testkit.JSON[connect.Connection](t, w.call("DELETE", "/v1/connect/connections/"+daraz.String(), nil, 200))
	if dc.Status != connect.StatusDisconnected {
		t.Fatalf("disconnect %+v", dc.Status)
	}
	var creds int
	_ = w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT count(*) FROM connect.credentials WHERE connection_id=$1`, daraz).Scan(&creds)
	})
	if creds != 0 {
		t.Fatal("credentials survived the disconnect")
	}
	if _, err := orders.GetOrder(w.ctx, w.tid, *imported[0].OrderID); err != nil {
		t.Fatal("the imported order must stay")
	}
	if rec := w.env.Do(t, "POST", "/v1/connect/connections/"+daraz.String()+"/sync", w.owner, map[string]any{}); rec.Code != 409 {
		t.Fatalf("sync after disconnect = %d", rec.Code)
	}
}
