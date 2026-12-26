package connect_test

// Run 2 (2026-12-04), continued from connect_run2_integration_test.go: API keys, webhook registration, ready to ship,
// sourcing orders, privacy requests, the clearing view, channel listings, app extras, isolation and authorisation.

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/vault"
)

// A single business connects Whop with a pasted account API key: checked against the platform, sealed, never shown.
func TestConnectAPIKeyPaste(t *testing.T) {
	w := newWorld(t)
	sim := w.env.Deps.Integr.CommerceSimulator()
	key, acct, err := sim.APIKey("whop", "Key Biz", "BDT")
	if err != nil {
		t.Fatal(err)
	}
	rec := w.call("POST", "/v1/connect/connections/api-key", map[string]any{"platform": "whop", "api_key": key, "account_id": acct, "display_name": "Whop (key)"}, 201)
	if strings.Contains(rec.Body.String(), key) {
		t.Fatal("the API key was returned")
	}
	c := testkit.JSON[connect.Connection](t, rec)
	if c.CredentialKind != "api_key" || c.ExternalAccountID != acct || c.Credentials == nil || c.Credentials.TokenHint != vault.Hint(key) ||
		c.Credentials.Refreshable || c.Status != connect.StatusActive {
		t.Fatalf("api key connection %+v %+v", c, c.Credentials)
	}
	var sealed string
	_ = w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT sealed_access FROM connect.credentials WHERE connection_id=$1`, c.ID).Scan(&sealed)
	})
	if !strings.HasPrefix(sealed, "owv1.") || strings.Contains(sealed, key) {
		t.Fatal("the key is not sealed")
	}
	for _, tc := range []struct {
		body map[string]any
		code string
	}{
		{map[string]any{"platform": "whop", "api_key": key, "account_id": acct}, "account_already_connected"},
		{map[string]any{"platform": "daraz", "api_key": key, "account_id": "x"}, "api_key_not_supported"},
		{map[string]any{"platform": "whop", "api_key": strings.Repeat("k", 24), "account_id": "biz_x"}, "api_key_invalid"},
	} {
		if rec := w.env.Do(t, "POST", "/v1/connect/connections/api-key", w.owner, tc.body); testkit.ProblemCode(rec) != tc.code {
			t.Errorf("%v → %d %s", tc.body["platform"], rec.Code, rec.Body.String())
		}
	}
	other, otherAcct, _ := sim.APIKey("whop", "Other", "BDT")
	if rec := w.env.Do(t, "POST", "/v1/connect/connections/api-key", w.owner, map[string]any{"platform": "whop", "api_key": other, "account_id": acct}); testkit.ProblemCode(rec) != "api_key_account_mismatch" {
		t.Fatalf("mismatch %d %s (%s)", rec.Code, rec.Body.String(), otherAcct)
	}
}

// Platforms register webhooks on connect, and again when the public origin changes (the tick).
func TestConnectWebhookRegistration(t *testing.T) {
	w := newWorld(t)
	woo := w.connectPlatform(commerce.PlatformWooCommerce)
	w.settle()
	ctl := w.simCtl(woo)
	if u, calls := ctl.WebhookTarget(); u != "http://localhost:5173/hooks/connect/simulator" || calls != 1 {
		t.Fatalf("registered %s (%d)", u, calls)
	}
	if c := w.conn(woo); c.WebhooksURL != "http://localhost:5173/hooks/connect/simulator" || c.WebhooksAt == nil {
		t.Fatalf("connection %s", c.WebhooksURL)
	}
	if _, err := w.env.Deps.Settings.Set(w.ctx, nil, connect.ModuleID, map[string]any{"callback_base_url": "https://app.owletly.test"}, "test"); err != nil {
		t.Fatal(err)
	}
	w.env.Clock.Advance(11 * time.Minute)
	if _, err := w.env.Deps.Jobs.Enqueue(w.ctx, jobs.Job{Kind: connect.JobTick}); err != nil {
		t.Fatal(err)
	}
	w.settle()
	if u, calls := ctl.WebhookTarget(); u != "https://app.owletly.test/hooks/connect/simulator" || calls != 2 {
		t.Fatalf("re-registered %s (%d)", u, calls)
	}
	res, err := w.env.Deps.Platform.Registry.Invoke(w.ctx, module.ActionCall{Key: connect.ActionEnsureWebhooks, TenantID: &w.tid,
		Input: []byte(`{"connection_id":"` + woo.String() + `"}`), Actor: audit.System("test")}, nil)
	if err != nil || res.(map[string]any)["webhooks_url"] != "https://app.owletly.test/hooks/connect/simulator" {
		t.Fatalf("ensure action %v %v", res, err)
	}
	if _, calls := ctl.WebhookTarget(); calls != 2 {
		t.Fatal("registration must be idempotent")
	}
}

// The owner marks a channel-fulfilled Daraz order packed: connect asks Daraz to pack + ready-to-ship and keeps the
// carrier, tracking and label reference Daraz allocated.
func TestConnectReadyToShip(t *testing.T) {
	w := newWorld(t)
	tee := w.product("RTS-TEE", 50000, 10)
	daraz := w.connectPlatform(commerce.PlatformDaraz)
	shop := w.connectPlatform(commerce.PlatformShopify)
	w.settle()
	dl := linkFor(t, w.publishTo(daraz, tee), tee)
	sl := linkFor(t, w.publishTo(shop, tee), tee)
	dext := extID(t, w.simulate(daraz, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(dl.ExternalVariantID, 1)}}))
	sext := extID(t, w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(sl.ExternalVariantID, 1)}}))
	w.settle()
	dlink := w.orderLinks(daraz)[dext]
	if !dlink.FulfilledByChannel || dlink.OrderID == nil {
		t.Fatalf("daraz order %+v", dlink)
	}
	got := testkit.JSON[connect.OrderLink](t, w.call("POST", "/v1/connect/orders/"+dlink.OrderID.String()+"/ready-to-ship", nil, 200))
	if got.ChannelTracking == "" || got.ChannelLabelRef == "" || got.ChannelCarrier == "" || got.RTSAt == nil {
		t.Fatalf("ready to ship %+v", got)
	}
	if so := w.salesOrder(*dlink.OrderID); so.TrackingID != got.ChannelTracking {
		t.Fatalf("tracking not attached to the order %+v", so.TrackingID)
	}
	again := testkit.JSON[connect.OrderLink](t, w.call("POST", "/v1/connect/orders/"+dlink.OrderID.String()+"/ready-to-ship", nil, 200))
	if again.ChannelTracking != got.ChannelTracking {
		t.Fatal("ready to ship must be idempotent")
	}
	slink := w.orderLinks(shop)[sext]
	if rec := w.env.Do(t, "POST", "/v1/connect/orders/"+slink.OrderID.String()+"/ready-to-ship", w.owner, nil); testkit.ProblemCode(rec) != "not_channel_fulfilled" {
		t.Fatalf("merchant-shipped order = %d %s", rec.Code, rec.Body.String())
	}
	if rec := w.env.Do(t, "POST", "/v1/connect/orders/"+uuid.NewString()+"/ready-to-ship", w.owner, nil); rec.Code != 404 {
		t.Fatalf("unknown order = %d", rec.Code)
	}
	w.simulate(daraz, map[string]any{"action": "status", "external_order_id": dext, "status": "shipped"})
	w.settle()
	if so := w.salesOrder(*dlink.OrderID); so.Status != contracts.StatusDispatched {
		t.Fatalf("daraz shipped it: %s", so.Status)
	}
}

// A supplier order is drafted from an owletly order's sourced products, placed only after the owner confirms, and
// its tracking comes back onto the owletly order. owletly never pays the supplier.
func TestConnectSourcingOrders(t *testing.T) {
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
	}](t, w.call("POST", "/v1/connect/sourcing/import?connection_id="+ae.String(), map[string]any{"offer_id": offers[0].ExternalID, "sku": "AE-SAREE-1",
		"price_minor": 150000}, 201))
	pid := imp.Product.ID
	w.receive(pid, 3)
	o, err := ports.MustGet[contracts.Orders](w.env.Deps.Ports).CreateOrder(w.ctx, w.tid, contracts.CreateOrderInput{Channel: contracts.ChannelManual,
		Customer: contracts.Customer{Name: "Buyer", Phone: "+8801711000055"}, ShippingAddress: contracts.Address{Line1: "House 1, Road 2", Area: "Dhanmondi",
			District: "Dhaka", Country: "BD"}, Lines: []contracts.OrderLineInput{{ProductID: pid, Qty: qty.Int(1)}}, Currency: "BDT", Submit: true})
	if err != nil {
		t.Fatal(err)
	}
	w.settle()
	drafts := testkit.JSON[struct {
		Data []connect.SourcingOrder `json:"data"`
	}](t, w.call("POST", "/v1/connect/sourcing/orders", map[string]any{"connection_id": ae, "order_id": o.ID}, 201)).Data
	if len(drafts) != 1 || drafts[0].Status != "draft" || drafts[0].OfferID != offers[0].ExternalID || drafts[0].Quantity != 1 {
		t.Fatalf("drafts %+v", drafts)
	}
	w.settle()
	if again := testkit.JSON[struct {
		Data []connect.SourcingOrder `json:"data"`
	}](t, w.call("POST", "/v1/connect/sourcing/orders", map[string]any{"connection_id": ae, "order_id": o.ID}, 201)).Data; len(again) != 1 {
		t.Fatalf("a second draft for the same offer %+v", again)
	}
	if got := drafts[0]; got.ExternalOrderID != "" {
		t.Fatal("nothing is placed before the owner confirms")
	}
	c := testkit.JSON[connect.SourcingOrder](t, w.call("POST", "/v1/connect/sourcing/orders/"+drafts[0].ID.String()+"/confirm", nil, 200))
	if c.Status != "confirmed" || c.ConfirmedBy == "" {
		t.Fatalf("confirmed %+v", c)
	}
	w.settle()
	list := func() connect.SourcingOrder {
		return testkit.JSON[struct {
			Data []connect.SourcingOrder `json:"data"`
		}](t, w.call("GET", "/v1/connect/sourcing/orders?order_id="+o.ID.String(), nil, 200)).Data[0]
	}
	if p := list(); p.Status != "placed" || p.ExternalOrderID == "" || p.SupplierTotalMinor == nil {
		t.Fatalf("placed %+v", p)
	}
	if rec := w.env.Do(t, "POST", "/v1/connect/sourcing/orders/"+drafts[0].ID.String()+"/cancel", w.owner, nil); rec.Code != 409 {
		t.Fatalf("cancel after placing = %d", rec.Code)
	}
	w.advance(31 * time.Minute)
	p := list()
	if p.Status != "shipped" || p.TrackingNumber == "" || !p.TrackingAttached {
		t.Fatalf("tracking %+v", p)
	}
	if so := w.salesOrder(o.ID); so.TrackingID != p.TrackingNumber {
		t.Fatalf("tracking not on the owletly order: %q", so.TrackingID)
	}
}

// Shopify privacy webhooks are acted on (ids only), the data request has an export package for the owner, and a
// disconnect erases the buyers that came only from that channel.
func TestConnectPrivacyRequests(t *testing.T) {
	w := newWorld(t)
	tee := w.product("PRIV-TEE", 50000, 20)
	shop := w.connectPlatform(commerce.PlatformShopify)
	w.settle()
	l := linkFor(t, w.publishTo(shop, tee), tee)
	redact := extID(t, w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1),
		"phone": "+8801711000077", "name": "Redact Me"}}))
	w.settle()
	// delivered: nothing in flight keeps the customer's data for the courier (sales erases in-flight orders at the end)
	w.simulate(shop, map[string]any{"action": "status", "external_order_id": redact, "status": "delivered"})
	export := extID(t, w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1),
		"phone": "+8801711000078", "name": "Data Request"}}))
	w.settle()
	ctl := w.simCtl(shop)
	if err := ctl.SimulatePrivacy(w.ctx, commerce.TopicCustomerRedact, []string{redact}); err != nil {
		t.Fatal(err)
	}
	w.settle()
	reqs := func() []connect.PrivacyRequest {
		return testkit.JSON[struct {
			Data []connect.PrivacyRequest `json:"data"`
		}](t, w.call("GET", "/v1/connect/privacy?connection_id="+shop.String(), nil, 200)).Data
	}
	rs := reqs()
	if len(rs) != 1 || rs[0].Kind != "customer_redact" || rs[0].Status != "completed" || rs[0].OrdersRedacted != 1 || rs[0].ContactsErased != 1 ||
		rs[0].CompletedAt == nil {
		t.Fatalf("redact %+v", rs)
	}
	if so := w.salesOrder(*w.orderLinks(shop)[redact].OrderID); so.Customer.Phone != "" || so.Customer.Name == "Redact Me" {
		t.Fatalf("customer data kept %+v", so.Customer)
	}
	if _, err := ports.MustGet[contracts.Contacts](w.env.Deps.Ports).FindByPhone(w.ctx, w.tid, "+8801711000077"); !apperrNotFound(err) {
		t.Fatalf("contact not erased: %v", err)
	}
	// the request body (with the customer's contact details) is gone once processed
	var bodies int
	_ = w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT count(*) FROM connect.webhook_inbox WHERE body IS NOT NULL AND topic LIKE 'customer.%'`).Scan(&bodies)
	})
	if bodies != 0 {
		t.Fatalf("%d privacy bodies kept", bodies)
	}

	if err := ctl.SimulatePrivacy(w.ctx, commerce.TopicCustomerDataRequest, []string{export}); err != nil {
		t.Fatal(err)
	}
	w.settle()
	var dr connect.PrivacyRequest
	for _, r := range reqs() {
		if r.Kind == "customer_data_request" {
			dr = r
		}
	}
	if dr.Status != "export_ready" || dr.OrdersFound != 1 {
		t.Fatalf("data request %+v", dr)
	}
	pkg := testkit.JSON[connect.PrivacyExport](t, w.call("GET", "/v1/connect/privacy/"+dr.ID.String()+"/export", nil, 200))
	if len(pkg.Orders) != 1 || pkg.Orders[0].Customer.Phone != "+8801711000078" || pkg.Request.Status != "completed" {
		t.Fatalf("export %+v", pkg)
	}

	// disconnect: the buyers that came only from this channel are erased (orders and books stay)
	woo := w.connectPlatform(commerce.PlatformWooCommerce)
	w.settle()
	wl := linkFor(t, w.publishTo(woo, tee), tee)
	wext := extID(t, w.simulate(woo, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(wl.ExternalVariantID, 1),
		"phone": "+8801711000079", "name": "Only On Woo"}}))
	w.settle()
	wo := w.orderLinks(woo)[wext]
	w.call("DELETE", "/v1/connect/connections/"+woo.String(), nil, 200)
	w.settle()
	var dis connect.PrivacyRequest
	for _, r := range testkit.JSON[struct {
		Data []connect.PrivacyRequest `json:"data"`
	}](t, w.call("GET", "/v1/connect/privacy?connection_id="+woo.String(), nil, 200)).Data {
		dis = r
	}
	if dis.Kind != "disconnect_erasure" || dis.Status != "completed" || dis.ContactsErased != 1 {
		t.Fatalf("disconnect erasure %+v", dis)
	}
	if _, err := ports.MustGet[contracts.Contacts](w.env.Deps.Ports).FindByPhone(w.ctx, w.tid, "+8801711000079"); !apperrNotFound(err) {
		t.Fatalf("channel-only contact kept: %v", err)
	}
	if so := w.salesOrder(*wo.OrderID); so.ID != *wo.OrderID || so.Totals.Total.Minor == 0 {
		t.Fatal("the order itself must stay")
	}
}

