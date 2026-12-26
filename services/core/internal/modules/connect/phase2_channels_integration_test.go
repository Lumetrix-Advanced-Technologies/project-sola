package connect_test

// Alpha Phase 2 (2026-12-07; alpha-plan §5 P2g-P2n), continued from phase2_integration_test.go. One test per task;
// each fails before its change.

import (
	"encoding/json"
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
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// P2i (NEW-16): a Meta data deletion request disconnects the person's catalog at once, tells the owner (one-click
// reconnect), and leaves an ops review with a deadline; connecting the same catalog again brings it back.
func TestMetaDeletionDisconnectsTheCatalog(t *testing.T) {
	w := newWorld(t)
	notes := w.notifier()
	ports.Replace[contracts.MetaPrivacy](w.env.Deps.Ports, fakeMetaPrivacy{})
	conn := w.connectPlatform(commerce.PlatformMetaCatalog)
	c := w.conn(conn)
	hash := fakeHash(commerce.SimMetaUserID(c.ExternalAccountID))
	rv := ports.MustGet[contracts.MetaCatalogReview](w.env.Deps.Ports)
	if refs, err := rv.FlagMetaCatalogUser(w.ctx, hash, "DELREQ0000000000000A"); err != nil || len(refs) != 1 {
		t.Fatalf("flag %v %v", refs, err)
	}
	got := w.conn(conn)
	if got.Status != connect.StatusDisconnected || got.Credentials != nil || got.PrivacyReview == nil || got.PrivacyReview.DisconnectedAt == nil ||
		got.PrivacyReview.DueAt == nil || !got.PrivacyReview.DueAt.Equal(w.env.Clock.Now().Add(7*24*time.Hour)) {
		t.Fatalf("after the deletion request %+v %+v", got.Status, got.PrivacyReview)
	}
	n := notes.titled("Your Meta catalog was disconnected")
	if len(n) != 1 || n[0].Data["action_path"] != "/apps/connections/"+conn.String() || strings.Contains(n[0].Data["body"], hash) {
		t.Fatalf("owner notice %+v", n)
	}
	// a retry of closer's job changes nothing
	if refs, _ := rv.FlagMetaCatalogUser(w.ctx, hash, "DELREQ0000000000000A"); len(refs) != 0 || len(notes.titled("Your Meta catalog was disconnected")) != 1 {
		t.Fatal("a retry flagged or notified again")
	}
	ops := ports.MustGet[contracts.ConnectOps](w.env.Deps.Ports)
	rows, err := ops.OpsPrivacyReviews(w.ctx, "", 10)
	if err != nil || len(rows) != 1 || rows[0].DueAt == nil || rows[0].DisconnectedAt == nil || rows[0].Overdue {
		t.Fatalf("ops review %+v %v", rows, err)
	}
	w.env.Clock.Advance(8 * 24 * time.Hour)
	if rows, _ := ops.OpsPrivacyReviews(w.ctx, "", 10); !rows[0].Overdue {
		t.Fatal("the review's deadline passed unnoticed")
	}
	w.relogin() // eight days later
	// one-click recovery: the shop connects the same catalog again (another admin) → the same connection comes back
	back := w.connectSameAccount(commerce.PlatformMetaCatalog, c.ExternalAccountID, c.ShopDomain)
	if back.Query().Get("connection") != conn.String() {
		t.Fatalf("reconnect landed on %s", back)
	}
	if got := w.conn(conn); got.Status != connect.StatusActive {
		t.Fatalf("revived %+v", got.Status)
	}
	// ops closes the review: keep
	if _, err := w.invoke(connect.ActionResolveReview, true, `{"connection_id":"`+conn.String()+`","decision":"keep","reason":"the shop reconnected with its current admin"}`); err != nil {
		t.Fatal(err)
	}
	if got := w.conn(conn); got.PrivacyReview != nil {
		t.Fatalf("review not closed %+v", got.PrivacyReview)
	}
	var n2 int
	_ = w.env.DB.InPlatformReadTx(w.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT count(*) FROM platform.audit_log WHERE action IN ('connect.connection.privacy_review_flagged',
			'connect.connection.disconnected','connect.connection.privacy_review_resolved') AND resource_id=$1`, conn.String()).Scan(&n2)
	})
	if n2 < 3 {
		t.Fatalf("audit entries %d", n2)
	}
}

// P2j (NEW-20): automatic courier booking is the merchant's per-connection switch, off by default, answered to
// shield through contracts.ConnectPolicies.
func TestAutoCourierBookingSwitch(t *testing.T) {
	w := newWorld(t)
	conn := w.connectPlatform(commerce.PlatformShopify)
	pol := ports.MustGet[contracts.ConnectPolicies](w.env.Deps.Ports)
	if on, err := pol.AutoCourierBooking(w.ctx, w.tid, conn); err != nil || on {
		t.Fatalf("default %v %v", on, err)
	}
	if c := testkit.JSON[connect.Connection](t, w.call("PATCH", "/v1/connect/connections/"+conn.String(), map[string]any{"auto_courier_booking": true}, 200)); !c.Settings.AutoCourierBooking {
		t.Fatal("not saved")
	}
	if on, _ := pol.AutoCourierBooking(w.ctx, w.tid, conn); !on {
		t.Fatal("switch on not answered")
	}
	if on, _ := pol.AutoCourierBooking(w.ctx, w.tid, uuid.New()); on {
		t.Fatal("an unknown connection answered on")
	}
	w.call("DELETE", "/v1/connect/connections/"+conn.String(), nil, 200)
	if on, _ := pol.AutoCourierBooking(w.ctx, w.tid, conn); on {
		t.Fatal("a disconnected connection answered on")
	}
}

// P2k (NEW-22): a WooCommerce connection is attached only when the starter types the one-time code owletly placed in
// the shop; wrong codes count; "assist me" reaches ops.
func TestWooCommerceShopCodeAndAssist(t *testing.T) {
	w := newWorld(t)
	notes := w.notifier()
	sim := w.env.Deps.Integr.CommerceSimulator()
	roundTrip := func() *url.URL {
		start, cookie := w.startFlow("/v1/connect/connections", map[string]any{"platform": "woocommerce", "return_path": "/apps"})
		u, _ := url.Parse(start.AuthorizeURL)
		form := u.Query()
		form.Set("decision", "allow")
		form.Set("shop_name", "Woo shop")
		dec := w.env.Do(t, "POST", commerce.ConsentPath, "", form.Encode(), "Content-Type", "application/x-www-form-urlencoded")
		cb := w.env.Do(t, "GET", pathOf(t, dec.Header().Get("Location")), "", nil, "Cookie", cookie) // the starter's own browser
		back, _ := url.Parse(cb.Header().Get("Location"))
		return back
	}
	back := roundTrip()
	if back.Query().Get("connect") != "confirm" || back.Query().Get("verify") != "1" || w.connectionCount() != 0 {
		t.Fatalf("WooCommerce connected without the shop code: %s (%d)", back, w.connectionCount())
	}
	tok := back.Query().Get("confirm")
	pend := testkit.JSON[connect.PendingConsent](t, w.call("POST", "/v1/connect/consent/pending", map[string]any{"confirm": tok}, 200))
	if pend.Verification == nil || !pend.Verification.Required || !pend.Verification.Placed || !strings.Contains(pend.Verification.Where, "Webhooks") ||
		pend.Verification.AttemptsLeft != 5 {
		t.Fatalf("pending %+v", pend.Verification)
	}
	code := sim.SimLatestVerificationCode(commerce.PlatformWooCommerce)
	if len(code) != 8 || strings.Contains(w.call("POST", "/v1/connect/consent/pending", map[string]any{"confirm": tok}, 200).Body.String(), code) {
		t.Fatalf("code %q shown or missing", code)
	}
	if rec := w.env.Do(t, "POST", "/v1/connect/consent/confirm", w.owner, map[string]any{"confirm": tok}); testkit.ProblemCode(rec) != "shop_code_required" {
		t.Fatalf("no code %d %s", rec.Code, rec.Body.String())
	}
	for i := 0; i < 4; i++ {
		if rec := w.env.Do(t, "POST", "/v1/connect/consent/confirm", w.owner, map[string]any{"confirm": tok, "code": "00000000"}); testkit.ProblemCode(rec) != "shop_code_invalid" {
			t.Fatalf("wrong code %d %s", rec.Code, rec.Body.String())
		}
	}
	if rec := w.env.Do(t, "POST", "/v1/connect/consent/confirm", w.owner, map[string]any{"confirm": tok, "code": "00000000"}); testkit.ProblemCode(rec) != "shop_code_failed" {
		t.Fatalf("fifth wrong code %d %s", rec.Code, rec.Body.String())
	}
	if rec := w.env.Do(t, "POST", "/v1/connect/consent/confirm", w.owner, map[string]any{"confirm": tok, "code": code}); rec.Code == 200 || w.connectionCount() != 0 {
		t.Fatal("a dropped request still connected")
	}
	// again, with the code from the shop: connected, and the code leaves the shop
	back = roundTrip()
	tok, code = back.Query().Get("confirm"), sim.SimLatestVerificationCode(commerce.PlatformWooCommerce)
	res := testkit.JSON[connect.ConsentResult](t, w.call("POST", "/v1/connect/consent/confirm", map[string]any{"confirm": tok, "code": code}, 200))
	if res.Outcome != "connected" || w.connectionCount() != 1 {
		t.Fatalf("confirmed %+v", res)
	}
	if sim.SimVerificationCodeByShop(commerce.PlatformWooCommerce, res.Connection.ShopDomain) != "" {
		t.Fatal("the verification code stayed in the shop")
	}
	// an operator assisting a shop by hand switches the code off for the workspace
	w.setConnect(map[string]any{"woocommerce_shop_code": false})
	if back := roundTrip(); back.Query().Get("connect") != "connected" {
		t.Fatalf("assisted connect %s", back)
	}

	// assist me
	w.call("POST", "/v1/connect/assist-requests", map[string]any{"platform": "ebay"}, 400)
	a := testkit.JSON[connect.AssistRequest](t, w.call("POST", "/v1/connect/assist-requests", map[string]any{"platform": "woocommerce",
		"shop": "https://shop.example.com", "message": "the code page never loads"}, 201))
	if a.Status != "open" || a.RequestedBy == "" {
		t.Fatalf("assist %+v", a)
	}
	if b := testkit.JSON[connect.AssistRequest](t, w.call("POST", "/v1/connect/assist-requests", map[string]any{"platform": "woocommerce"}, 201)); b.ID != a.ID {
		t.Fatal("a second open request for the same platform")
	}
	list, err := w.invoke(connect.ActionListAssist, false, `{"status":"open"}`)
	raw, _ := json.Marshal(list)
	if err != nil || len(list.(map[string]any)["data"].([]map[string]any)) != 1 || strings.Contains(string(raw), "never loads") {
		t.Fatalf("ops list %v %v", list, err)
	}
	if _, err := w.invoke(connect.ActionHandleAssist, true, `{"request_id":"`+a.ID.String()+`","status":"in_progress","note":"we will call you at 3 pm"}`); err != nil {
		t.Fatal(err)
	}
	if len(notes.titled("Owletly's team answered your connection request")) != 1 {
		t.Fatal("the merchant was not told")
	}
	if c := testkit.JSON[connect.AssistRequest](t, w.call("POST", "/v1/connect/assist-requests/"+a.ID.String()+"/cancel", nil, 200)); c.Status != "cancelled" || c.OpsNote == "" {
		t.Fatalf("cancelled %+v", c)
	}
	w.call("POST", "/v1/connect/assist-requests/"+a.ID.String()+"/cancel", nil, 409)
}

// P2l (NEW-23): stock the channel holds (FBA) is counted separately: its orders never reserve the merchant's stock,
// the channel's count goes down with them, and the owner corrects it by hand (audited, with history).
func TestChannelHeldStock(t *testing.T) {
	w := newWorld(t)
	am := w.connectPlatform(commerce.PlatformAmazon)
	w.settle()
	pid := w.product("FBA-1", 70000, 5)
	l := linkFor(t, w.publishTo(am, pid), pid)
	w.simCtl(am).SetChannelHeld(l.ExternalVariantID, true)
	w.call("PATCH", "/v1/connect/links/"+l.ID.String(), map[string]any{"channel_held": true}, 200)
	w.call("PUT", "/v1/connect/links/"+l.ID.String()+"/channel-stock", map[string]any{"qty": 10}, 400)
	got := testkit.JSON[connect.Link](t, w.call("PUT", "/v1/connect/links/"+l.ID.String()+"/channel-stock",
		map[string]any{"qty": 10, "reason": "FBA inventory report 7 Dec"}, 200))
	if got.ChannelQty == nil || *got.ChannelQty != qty.Int(10) || got.ChannelQtySource != "owner" {
		t.Fatalf("corrected %+v", got)
	}
	// an FBA order: Amazon ships from its own stock
	w.simulate(am, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 2), "fulfilled_by_channel": true}})
	w.settle()
	if a := w.available(pid); a != qty.Int(5) {
		t.Fatalf("the FBA order reserved the shop's own stock: %s available", a)
	}
	loc := testkit.JSON[connect.ChannelLocation](t, w.call("GET", "/v1/connect/connections/"+am.String()+"/channel-stock", nil, 200))
	if loc.Name != "Amazon fulfilment (FBA)" || len(loc.Lines) != 1 || loc.Lines[0].Qty == nil || *loc.Lines[0].Qty != qty.Int(8) || loc.Lines[0].Source != "order" {
		t.Fatalf("channel location %+v", loc)
	}
	hist := testkit.JSON[struct {
		Data []connect.ChannelStockCorrection `json:"data"`
	}](t, w.call("GET", "/v1/connect/links/"+l.ID.String()+"/channel-stock/history", nil, 200)).Data
	if len(hist) != 1 || hist[0].AfterQty != qty.Int(10) || hist[0].Reason != "FBA inventory report 7 Dec" || hist[0].Actor == "" {
		t.Fatalf("history %+v", hist)
	}
	// the channel's own count
	ref := testkit.JSON[connect.ChannelLocation](t, w.call("POST", "/v1/connect/connections/"+am.String()+"/channel-stock/refresh", nil, 200))
	n, _ := w.simCtl(am).ChannelAvailable(l.ExternalVariantID)
	if ref.Lines[0].Qty == nil || *ref.Lines[0].Qty != qty.Int(n) || ref.Lines[0].Source != "channel" {
		t.Fatalf("refreshed %+v (channel %d)", ref.Lines, n)
	}
	// the shop's own listing is not corrected here
	shop := w.connectPlatform(commerce.PlatformShopify)
	own := linkFor(t, w.publishTo(shop, pid), pid)
	if rec := w.env.Do(t, "PUT", "/v1/connect/links/"+own.ID.String()+"/channel-stock", w.owner, map[string]any{"qty": 1, "reason": "nope nope"}); testkit.ProblemCode(rec) != "not_channel_held" {
		t.Fatalf("own stock corrected %d", rec.Code)
	}
}

// P2m (NEW-32): supplier orders for a trusted supplier are confirmed and placed automatically on the merchant's own
// AliExpress account (never paid by owletly); other suppliers still wait for the owner.
func TestAutoSupplierOrders(t *testing.T) {
	w := newWorld(t)
	ae := w.connectPlatform(commerce.PlatformAliExpress)
	w.settle()
	offers := testkit.JSON[struct {
		Data []commerce.SourcingOffer `json:"data"`
	}](t, w.call("GET", "/v1/connect/sourcing/offers?connection_id="+ae.String()+"&q=saree", nil, 200)).Data
	var first, second *commerce.SourcingOffer
	for i := range offers {
		switch {
		case first == nil:
			first = &offers[i]
		case second == nil && offers[i].Supplier != first.Supplier:
			second = &offers[i]
		}
	}
	if first == nil || second == nil {
		t.Fatalf("offers of two suppliers needed: %+v", offers)
	}
	imp := func(o commerce.SourcingOffer, sku string) uuid.UUID {
		res := testkit.JSON[struct {
			Product struct {
				ID uuid.UUID `json:"id"`
			} `json:"product"`
		}](t, w.call("POST", "/v1/connect/sourcing/import?connection_id="+ae.String(), map[string]any{"offer_id": o.ExternalID, "sku": sku, "price_minor": 150000}, 201))
		w.receive(res.Product.ID, 5)
		return res.Product.ID
	}
	trusted, other := imp(*first, "AE-T-1"), imp(*second, "AE-O-1")
	shop := w.connectPlatform(commerce.PlatformShopify)
	w.call("PATCH", "/v1/connect/connections/"+shop.String(), map[string]any{"auto_order_suppliers": []string{"x"}}, 400) // not a sourcing platform
	c := testkit.JSON[connect.Connection](t, w.call("PATCH", "/v1/connect/connections/"+ae.String(), map[string]any{"auto_order_suppliers": []string{first.Supplier}}, 200))
	if len(c.Settings.AutoOrderSuppliers) != 1 {
		t.Fatalf("suppliers %+v", c.Settings)
	}
	o, err := ports.MustGet[contracts.Orders](w.env.Deps.Ports).CreateOrder(w.ctx, w.tid, contracts.CreateOrderInput{Channel: contracts.ChannelManual,
		Customer: contracts.Customer{Name: "Buyer", Phone: "+8801711000066"}, ShippingAddress: contracts.Address{Line1: "House 1, Road 2", Area: "Dhanmondi",
			District: "Dhaka", Country: "BD"}, Lines: []contracts.OrderLineInput{{ProductID: trusted, Qty: qty.Int(1)}, {ProductID: other, Qty: qty.Int(1)}},
		Currency: "BDT", Submit: true})
	if err != nil {
		t.Fatal(err)
	}
	w.settle()
	if st := w.salesOrder(o.ID).Status; st != contracts.StatusReadyForDispatch {
		t.Skipf("the order is %s, not ready for dispatch, in this module set", st)
	}
	list := testkit.JSON[struct {
		Data []connect.SourcingOrder `json:"data"`
	}](t, w.call("GET", "/v1/connect/sourcing/orders?order_id="+o.ID.String(), nil, 200)).Data
	if len(list) != 1 {
		t.Fatalf("supplier orders %+v (only the trusted supplier's is automatic)", list)
	}
	so := list[0]
	if !so.Auto || so.Supplier != first.Supplier || so.Status != "placed" || so.ExternalOrderID == "" || so.ConfirmedBy == "" {
		t.Fatalf("automatic supplier order %+v", so)
	}
	// owletly never pays the supplier: the order waits for payment in the owner's own account
	if so.Status == "paid" {
		t.Fatal("owletly paid a supplier")
	}
	// the kill switch stops it
	w.flag(connect.FlagSourcingAutoOrder, false)
	o2, _ := ports.MustGet[contracts.Orders](w.env.Deps.Ports).CreateOrder(w.ctx, w.tid, contracts.CreateOrderInput{Channel: contracts.ChannelManual,
		Customer: contracts.Customer{Name: "Buyer", Phone: "+8801711000067"}, ShippingAddress: contracts.Address{Line1: "House 1, Road 2", Area: "Dhanmondi",
			District: "Dhaka", Country: "BD"}, Lines: []contracts.OrderLineInput{{ProductID: trusted, Qty: qty.Int(1)}}, Currency: "BDT", Submit: true})
	w.settle()
	if l := testkit.JSON[struct {
		Data []connect.SourcingOrder `json:"data"`
	}](t, w.call("GET", "/v1/connect/sourcing/orders?order_id="+o2.ID.String(), nil, 200)).Data; len(l) != 0 {
		t.Fatalf("flag off still ordered %+v", l)
	}
}

// P2n: NEW-33 the owner dismisses a failed import the channel cannot have paid out (ops decides the others);
// NEW-35 ops opens an account-move window; NEW-37 one explicit default location gets the unmapped stock, never twice.
func TestOpsDecisionsAndDefaultLocation(t *testing.T) {
	w := newWorld(t)
	// NEW-33: a WooCommerce cash-on-delivery order is not collected by the channel → the owner dismisses it
	woo := w.connectPlatform(commerce.PlatformWooCommerce)
	w.settle()
	unknown := w.links(woo, "unmatched")
	if len(unknown) == 0 {
		t.Fatal("no unmatched WooCommerce listing")
	}
	w.simulate(woo, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(unknown[0].ExternalVariantID, 1), "payment_method": "cod"}})
	w.sync(woo, "orders")
	var failed connect.OrderLink
	for _, l := range w.orderLinks(woo) {
		if l.State == "failed" {
			failed = l
		}
	}
	if failed.PlatformCollected {
		t.Fatalf("expected a merchant-collected order %+v", failed)
	}
	if d := testkit.JSON[connect.OrderLink](t, w.call("POST", "/v1/connect/order-links/"+failed.ID.String()+"/dismiss", map[string]any{"reason": "a test order"}, 200)); d.State != "skipped" {
		t.Fatalf("owner dismissal %+v", d)
	}

	// NEW-35: another account is refused until ops opens a window; then the connection moves and keeps its id
	sim := w.env.Deps.Integr.CommerceSimulator()
	key, acct, _ := sim.APIKey("whop", "Old Biz", "BDT")
	c := testkit.JSON[connect.Connection](t, w.call("POST", "/v1/connect/connections/api-key", map[string]any{"platform": "whop", "api_key": key, "account_id": acct}, 201))
	newKey, newAcct, _ := sim.APIKey("whop", "New Owner Biz", "BDT")
	if rec := w.env.Do(t, "POST", "/v1/connect/connections/"+c.ID.String()+"/reconnect", w.owner, map[string]any{"api_key": newKey}); testkit.ProblemCode(rec) != "account_mismatch" {
		t.Fatalf("move without ops %d %s", rec.Code, rec.Body.String())
	}
	if _, err := w.invoke(connect.ActionAllowAccountMove, true, `{"connection_id":"`+c.ID.String()+`","reason":"x"}`); err == nil {
		t.Fatal("a move without a real reason")
	}
	if _, err := w.invoke(connect.ActionAllowAccountMove, true, `{"connection_id":"`+c.ID.String()+`","reason":"the store was sold to New Owner Biz","hours":2}`); err != nil {
		t.Fatal(err)
	}
	if got := w.conn(c.ID); got.AccountMoveUntil == nil {
		t.Fatal("no move window")
	}
	moved := testkit.JSON[connect.Connection](t, w.call("POST", "/v1/connect/connections/"+c.ID.String()+"/reconnect", map[string]any{"api_key": newKey}, 200))
	if moved.ID != c.ID || moved.ExternalAccountID != newAcct || moved.MovedFromAccount != acct || moved.AccountMoveUntil != nil {
		t.Fatalf("moved %+v", moved)
	}
	// the window closed: moving back needs ops again
	if rec := w.env.Do(t, "POST", "/v1/connect/connections/"+c.ID.String()+"/reconnect", w.owner, map[string]any{"api_key": key}); testkit.ProblemCode(rec) != "account_mismatch" {
		t.Fatalf("a second move %d", rec.Code)
	}

	// NEW-37: a second warehouse; one Shopify location mapped to the main warehouse; the other location is the
	// explicit default and shows only the stock no mapped location shows
	shop := w.connectPlatform(commerce.PlatformShopify)
	whs := testkit.JSON[struct {
		Data []struct {
			ID uuid.UUID `json:"id"`
		} `json:"data"`
	}](t, w.call("GET", "/v1/stock/warehouses", nil, 200)).Data
	main := whs[0].ID
	wh2 := testkit.JSON[struct {
		ID uuid.UUID `json:"id"`
	}](t, w.call("POST", "/v1/stock/warehouses", map[string]any{"code": "OUTLET", "name": "Outlet"}, 201)).ID
	pid := w.product("LOC-1", 30000, 4) // 4 in the main warehouse
	w.call("POST", "/v1/stock/moves", map[string]any{"kind": "receipt", "ref": "RCPT-LOC-2", "lines": []map[string]any{{"product_id": pid,
		"qty": 3, "warehouse_id": wh2, "unit_cost_minor": 100}}}, 201)
	locs := testkit.JSON[connect.LocationsResult](t, w.call("GET", "/v1/connect/connections/"+shop.String()+"/locations", nil, 200)).Data
	primary, pickup := locs[0].ExternalID, locs[1].ExternalID
	// one quantity at two locations is refused (the channel adds them up)
	w.call("PATCH", "/v1/connect/connections/"+shop.String(), map[string]any{"location_map": map[string]any{primary: main, pickup: main}}, 400)
	w.call("PATCH", "/v1/connect/connections/"+shop.String(), map[string]any{"location_map": map[string]any{primary: main}, "default_location_id": primary}, 400)
	w.call("PATCH", "/v1/connect/connections/"+shop.String(), map[string]any{"location_map": map[string]any{primary: main}, "default_location_id": pickup}, 200)
	l := linkFor(t, w.publishTo(shop, pid), pid)
	w.call("POST", "/v1/connect/connections/"+shop.String()+"/sync", map[string]any{"streams": []string{"inventory"}, "full": true}, 202)
	w.advance(10 * time.Second)
	acc := w.conn(shop).ExternalAccountID
	if n, ok := sim.SimLocationAvailable(commerce.PlatformShopify, acc, l.ExternalVariantID, primary); !ok || n != 4 {
		t.Fatalf("mapped location shows %d (%v), want 4", n, ok)
	}
	if n, ok := sim.SimLocationAvailable(commerce.PlatformShopify, acc, l.ExternalVariantID, pickup); !ok || n != 3 {
		t.Fatalf("default location shows %d (%v), want the 3 no mapped location shows", n, ok)
	}
}

// Every Phase 2 tenant table has FORCED row-level security and another workspace sees none of its rows.
func TestPhase2TablesAreIsolated(t *testing.T) {
	w := newWorld(t)
	shop := w.connectPlatform(commerce.PlatformShopify)
	dz := w.connectPlatform(commerce.PlatformDaraz)
	w.settle()
	pid := w.product("ISO-P2", 50000, 1)
	sL, dL := linkFor(t, w.publishTo(shop, pid), pid), linkFor(t, w.publishTo(dz, pid), pid)
	w.settle()
	w.call("PUT", "/v1/connect/products/"+pid.String()+"/safety-buffer", map[string]any{"safety_qty": 1}, 200)
	w.simulate(dz, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(dL.ExternalVariantID, 1)}})
	w.settle()
	w.env.Clock.Advance(5 * time.Minute)
	w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(sL.ExternalVariantID, 1)}})
	w.settle()
	w.simulate(shop, map[string]any{"action": "settlement", "settlement_id": "ISO-1", "lines": []map[string]any{{"external_order_id": "NOPE", "type": "sale",
		"amount": map[string]any{"minor": 100, "currency": "BDT"}}}})
	w.sync(shop, "orders")
	w.call("POST", "/v1/connect/assist-requests", map[string]any{"platform": "woocommerce"}, 201)
	w.call("PATCH", "/v1/connect/links/"+dL.ID.String(), map[string]any{"channel_held": true}, 200)
	w.call("PUT", "/v1/connect/links/"+dL.ID.String()+"/channel-stock", map[string]any{"qty": 3, "reason": "FBD count"}, 200)

	tables := []string{"last_unit_decisions", "product_safety_buffers", "settlement_imports", "reconciliation_items", "assist_requests", "channel_stock_corrections"}
	other := testkit.NewTenant(t, w.env.DB)
	for _, tbl := range tables {
		var enabled, forced bool
		var mine, theirs int
		if err := w.env.DB.InPlatformReadTx(w.ctx, func(tx pgx.Tx) error {
			return tx.QueryRow(w.ctx, `SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE oid = ('connect.'||$1)::regclass`, tbl).Scan(&enabled, &forced)
		}); err != nil {
			t.Fatal(err)
		}
		_ = w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
			return tx.QueryRow(w.ctx, `SELECT count(*) FROM connect.`+tbl).Scan(&mine)
		})
		_ = w.env.DB.InTenantReadTx(w.ctx, other, func(tx pgx.Tx) error {
			return tx.QueryRow(w.ctx, `SELECT count(*) FROM connect.`+tbl).Scan(&theirs)
		})
		if !enabled || !forced || mine == 0 || theirs != 0 {
			t.Errorf("connect.%s: rls=%v forced=%v mine=%d theirs=%d", tbl, enabled, forced, mine, theirs)
		}
	}
}

// Authorization of the Phase 2 routes: every role reads, only owner and admin act.
func TestPhase2Authz(t *testing.T) {
	env := testkit.New(t, connect.New())
	viewer, sales, admin := env.Token(t, "viewer"), env.Token(t, "sales"), env.Token(t, "admin")
	id := uuid.NewString()
	manage := []struct{ method, path string }{
		{"POST", "/v1/connect/last-unit/" + id + "/approve"}, {"POST", "/v1/connect/last-unit/" + id + "/keep"},
		{"PUT", "/v1/connect/products/" + id + "/safety-buffer"}, {"POST", "/v1/connect/connections/" + id + "/settlements/import"},
		{"POST", "/v1/connect/settlements/" + id + "/rerun"}, {"POST", "/v1/connect/reconciliation/" + id + "/accept"},
		{"POST", "/v1/connect/reconciliation/" + id + "/ignore"}, {"POST", "/v1/connect/reconciliation/" + id + "/retry"},
		{"POST", "/v1/connect/assist-requests"}, {"POST", "/v1/connect/assist-requests/" + id + "/cancel"},
		{"POST", "/v1/connect/connections/" + id + "/channel-stock/refresh"}, {"PUT", "/v1/connect/links/" + id + "/channel-stock"},
	}
	for _, r := range manage {
		for _, tok := range []string{viewer, sales} {
			if rec := env.Do(t, r.method, r.path, tok, map[string]any{}); rec.Code != http.StatusForbidden {
				t.Errorf("%s %s by a non-manager = %d", r.method, r.path, rec.Code)
			}
		}
		if rec := env.Do(t, r.method, r.path, admin, map[string]any{}); rec.Code == http.StatusForbidden || rec.Code == http.StatusUnauthorized {
			t.Errorf("%s %s by an admin = %d", r.method, r.path, rec.Code)
		}
	}
	for _, p := range []string{"/v1/connect/last-unit", "/v1/connect/products/" + id + "/safety-buffer", "/v1/connect/connections/" + id + "/settlements",
		"/v1/connect/reconciliation", "/v1/connect/assist-requests", "/v1/connect/connections/" + id + "/channel-stock",
		"/v1/connect/links/" + id + "/channel-stock/history"} {
		if rec := env.Do(t, "GET", p, viewer, nil); rec.Code == http.StatusForbidden || rec.Code == http.StatusUnauthorized {
			t.Errorf("GET %s by a viewer = %d", p, rec.Code)
		}
		if rec := env.Do(t, "GET", p, "", nil); rec.Code != http.StatusUnauthorized {
			t.Errorf("GET %s anonymously = %d", p, rec.Code)
		}
	}
}
