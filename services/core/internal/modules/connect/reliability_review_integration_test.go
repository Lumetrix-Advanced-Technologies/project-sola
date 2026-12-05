package connect_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// 2026-12-05 review (reliability and platform policies) regression tests.

func (w *world) privacyRequests(conn string) []connect.PrivacyRequest {
	w.t.Helper()
	return testkit.JSON[struct {
		Data []connect.PrivacyRequest `json:"data"`
	}](w.t, w.call("GET", "/v1/connect/privacy?connection_id="+conn, nil, 200)).Data
}

// Shopify sends shop/redact 48 hours after an uninstall, and owletly's own disconnect uninstalls the app: the
// compliance webhook reaches the disconnected connection and redacts every order of the shop, including the orders
// whose buyer is also the merchant's own customer (kept by the disconnect erasure). It was answered 200 "ignored".
func TestComplianceWebhooksReachDisconnectedConnections(t *testing.T) {
	w := newWorld(t)
	tee := w.product("CMP-TEE", 50000, 10)
	shop := w.connectPlatform(commerce.PlatformShopify)
	w.settle()
	l := linkFor(t, w.publishTo(shop, tee), tee)
	// the buyer is already the merchant's customer (a contact of their own): the disconnect erasure keeps them
	w.call("POST", "/v1/crm/contacts", map[string]any{"name": "Known Buyer", "phone": "+8801711000091"}, 201)
	ext := extID(t, w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1),
		"phone": "+8801711000091", "name": "Known Buyer"}}))
	w.settle()
	w.simulate(shop, map[string]any{"action": "status", "external_order_id": ext, "status": "delivered"})
	w.settle()
	oid := *w.orderLinks(shop)[ext].OrderID
	ctl := w.simCtl(shop) // the channel side keeps working after owletly lets go
	w.call("DELETE", "/v1/connect/connections/"+shop.String(), nil, 200)
	w.settle()
	if so := w.salesOrder(oid); so.Customer.Phone == "" {
		t.Fatal("setup: the disconnect erasure was expected to keep the order of a buyer with another source")
	}
	// 48 hours later: shop/redact for the uninstalled shop
	if err := ctl.SimulatePrivacy(w.ctx, commerce.TopicShopRedact, nil); err != nil {
		t.Fatal(err)
	}
	w.settle()
	var shopRedact *connect.PrivacyRequest
	for _, r := range w.privacyRequests(shop.String()) {
		if r.Kind == "shop_redact" {
			r := r
			shopRedact = &r
		}
	}
	if shopRedact == nil || shopRedact.Status != "completed" || shopRedact.OrdersRedacted < 1 {
		t.Fatalf("shop/redact after disconnect was not acted on: %+v", shopRedact)
	}
	if so := w.salesOrder(oid); so.Customer.Phone != "" || strings.Contains(so.Customer.Name, "Known Buyer") {
		t.Fatalf("the order snapshot kept the buyer's data: %+v", so.Customer)
	}
	// the merchant's own contact stays (it is theirs, not the channel's)
	if _, err := ports.MustGet[contracts.Contacts](w.env.Deps.Ports).FindByPhone(w.ctx, w.tid, "+8801711000091"); err != nil {
		t.Fatalf("the merchant's own contact was erased: %v", err)
	}
	// a delayed customers/redact is recorded too (never "ignored")
	if err := ctl.SimulatePrivacy(w.ctx, commerce.TopicCustomerRedact, []string{ext}); err != nil {
		t.Fatal(err)
	}
	w.settle()
	var n int
	if err := w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT count(*) FROM connect.privacy_requests WHERE connection_id=$1 AND kind='customer_redact'`, shop).Scan(&n)
	}); err != nil || n != 1 {
		t.Fatalf("customers/redact after disconnect: %d requests (%v)", n, err)
	}
}

// Whop (and Shopify's expiring offline tokens) rotate the refresh token on every use: jobs of one connection that
// find the token expiring at the same moment must not spend the same refresh token twice. They were not serialised,
// so every loser got invalid_grant and a healthy connection went to reconnect_required (2026-12-05 review). The
// simulator now rotates refresh tokens like Whop does.
func TestConcurrentTokenRefreshKeepsConnectionHealthy(t *testing.T) {
	mod := connect.New()
	w := newWorldWith(t, mod)
	conn := w.connectPlatform(commerce.PlatformWhop) // tokens expire after an hour
	w.settle()
	before := w.tokenHint(conn)
	w.env.Clock.Advance(55 * time.Minute) // inside the 10-minute refresh skew
	const n = 6
	var wg sync.WaitGroup
	errs := make([]error, n)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			errs[i] = connect.ProviderFor(w.ctx, mod, w.tid, conn)
		}(i)
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("caller %d: %v", i, err)
		}
	}
	c := w.conn(conn)
	if c.Status != connect.StatusActive || c.LastErrorCode != "" {
		t.Fatalf("a concurrent refresh marked the connection: %s %s", c.Status, c.LastErrorCode)
	}
	if w.tokenHint(conn) == before {
		t.Fatal("the token was not refreshed")
	}
	// the stored grant still works: a stale refresh token is refused by the channel (rotation is real) ...
	w.env.Clock.Advance(55 * time.Minute)
	if err := connect.ProviderFor(w.ctx, mod, w.tid, conn); err != nil {
		t.Fatalf("the next refresh: %v", err)
	}
	if c := w.conn(conn); c.Status != connect.StatusActive {
		t.Fatalf("after the next refresh %s", c.Status)
	}
}

// relogin signs the owner in again (sessions expire when a test moves the clock by days).
func (w *world) relogin() {
	w.t.Helper()
	rec := w.env.Do(w.t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": "owner@connect.test", "password": "long-enough-pass"})
	testkit.Status(w.t, rec, 200)
	w.owner = testkit.JSON[struct {
		AccessToken string `json:"access_token"`
	}](w.t, rec).AccessToken
}

// tick runs connect's periodic sweep once (the worker schedules it every 30 seconds) and settles.
func (w *world) tick() {
	w.t.Helper()
	if _, err := w.env.Deps.Jobs.Enqueue(w.ctx, jobs.Job{Kind: connect.JobTick}); err != nil {
		w.t.Fatal(err)
	}
	w.settle()
}

func (w *world) dispatch(oid uuid.UUID, tracking string) {
	w.t.Helper()
	w.call("POST", "/v1/sales/orders/"+oid.String()+"/transition", map[string]any{"to": "dispatched", "courier": "steadfast",
		"tracking_id": tracking}, 200)
	w.settle()
}

// The shipment owletly owes a channel is never lost: dispatched while the connection is paused it waits (with why),
// and goes out once the connection runs again; a channel outage longer than the push job's retries is caught up by
// the tick. The push was a one-shot job: skipped (paused, killed, platform off) or dead, and never sent again.
func TestFulfillmentPushIsCaughtUp(t *testing.T) {
	w := newWorld(t)
	tee := w.product("FUL-TEE", 50000, 10)
	shop := w.connectPlatform(commerce.PlatformShopify)
	w.settle()
	l := linkFor(t, w.publishTo(shop, tee), tee)
	order := func() (string, uuid.UUID) {
		ext := extID(t, w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1)}}))
		w.settle()
		return ext, *w.orderLinks(shop)[ext].OrderID
	}
	shipped := func(ext, tracking string) bool {
		o, err := w.simCtlProvider(shop).GetOrder(w.ctx, ext)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range o.Fulfillments {
			if f.TrackingNumber == tracking {
				return true
			}
		}
		return false
	}

	// 1. paused: kept due, with the reason; sent on resume
	ext, oid := order()
	w.call("POST", "/v1/connect/connections/"+shop.String()+"/pause", nil, 200)
	w.dispatch(oid, "SF-PAUSED-1")
	ol := w.orderLinks(shop)[ext]
	if ol.FulfillmentPushedAt != nil || ol.FulfillmentDueAt == nil || !strings.Contains(ol.FulfillmentError, "paused") {
		t.Fatalf("paused: %+v", ol)
	}
	w.call("POST", "/v1/connect/connections/"+shop.String()+"/resume", nil, 200)
	w.tick()
	if ol := w.orderLinks(shop)[ext]; ol.FulfillmentPushedAt == nil || ol.FulfillmentError != "" || !shipped(ext, "SF-PAUSED-1") {
		t.Fatalf("not sent after resume: %+v", ol)
	}

	// 2. a channel outage outlasting the push job: the job dies, the tick sends it later
	ext, oid = order()
	ctl := w.simCtl(shop)
	outage := fmt.Errorf("simulated outage: %w", ikit.ErrUnavailable)
	ctl.FailNext("create_fulfillment", outage)
	w.dispatch(oid, "SF-OUTAGE-2") // attempt 1
	for i := 0; i < 7; i++ {       // attempts 2..8 fail through the backoff: the job is dead
		ctl.FailNext("create_fulfillment", outage)
		w.advance(5 * time.Minute)
	}
	var dead int
	if err := w.env.DB.InPlatformReadTx(w.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT count(*) FROM platform.jobs WHERE kind=$1 AND status='dead'`, connect.JobPushFulfillment).Scan(&dead)
	}); err != nil || dead != 1 {
		t.Fatalf("the push job should be dead: %d (%v)", dead, err)
	}
	ol = w.orderLinks(shop)[ext]
	if ol.FulfillmentPushedAt != nil || ol.FulfillmentDueAt == nil || ol.FulfillmentError == "" {
		t.Fatalf("outage: %+v", ol)
	}
	w.env.Clock.Advance(15 * time.Minute) // past fulfillment_retry_at
	w.tick()
	if ol := w.orderLinks(shop)[ext]; ol.FulfillmentPushedAt == nil || !shipped(ext, "SF-OUTAGE-2") {
		t.Fatalf("not caught up after the outage: %+v", ol)
	}
}