func apperrNotFound(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "not found") || strings.Contains(strings.ToLower(err.Error()), "not_found"))
}

// What a channel or its payment gateway still owes is visible per connection, aged, and can be settled by hand.
func TestConnectClearingView(t *testing.T) {
	w := newWorld(t)
	tee := w.product("CLR-TEE", 50000, 20)
	shop := w.connectPlatform(commerce.PlatformShopify)
	w.settle()
	l := linkFor(t, w.publishTo(shop, tee), tee)
	o1 := extID(t, w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1), "payment_method": "bkash"}}))
	_ = extID(t, w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1), "payment_method": "bkash"}}))
	w.settle()
	view := func() connect.ClearingView {
		vs := testkit.JSON[struct {
			Data []connect.ClearingView `json:"data"`
		}](t, w.call("GET", "/v1/connect/clearing?connection_id="+shop.String(), nil, 200)).Data
		if len(vs) != 1 {
			t.Fatalf("views %+v", vs)
		}
		return vs[0]
	}
	v := view()
	if v.BalanceMinor != 112000 || v.OutstandingMinor != 112000 || v.Buckets["0_7"] != 112000 || v.ByMethod["bkash"] != 112000 || len(v.Orders) != 2 || !v.BooksAvailable {
		t.Fatalf("clearing %+v", v)
	}
	// ten days later (the session token would expire on a moved clock: age the orders instead)
	if err := w.env.DB.InTenantTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		_, err := tx.Exec(w.ctx, `UPDATE connect.order_links SET collected_at = collected_at - interval '10 days' WHERE connection_id=$1`, shop)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if v = view(); v.Buckets["8_14"] != 112000 || v.OldestDays < 10 {
		t.Fatalf("aged %+v", v.Buckets)
	}
	res := testkit.JSON[connect.SettleResult](t, w.call("POST", "/v1/connect/connections/"+shop.String()+"/clearing/settle",
		map[string]any{"external_order_ids": []string{o1}, "fees_minor": 1000, "reference": "SSL-123"}, 200))
	if res.Settled != 1 || res.AmountMinor != 56000 || res.JournalEntryID == nil {
		t.Fatalf("settle %+v", res)
	}
	if v = view(); v.BalanceMinor != 56000 || len(v.Orders) != 1 {
		t.Fatalf("after settle %+v", v)
	}
	if rec := w.env.Do(t, "POST", "/v1/connect/connections/"+shop.String()+"/clearing/settle", w.owner,
		map[string]any{"external_order_ids": []string{o1}, "reference": "SSL-123"}); testkit.ProblemCode(rec) != "nothing_to_settle" {
		t.Fatalf("settling twice = %d", rec.Code)
	}
	if all := testkit.JSON[struct {
		Data []connect.ClearingView `json:"data"`
	}](t, w.call("GET", "/v1/connect/clearing", nil, 200)).Data; len(all) != 1 {
		t.Fatalf("all connections %+v", all)
	}
	_ = money.Zero
}

// Per-channel listing data reaches publish; a catalog channel without a landing link reports its disapproval on the
// link and through the Connect port.
func TestConnectChannelListingsAndIssues(t *testing.T) {
	w := newWorld(t)
	tee := w.product("GMC-TEE", 50000, 5)
	gmc := w.connectPlatform(commerce.PlatformGoogleMerchant)
	w.settle()
	cl := testkit.JSON[connect.ChannelListing](t, w.call("PUT", "/v1/connect/connections/"+gmc.String()+"/listings/"+tee.String(),
		map[string]any{"category": "Apparel & Accessories > Clothing", "attributes": map[string]any{"brand": "Dhaka Threads", "condition": "NEW"}}, 200))
	if cl.Category != "Apparel & Accessories > Clothing" || cl.Attributes["brand"] != "Dhaka Threads" {
		t.Fatalf("channel listing %+v", cl)
	}
	if rec := w.env.Do(t, "PUT", "/v1/connect/connections/"+gmc.String()+"/listings/"+tee.String(), w.owner,
		map[string]any{"attributes": map[string]any{"bad key!": "x"}}); rec.Code != 400 {
		t.Fatalf("invalid attribute = %d", rec.Code)
	}
	l := linkFor(t, w.publishTo(gmc, tee), tee)
	// checkout is not installed here: no landing link, Google disapproves the product
	if len(l.Issues) != 1 || l.Issues[0].Severity != commerce.IssueDisapproved || l.Issues[0].Attribute != "link" || l.IssuesAt == nil {
		t.Fatalf("issues %+v", l.Issues)
	}
	cm, _ := w.env.Deps.Platform.Registry.Get(connect.ModuleID)
	where, _ := connect.ListingsForProduct(w.ctx, cm, w.tid, tee)
	if len(where) != 1 || !where[0].Disapproved {
		t.Fatalf("port %+v", where)
	}
	got := testkit.JSON[connect.ChannelListing](t, w.call("GET", "/v1/connect/connections/"+gmc.String()+"/listings/"+tee.String(), nil, 200))
	if got.UpdatedAt == nil {
		t.Fatal("stored listing data")
	}
	b, _ := json.Marshal(l)
	if !strings.Contains(string(b), `"issues"`) {
		t.Fatal("issues must be in the API")
	}
}