// simCtlProvider is the simulated provider of a connection (its channel-side view: orders, fulfillments).
func (w *world) simCtlProvider(conn uuid.UUID) commerce.Provider {
	w.t.Helper()
	p, ok := w.simCtl(conn).(commerce.Provider)
	if !ok {
		w.t.Fatal("not a provider")
	}
	return p
}

// A confirmed supplier order whose connection is paused waits with its reason and is placed once the connection runs
// again (it stayed "confirmed" for good, with no error and no retry).
func TestSourcingPlacementIsCaughtUp(t *testing.T) {
	w := newWorld(t)
	ae := w.connectPlatform(commerce.PlatformAliExpress)
	w.settle()
	offers := testkit.JSON[struct {
		Data []commerce.SourcingOffer `json:"data"`
	}](t, w.call("GET", "/v1/connect/sourcing/offers?connection_id="+ae.String()+"&q=saree", nil, 200)).Data
	imp := testkit.JSON[struct {
		Product struct {
			ID uuid.UUID `json:"id"`
		} `json:"product"`
	}](t, w.call("POST", "/v1/connect/sourcing/import?connection_id="+ae.String(), map[string]any{"offer_id": offers[0].ExternalID, "sku": "AE-CATCH-1",
		"price_minor": 150000}, 201))
	w.receive(imp.Product.ID, 3)
	o, err := ports.MustGet[contracts.Orders](w.env.Deps.Ports).CreateOrder(w.ctx, w.tid, contracts.CreateOrderInput{Channel: contracts.ChannelManual,
		Customer: contracts.Customer{Name: "Buyer", Phone: "+8801711000066"}, ShippingAddress: contracts.Address{Line1: "House 1, Road 2", Area: "Dhanmondi",
			District: "Dhaka", Country: "BD"}, Lines: []contracts.OrderLineInput{{ProductID: imp.Product.ID, Qty: qty.Int(1)}}, Currency: "BDT", Submit: true})
	if err != nil {
		t.Fatal(err)
	}
	w.settle()
	drafts := testkit.JSON[struct {
		Data []connect.SourcingOrder `json:"data"`
	}](t, w.call("POST", "/v1/connect/sourcing/orders", map[string]any{"connection_id": ae, "order_id": o.ID}, 201)).Data
	w.call("POST", "/v1/connect/connections/"+ae.String()+"/pause", nil, 200)
	w.call("POST", "/v1/connect/sourcing/orders/"+drafts[0].ID.String()+"/confirm", nil, 200)
	w.settle()
	get := func() connect.SourcingOrder {
		return testkit.JSON[struct {
			Data []connect.SourcingOrder `json:"data"`
		}](t, w.call("GET", "/v1/connect/sourcing/orders?order_id="+o.ID.String(), nil, 200)).Data[0]
	}
	if p := get(); p.Status != "confirmed" || !strings.Contains(p.Error, "paused") {
		t.Fatalf("paused: %+v", p)
	}
	w.call("POST", "/v1/connect/connections/"+ae.String()+"/resume", nil, 200)
	w.tick()
	if p := get(); p.Status != "placed" || p.ExternalOrderID == "" || p.Error != "" {
		t.Fatalf("not placed after resume: %+v", p)
	}
}

// Amazon's Data Protection Policy keeps buyer data at most 30 days after an order is delivered or cancelled: the
// retention sweep removes it (order snapshot and the contact that came only from Amazon), for each order on its own
// clock. It was kept forever (2026-12-05 review).
func TestAmazonBuyerDataRetention(t *testing.T) {
	w := newWorld(t)
	tee := w.product("AMZ-RET", 50000, 10)
	amz := w.connectPlatform(commerce.PlatformAmazon)
	w.settle()
	l := linkFor(t, w.publishTo(amz, tee), tee)
	order := func(phone string) (string, uuid.UUID) {
		ext := extID(t, w.simulate(amz, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1),
			"phone": phone, "name": "Amazon Buyer " + phone[len(phone)-2:]}}))
		w.settle()
		w.simulate(amz, map[string]any{"action": "status", "external_order_id": ext, "status": "delivered"})
		w.settle()
		return ext, *w.orderLinks(amz)[ext].OrderID
	}
	oldExt, oldOrder := order("+8801711000081")
	if ol := w.orderLinks(amz)[oldExt]; ol.ClosedAt == nil {
		t.Fatalf("closed_at not recorded at delivery: %+v", ol)
	}
	w.env.Clock.Advance(20 * 24 * time.Hour)
	w.relogin()
	newExt, newOrder := order("+8801711000082")
	w.env.Clock.Advance(11 * 24 * time.Hour) // the first order closed 31 days ago, the second 11
	w.relogin()
	w.tick()
	if so := w.salesOrder(oldOrder); so.Customer.Phone != "" || strings.Contains(so.Customer.Name, "Amazon Buyer") {
		t.Fatalf("buyer data kept past the 30 days: %+v", so.Customer)
	}
	if ol := w.orderLinks(amz)[oldExt]; ol.PIIRedactedAt == nil {
		t.Fatalf("pii_redacted_at not set: %+v", ol)
	}
	if _, err := ports.MustGet[contracts.Contacts](w.env.Deps.Ports).FindByPhone(w.ctx, w.tid, "+8801711000081"); !apperrNotFound(err) {
		t.Fatalf("the Amazon-only contact was kept: %v", err)
	}
	if so := w.salesOrder(newOrder); so.Customer.Phone != "+8801711000082" {
		t.Fatalf("an order inside its 30 days was redacted: %+v", so.Customer)
	}
	if ol := w.orderLinks(amz)[newExt]; ol.PIIRedactedAt != nil {
		t.Fatal("pii_redacted_at set too early")
	}
	if so := w.salesOrder(oldOrder); so.Totals.Total.Minor == 0 {
		t.Fatal("the order itself must stay")
	}
}