// App extras (public platform settings of Owletly's app: Amazon version / pii_role) merge into the stored ones, "" removes
// one, and nothing secret can be given: the action has no credential field (D-1676).
func TestConnectAppExtras(t *testing.T) {
	w := newWorld(t)
	res, err := w.env.Deps.Platform.Registry.Invoke(w.ctx, module.ActionCall{Key: connect.ActionSetAppExtras, Confirm: true,
		Input: []byte(`{"platform":"amazon","extra":{"version":"beta","pii_role":"false"}}`), Actor: audit.System("test")}, w.env.Deps.Audit)
	if err != nil {
		t.Fatal(err)
	}
	m := res.(map[string]any)
	if b, _ := json.Marshal(m["extra"]); !strings.Contains(string(b), `"version":"beta"`) || !strings.Contains(string(b), `"pii_role":"false"`) {
		t.Fatalf("result %v", m)
	}
	var extra string
	_ = w.env.DB.InPlatformReadTx(w.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT extra::text FROM connect.app_credentials WHERE platform='amazon'`).Scan(&extra)
	})
	if !strings.Contains(extra, "beta") || !strings.Contains(extra, "pii_role") {
		t.Fatalf("stored %s", extra)
	}
	// a later call without extras keeps them; "" removes one
	if _, err := w.env.Deps.Platform.Registry.Invoke(w.ctx, module.ActionCall{Key: connect.ActionSetAppExtras, Confirm: true,
		Input: []byte(`{"platform":"amazon","extra":{"pii_role":""}}`), Actor: audit.System("test")}, nil); err != nil {
		t.Fatal(err)
	}
	_ = w.env.DB.InPlatformReadTx(w.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT extra::text FROM connect.app_credentials WHERE platform='amazon'`).Scan(&extra)
	})
	if strings.Contains(extra, "pii_role") || !strings.Contains(extra, "beta") {
		t.Fatalf("merged %s", extra)
	}
	for _, in := range []string{`{"platform":"amazon","client_id":"x","extra_secret_env":{"k":"HOME"}}`, `{"platform":"amazon","client_secret_env":"OWLETLY_CONNECT_AMZ_SECRET"}`} {
		if _, err := w.env.Deps.Platform.Registry.Invoke(w.ctx, module.ActionCall{Key: connect.ActionSetAppExtras, Confirm: true,
			Input: []byte(in), Actor: audit.System("test")}, nil); err == nil || apperr.From(err).Code != "validation_failed" {
			t.Fatalf("%s accepted: %v", in, err)
		}
	}
}