// A ready-to-ship request the channel could not take yet is pending on the order link (not only in the browser): the
// 202 answer and every later read say so, with why, until the job gets it ready to ship.
func TestReadyToShipPendingIsServerSide(t *testing.T) {
	w := newWorld(t)
	tee := w.product("RTSQ-TEE", 50000, 10)
	daraz := w.connectPlatform(commerce.PlatformDaraz)
	w.settle()
	dl := linkFor(t, w.publishTo(daraz, tee), tee)
	ext := extID(t, w.simulate(daraz, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(dl.ExternalVariantID, 1)}}))
	w.settle()
	oid := *w.orderLinks(daraz)[ext].OrderID
	w.simCtl(daraz).FailNext("create_fulfillment", fmt.Errorf("simulated outage: %w", ikit.ErrUnavailable))
	queued := testkit.JSON[struct {
		Queued bool              `json:"queued"`
		Order  connect.OrderLink `json:"order"`
	}](t, w.call("POST", "/v1/connect/orders/"+oid.String()+"/ready-to-ship", nil, 202))
	if !queued.Queued || !queued.Order.RTSPending || queued.Order.RTSRequestedAt == nil || queued.Order.RTSError == "" {
		t.Fatalf("queued answer %+v", queued.Order)
	}
	if l := w.orderLinks(daraz)[ext]; !l.RTSPending || l.RTSAt != nil {
		t.Fatalf("pending not kept on the link %+v", l)
	}
	h := testkit.JSON[connect.Health](t, w.call("GET", "/v1/connect/connections/"+daraz.String()+"/health", nil, 200))
	if h.RTSPending != 1 {
		t.Fatalf("health rts_pending %d", h.RTSPending)
	}
	w.advance(2 * time.Minute)
	if l := w.orderLinks(daraz)[ext]; l.RTSPending || l.RTSAt == nil || l.RTSError != "" || l.ChannelTracking == "" {
		t.Fatalf("after the job %+v", l)
	}
}

// The owner's runs can be filtered by status, the health counts failed imports exactly (not the first page), and a
// webhook run that failed to import an order names it by number, id and order link (not the raw external id only).
func TestRunsFilterCountsAndWebhookRefs(t *testing.T) {
	w := newWorld(t)
	shop := w.connectPlatform(commerce.PlatformShopify)
	w.settle()
	// orders for listings owletly does not know: their imports fail (unlinked listing), through the webhook path
	for i := 0; i < 3; i++ {
		w.simulate(shop, map[string]any{"action": "order"})
	}
	w.settle()
	h := testkit.JSON[connect.Health](t, w.call("GET", "/v1/connect/connections/"+shop.String()+"/health", nil, 200))
	if h.FailedImports != 3 {
		t.Fatalf("failed imports %d, want 3", h.FailedImports)
	}
	runs := testkit.JSON[struct {
		Data []connect.SyncRun `json:"data"`
	}](t, w.call("GET", "/v1/connect/connections/"+shop.String()+"/runs?status=failed", nil, 200)).Data
	if len(runs) == 0 {
		t.Fatal("no failed runs")
	}
	links := map[string]bool{}
	for _, l := range w.orderLinks(shop) {
		links[l.ID.String()] = true
	}
	sawWebhook := false
	for _, r := range runs {
		if r.Status != "failed" {
			t.Fatalf("status filter returned a %s run", r.Status)
		}
		var d struct {
			ItemErrors []struct {
				Ref         string `json:"ref"`
				OrderLinkID string `json:"order_link_id"`
			} `json:"item_errors"`
		}
		_ = json.Unmarshal(r.Detail, &d)
		for _, e := range d.ItemErrors {
			if r.Trigger == connect.TriggerWebhook {
				sawWebhook = true
			}
			if !links[e.OrderLinkID] || !strings.Contains(e.Ref, "#") {
				t.Fatalf("run %s item error %+v: not named by number and order link", r.Kind, e)
			}
		}
	}
	if !sawWebhook {
		t.Fatal("no failed webhook run")
	}
	if rec := w.env.Do(t, "GET", "/v1/connect/connections/"+shop.String()+"/runs?status=bogus", w.owner, nil); rec.Code != 400 {
		t.Fatalf("invalid status filter = %d", rec.Code)
	}
}