// The new tenant tables have FORCED RLS and another tenant sees none of their rows.
func TestConnectRun2RLSIsolation(t *testing.T) {
	w := newWorld(t)
	conn := w.connectPlatform(commerce.PlatformShopify)
	w.settle()
	now := w.env.Clock.Now()
	if err := w.env.DB.InTenantTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		pid, oid := uuid.New(), uuid.New()
		if _, err := tx.Exec(w.ctx, `INSERT INTO connect.payouts (id, tenant_id, connection_id, external_payout_id, status, currency, gross_minor,
			fees_minor, shipping_minor, refunds_minor, net_minor, posting_status, created_at, updated_at) VALUES ($1,$2,$3,'p','paid','BDT',1,0,0,0,1,'pending',$4,$4)`,
			pid, w.tid, conn, now); err != nil {
			return err
		}
		if _, err := tx.Exec(w.ctx, `INSERT INTO connect.payout_lines (id, tenant_id, payout_id, connection_id, line_no, type, amount_minor, created_at)
			VALUES ($1,$2,$3,$4,1,'sale',1,$5)`, uuid.New(), w.tid, pid, conn, now); err != nil {
			return err
		}
		if _, err := tx.Exec(w.ctx, `INSERT INTO connect.channel_listings (id, tenant_id, connection_id, product_id, created_at, updated_at)
			VALUES ($1,$2,$3,$4,$5,$5)`, uuid.New(), w.tid, conn, uuid.New(), now); err != nil {
			return err
		}
		if _, err := tx.Exec(w.ctx, `INSERT INTO connect.privacy_requests (id, tenant_id, connection_id, kind, status, due_at, created_at, updated_at)
			VALUES ($1,$2,$3,'shop_redact','received',$4,$4,$4)`, uuid.New(), w.tid, conn, now); err != nil {
			return err
		}
		_, err := tx.Exec(w.ctx, `INSERT INTO connect.sourcing_orders (id, tenant_id, connection_id, order_id, offer_id, quantity, status, created_at, updated_at)
			VALUES ($1,$2,$3,$4,'ae1',1,'draft',$5,$5)`, uuid.New(), w.tid, conn, oid, now)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	tables := []string{"payout_lines", "channel_listings", "privacy_requests", "sourcing_orders"}
	if err := w.env.DB.InPlatformReadTx(w.ctx, func(tx pgx.Tx) error {
		for _, tbl := range tables {
			var forced, enabled bool
			if err := tx.QueryRow(w.ctx, `SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE oid = ('connect.'||$1)::regclass`, tbl).Scan(&enabled, &forced); err != nil {
				return err
			}
			if !enabled || !forced {
				t.Errorf("connect.%s: RLS enabled=%v forced=%v", tbl, enabled, forced)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	other := testkit.NewTenant(t, w.env.DB)
	_ = w.env.DB.InTenantReadTx(w.ctx, other, func(tx pgx.Tx) error {
		for _, tbl := range tables {
			var n int
			if err := tx.QueryRow(w.ctx, `SELECT count(*) FROM connect.`+tbl).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != 0 {
				t.Errorf("tenant B sees %d rows of connect.%s", n, tbl)
			}
		}
		return nil
	})
	if err := w.env.DB.InTenantTx(w.ctx, other, func(tx pgx.Tx) error {
		_, err := tx.Exec(w.ctx, `INSERT INTO connect.channel_listings (id, tenant_id, connection_id, product_id, created_at, updated_at)
			VALUES ($1,$2,$3,$4,now(),now())`, uuid.New(), w.tid, conn, uuid.New())
		return err
	}); err == nil {
		t.Fatal("tenant B wrote a row for tenant A")
	}
}

// Every new route: managers only for writes and the privacy export; every role reads.
func TestConnectRun2Authz(t *testing.T) {
	env := testkit.New(t, connect.New())
	viewer, sales := env.Token(t, "viewer"), env.Token(t, "sales")
	id := uuid.NewString()
	manage := []struct{ method, path string }{
		{"POST", "/v1/connect/connections/api-key"},
		{"PUT", "/v1/connect/connections/" + id + "/listings/" + id},
		{"POST", "/v1/connect/connections/" + id + "/clearing/settle"},
		{"POST", "/v1/connect/orders/" + id + "/ready-to-ship"},
		{"GET", "/v1/connect/privacy"},
		{"GET", "/v1/connect/privacy/" + id + "/export"},
		{"POST", "/v1/connect/sourcing/orders"},
		{"POST", "/v1/connect/sourcing/orders/" + id + "/confirm"},
		{"POST", "/v1/connect/sourcing/orders/" + id + "/cancel"},
	}
	for _, tok := range []string{viewer, sales} {
		for _, r := range manage {
			if rec := env.Do(t, r.method, r.path, tok, map[string]any{}); rec.Code != 403 {
				t.Errorf("%s %s = %d", r.method, r.path, rec.Code)
			}
		}
	}
	for _, path := range []string{"/v1/connect/clearing", "/v1/connect/sourcing/orders", "/v1/connect/payouts/" + id,
		"/v1/connect/connections/" + id + "/listings/" + id} {
		if rec := env.Do(t, "GET", path, viewer, nil); rec.Code == 403 || rec.Code == 401 {
			t.Errorf("viewer GET %s = %d", path, rec.Code)
		}
	}
	for _, r := range manage {
		if rec := env.Do(t, r.method, r.path, "", nil); rec.Code != 401 {
			t.Errorf("anonymous %s %s = %d", r.method, r.path, rec.Code)
		}
	}
}