// Ops sees a connection's failed imports (to dismiss them on the owner's request) and the connections of every
// workspace, disconnected ones included (ids and states, no names).
func TestOpsOrderLinksAndAllConnections(t *testing.T) {
	w := newWorld(t)
	shop := w.connectPlatform(commerce.PlatformShopify)
	gone := w.connectPlatform(commerce.PlatformWooCommerce)
	w.settle()
	w.simulate(shop, map[string]any{"action": "order"}) // an unlinked listing: the import fails
	w.settle()
	w.call("DELETE", "/v1/connect/connections/"+gone.String(), nil, 200)
	w.settle()
	ops := ports.MustGet[contracts.ConnectOps](w.env.Deps.Ports)
	raw, err := ops.OpsOrderLinks(w.ctx, w.tid, shop, contracts.ConnectOpsQuery{})
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Data []connect.OrderLink `json:"data"`
	}
	if err := json.Unmarshal(raw, &page); err != nil || len(page.Data) != 1 || page.Data[0].State != "failed" || page.Data[0].ImportError == "" {
		t.Fatalf("failed order links %s %v", raw, err)
	}
	if _, err := ops.OpsOrderLinks(w.ctx, w.tid, shop, contracts.ConnectOpsQuery{Status: "bogus"}); err == nil {
		t.Fatal("invalid state accepted")
	}
	raw, err = ops.OpsAllConnections(w.ctx, contracts.ConnectOpsQuery{Status: connect.StatusDisconnected})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), gone.String()) || strings.Contains(string(raw), shop.String()) || strings.Contains(string(raw), "Dhaka Threads") {
		t.Fatalf("all connections (disconnected) %s", raw)
	}
	raw, _ = ops.OpsAllConnections(w.ctx, contracts.ConnectOpsQuery{Kind: commerce.PlatformShopify})
	if !strings.Contains(string(raw), `"failed_imports":1`) {
		t.Fatalf("all connections (shopify) %s", raw)
	}
}

// A workspace layer still holding open_platform.mcp_ip_rate_per_minute (stored before it became platform-wide) is
// cleared with null: the null is not stored, so the workspace keeps the platform-wide value, and later writes of the
// layer pass.
func TestStaleGlobalOnlySettingClearedWithNull(t *testing.T) {
	w := newWorld(t)
	if _, err := w.env.DB.Pool().Exec(w.ctx, `INSERT INTO platform.module_settings (module_id, tenant_id, data)
		VALUES ('connect', $1, '{"open_platform":{"mcp_ip_rate_per_minute":5,"mcp_rate_per_minute":20}}')`, w.tid); err != nil {
		t.Fatal(err)
	}
	if _, err := w.env.Deps.Settings.Set(w.ctx, &w.tid, connect.ModuleID, map[string]any{"open_platform": map[string]any{
		"mcp_ip_rate_per_minute": 5, "mcp_rate_per_minute": 25}}, "test"); err == nil {
		t.Fatal("a write keeping the stale workspace value was accepted")
	}
	if _, err := w.env.Deps.Settings.Set(w.ctx, &w.tid, connect.ModuleID, map[string]any{"open_platform": map[string]any{
		"mcp_ip_rate_per_minute": nil, "mcp_rate_per_minute": 25}}, "test"); err != nil {
		t.Fatalf("null did not clear the stale value: %v", err)
	}
	layer, _ := w.env.Deps.Settings.Get(w.ctx, &w.tid, connect.ModuleID)
	if _, kept := layer["open_platform"].(map[string]any)["mcp_ip_rate_per_minute"]; kept {
		t.Fatalf("the null was stored: %v", layer)
	}
	eff, _ := w.env.Deps.Settings.Effective(w.ctx, w.tid, connect.ModuleID)
	if op := eff["open_platform"].(map[string]any); op["mcp_ip_rate_per_minute"] == nil || op["mcp_rate_per_minute"] != 25.0 {
		t.Fatalf("effective after clearing %v", op)
	}
}
