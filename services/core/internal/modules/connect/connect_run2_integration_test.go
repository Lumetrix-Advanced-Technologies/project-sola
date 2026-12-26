package connect_test

import (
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
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Run 2 (2026-12-04): payouts by status, channel tax and fees, clearing, channel-held stock, per-link push
// failures, history policy, platform settings, API keys, webhook registration, ready to ship, sourcing orders,
// privacy requests.

func (w *world) conn(id uuid.UUID) connect.Connection {
	w.t.Helper()
	return testkit.JSON[connect.Connection](w.t, w.call("GET", "/v1/connect/connections/"+id.String(), nil, 200))
}

func (w *world) sync(conn uuid.UUID, streams ...string) {
	w.t.Helper()
	w.call("POST", "/v1/connect/connections/"+conn.String()+"/sync", map[string]any{"streams": streams}, 202)
	w.settle()
}

func (w *world) payouts(conn uuid.UUID) []connect.Payout {
	w.t.Helper()
	return testkit.JSON[struct {
		Data []connect.Payout `json:"data"`
	}](w.t, w.call("GET", "/v1/connect/payouts?connection_id="+conn.String(), nil, 200)).Data
}

func (w *world) orderLinks(conn uuid.UUID) map[string]connect.OrderLink {
	w.t.Helper()
	ls := testkit.JSON[struct {
		Data []connect.OrderLink `json:"data"`
	}](w.t, w.call("GET", "/v1/connect/orders?connection_id="+conn.String(), nil, 200)).Data
	out := map[string]connect.OrderLink{}
	for _, l := range ls {
		out[l.ExternalOrderID] = l
	}
	return out
}

func (w *world) balance(code string) int64 {
	w.t.Helper()
	b, err := ports.MustGet[contracts.Ledger](w.env.Deps.Ports).BalanceOf(w.ctx, w.tid, code, w.env.Clock.Now())
	if err != nil {
		w.t.Fatal(err)
	}
	return b.Balance.Minor
}

func (w *world) salesOrder(id uuid.UUID) contracts.OrderSnapshot {
	w.t.Helper()
	o, err := ports.MustGet[contracts.Orders](w.env.Deps.Ports).GetOrder(w.ctx, w.tid, id)
	if err != nil {
		w.t.Fatal(err)
	}
	return o
}

func (w *world) receive(pid uuid.UUID, n int) {
	w.t.Helper()
	wh := testkit.JSON[struct {
		Data []struct {
			ID uuid.UUID `json:"id"`
		} `json:"data"`
	}](w.t, w.call("GET", "/v1/stock/warehouses", nil, 200))
	w.call("POST", "/v1/stock/moves", map[string]any{"kind": "receipt", "ref": "RCPT-" + uuid.NewString()[:8], "lines": []map[string]any{{"product_id": pid,
		"qty": n, "warehouse_id": wh.Data[0].ID, "unit_cost_minor": 100}}}, 201)
}

// publishTo publishes products and returns their links on the connection.
func (w *world) publishTo(conn uuid.UUID, pids ...uuid.UUID) []connect.Link {
	w.t.Helper()
	w.call("POST", "/v1/connect/connections/"+conn.String()+"/publish", map[string]any{"product_ids": pids}, 200)
	return w.links(conn, "linked")
}

func extID(t *testing.T, sim map[string]any) string {
	t.Helper()
	o, _ := sim["order"].(map[string]any)
	id, _ := o["external_id"].(string)
	if id == "" {
		t.Fatalf("no simulated order: %v", sim)
	}
	return id
}

func orderLine(variant string, n int) []map[string]any {
	return []map[string]any{{"external_variant_id": variant, "quantity": n}}
}

// Payouts are upserted by external id and booked only when final; a posted payout that changes is reversed and
// posted again (versioned), one that fails is reversed; nothing is ever booked twice.
func TestConnectPayoutLifecycle(t *testing.T) {
	w := newWorld(t)
	tee := w.product("PAY-TEE", 100000, 10)
	shop := w.connectPlatform(commerce.PlatformShopify)
	w.settle()
	l := linkFor(t, w.publishTo(shop, tee), tee)
	ext := extID(t, w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1)}}))
	w.settle()
	code := w.conn(shop).ClearingAccountCode
	owed := w.balance(code)
	if owed != 106000 { // 1000.00 + 60.00 shipping collected by Shopify
		t.Fatalf("clearing after the sale %d", owed)
	}
	ctl := w.simCtl(shop)
	po, err := ctl.SimulatePayoutWith(w.ctx, commerce.PayoutInTransit)
	if err != nil {
		t.Fatal(err)
	}
	w.settle()
	ps := w.payouts(shop)
	if len(ps) != 1 || ps[0].Status != commerce.PayoutInTransit || ps[0].PostingStatus != "pending" || ps[0].JournalEntryID != nil || w.balance(code) != owed {
		t.Fatalf("in transit must not be booked: %+v", ps)
	}
	// paid: posted once, the order is settled, the clearing account nets to zero
	if _, err := ctl.SetPayoutStatus(w.ctx, po.ExternalID, commerce.PayoutPaidOut); err != nil {
		t.Fatal(err)
	}
	w.sync(shop, "payouts")
	ps = w.payouts(shop)
	if ps[0].PostingStatus != "posted" || ps[0].PostingVersion != 1 || ps[0].JournalEntryID == nil || w.balance(code) != 0 {
		t.Fatalf("paid %+v (clearing %d)", ps[0], w.balance(code))
	}
	if ol := w.orderLinks(shop)[ext]; ol.Settlement != "payout" || ol.SettledPayoutID == nil || *ol.SettledPayoutID != ps[0].ID {
		t.Fatalf("order not settled by the payout %+v", ol)
	}
	detail := testkit.JSON[connect.Payout](t, w.call("GET", "/v1/connect/payouts/"+ps[0].ID.String(), nil, 200))
	if len(detail.Lines) < 2 || detail.Lines[0].ExternalOrderID != ext || detail.Lines[0].Type != commerce.PayoutSale {
		t.Fatalf("payout lines %+v", detail.Lines)
	}
	w.sync(shop, "payouts") // nothing changed: nothing booked again
	if again := w.payouts(shop)[0]; again.PostingVersion != 1 || len(again.ReversalEntryIDs) != 0 {
		t.Fatalf("double booking %+v", again)
	}
	// the channel adjusts the paid payout: version 1 is reversed, version 2 posted
	if _, err := ctl.AdjustPayout(w.ctx, po.ExternalID, -500); err != nil {
		t.Fatal(err)
	}
	w.sync(shop, "payouts")
	ps = w.payouts(shop)
	if ps[0].PostingStatus != "posted" || ps[0].PostingVersion != 2 || len(ps[0].ReversalEntryIDs) != 1 || ps[0].NetMinor != po.Net.Minor-500 || w.balance(code) != 0 {
		t.Fatalf("adjusted %+v", ps[0])
	}
	// the payout bounces: reversed, the money is owed again, the order unsettled
	if _, err := ctl.SetPayoutStatus(w.ctx, po.ExternalID, commerce.PayoutFailed); err != nil {
		t.Fatal(err)
	}
	w.sync(shop, "payouts")
	ps = w.payouts(shop)
	if ps[0].PostingStatus != "reversed" || len(ps[0].ReversalEntryIDs) != 2 || w.balance(code) != owed {
		t.Fatalf("failed payout %+v (clearing %d)", ps[0], w.balance(code))
	}
	if ol := w.orderLinks(shop)[ext]; ol.SettledAt != nil {
		t.Fatalf("a bounced payout still settles the order %+v", ol)
	}
	w.sync(shop, "payouts")
	if again := w.payouts(shop)[0]; len(again.ReversalEntryIDs) != 2 || again.PostingVersion != 2 {
		t.Fatalf("reversed twice %+v", again)
	}
}

// A payout that posts before one of its orders imported (the import failed and was fixed later) already booked that
// order's fee line and paid the order out: the late import neither books the fee again nor leaves the order owed.
func TestConnectLateImportAfterPayout(t *testing.T) {
	w := newWorld(t)
	tee := w.product("LATE-TEE", 100000, 10)
	shop := w.connectPlatform(commerce.PlatformShopify)
	w.settle()
	code := w.conn(shop).ClearingAccountCode
	fees := func() int64 { // the fees account exists once a fee was booked
		t.Helper()
		b, err := ports.MustGet[contracts.Ledger](w.env.Deps.Ports).BalanceOf(w.ctx, w.tid, "6330", w.env.Clock.Now())
		if apperrNotFound(err) {
			return 0
		}
		if err != nil {
			t.Fatal(err)
		}
		return b.Balance.Minor
	}
	fees0 := fees()

	// a channel listing not linked to any owletly product yet: its order (fee 25.00 reported on it) cannot import
	um := w.links(shop, connect.LinkUnmatched)
	if len(um) == 0 {
		t.Fatal("the simulated catalog has no unmatched listing")
	}
	l := um[0]
	sim := w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1),
		"channel_fee_minor": 2500}})
	ext := extID(t, sim)
	total := int64(sim["order"].(map[string]any)["total"].(map[string]any)["minor"].(float64))
	w.settle()
	if ol := w.orderLinks(shop)[ext]; ol.State != "failed" || ol.PaymentRecorded {
		t.Fatalf("expected a failed import %+v", ol)
	}
	// the channel pays it out (sale line = total, fee line −25.00): nothing was booked per order, so the payout books the fee
	if _, err := w.simCtl(shop).SimulatePayout(w.ctx); err != nil {
		t.Fatal(err)
	}
	w.settle()
	ps := w.payouts(shop)
	if len(ps) != 1 || ps[0].PostingStatus != "posted" || ps[0].PrebookedFeesMinor != 0 || ps[0].GrossMinor != total {
		t.Fatalf("payout %+v (order total %d)", ps, total)
	}
	if got := fees() - fees0; got != 2500 {
		t.Fatalf("fees after the payout %d", got)
	}
	if got := w.balance(code); got != -total {
		t.Fatalf("clearing after the payout %d", got)
	}

	// linked: the retried import records the money, finds the payout and books neither the fee nor a debt again
	w.call("PATCH", "/v1/connect/links/"+l.ID.String(), map[string]any{"product_id": tee}, 200)
	w.advance(10 * time.Second)
	ol := w.orderLinks(shop)[ext]
	if ol.State != "imported" || !ol.PaymentRecorded || ol.FeeEntryID != nil || ol.Settlement != "payout" || ol.SettledPayoutID == nil ||
		*ol.SettledPayoutID != ps[0].ID {
		t.Fatalf("late import %+v", ol)
	}
	if got := fees() - fees0; got != 2500 {
		t.Fatalf("the order's fee was booked twice: fees %d", got)
	}
	if got := w.balance(code); got != 0 {
		t.Fatalf("clearing after the late import %d", got)
	}
	cv := testkit.JSON[struct {
		Data []connect.ClearingView `json:"data"`
	}](t, w.call("GET", "/v1/connect/clearing?connection_id="+shop.String(), nil, 200)).Data
	if len(cv) != 1 || cv[0].OutstandingMinor != 0 || len(cv[0].Orders) != 0 {
		t.Fatalf("clearing view %+v", cv)
	}
	rec := w.env.Do(t, "POST", "/v1/connect/connections/"+shop.String()+"/clearing/settle", w.owner,
		map[string]any{"external_order_ids": []string{ext}, "reference": "gw-late-1"})
	if testkit.ProblemCode(rec) != "nothing_to_settle" {
		t.Fatalf("a paid-out order must not be settled again: %d %s", rec.Code, rec.Body.String())
	}

	// an order owletly never saw before its payout (orders stream off): its link is created after the payout posted,
	// and it is still settled by that payout with its fee booked once
	toggles := w.conn(shop).Settings.Sync
	toggles.Orders = false
	w.call("PATCH", "/v1/connect/connections/"+shop.String(), map[string]any{"sync": toggles}, 200)
	sim2 := w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1),
		"channel_fee_minor": 1500}})
	ext2 := extID(t, sim2)
	total2 := int64(sim2["order"].(map[string]any)["total"].(map[string]any)["minor"].(float64))
	w.settle()
	if ol, ok := w.orderLinks(shop)[ext2]; ok && ol.PaymentRecorded {
		t.Fatalf("imported while the orders stream is off %+v", ol)
	}
	feesBefore := fees()
	if _, err := w.simCtl(shop).SimulatePayout(w.ctx); err != nil {
		t.Fatal(err)
	}
	w.settle()
	first := ps[0].ID
	ps = w.payouts(shop)
	var second *connect.Payout
	for i := range ps {
		if ps[i].ID != first {
			second = &ps[i]
		}
	}
	if second == nil || second.PostingStatus != "posted" || second.GrossMinor != total2 || fees()-feesBefore != 1500 || w.balance(code) != -total2 {
		t.Fatalf("second payout %+v fees %d clearing %d", ps, fees()-feesBefore, w.balance(code))
	}
	toggles.Orders = true
	w.call("PATCH", "/v1/connect/connections/"+shop.String(), map[string]any{"sync": toggles}, 200)
	w.sync(shop, "orders")
	ol = w.orderLinks(shop)[ext2]
	if ol.State != "imported" || !ol.PaymentRecorded || ol.FeeEntryID != nil || ol.Settlement != "payout" || ol.SettledPayoutID == nil ||
		*ol.SettledPayoutID != second.ID {
		t.Fatalf("order imported after its payout %+v", ol)
	}
	if fees()-feesBefore != 1500 || w.balance(code) != 0 {
		t.Fatalf("after the late import: fees %d (want 1500 once), clearing %d", fees()-feesBefore, w.balance(code))
	}
}

// The channel's tax reaches the sales tax lines (the order total equals the channel's), a fee the channel keeps at
// payment is booked per order through the clearing account, and an unknown source key survives a re-save.
func TestConnectChannelTaxAndFees(t *testing.T) {
	w := newWorld(t)
	tee := w.product("TAX-TEE", 100000, 20)
	shop := w.connectPlatform(commerce.PlatformShopify)
	whop := w.connectPlatform(commerce.PlatformWhop)
	w.settle()
	sl := linkFor(t, w.publishTo(shop, tee), tee)
	wl := linkFor(t, w.publishTo(whop, tee), tee)

	// a tax-exclusive channel: 1000.00 + 60.00 shipping + 80.00 tax
	ext := extID(t, w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(sl.ExternalVariantID, 1), "tax_minor": 8000}}))
	w.settle()
	ol := w.orderLinks(shop)[ext]
	if ol.State != "imported" || ol.TaxMinor != 8000 {
		t.Fatalf("order link %+v", ol)
	}
	so := w.salesOrder(*ol.OrderID)
	if so.Totals.Tax.Minor != 8000 || so.Totals.Total.Minor != 114000 || len(so.Taxes) != 1 || so.Taxes[0].Code != "CHANNEL" || so.Totals.Due.Minor != 0 {
		t.Fatalf("sales order totals %+v taxes %+v", so.Totals, so.Taxes)
	}

	// unknown source keys written by a newer build survive a re-save by this one (rolling deploys)
	if err := w.env.DB.InTenantTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		_, err := tx.Exec(w.ctx, `UPDATE sales.orders SET source = jsonb_set(jsonb_set(source, '{future_attribution}', '"eid"'),
			'{marketplace,future_flag}', 'true') WHERE id=$1`, *ol.OrderID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	w.simulate(shop, map[string]any{"action": "status", "external_order_id": ext, "status": "delivered"})
	w.settle()
	var src []byte
	_ = w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT source FROM sales.orders WHERE id=$1`, *ol.OrderID).Scan(&src)
	})
	if w.salesOrder(*ol.OrderID).Status != contracts.StatusDelivered || !strings.Contains(string(src), "future_attribution") ||
		!strings.Contains(string(src), "future_flag") || !strings.Contains(string(src), ext) {
		t.Fatalf("source after a re-save: %s", src)
	}

	// Whop keeps its fee at payment: booked per order (Dr fees / Cr clearing); the payout carries what is left
	wext := extID(t, w.simulate(whop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(wl.ExternalVariantID, 1)}}))
	w.settle()
	wo := w.orderLinks(whop)[wext]
	if wo.FeeMinor != 3000 || wo.FeeEntryID == nil || !wo.PaymentRecorded {
		t.Fatalf("whop fee %+v", wo)
	}
	code := w.conn(whop).ClearingAccountCode
	if got := w.balance(code); got != 100000-3000 {
		t.Fatalf("whop clearing after the fee %d", got)
	}
	if _, err := w.simCtl(whop).SimulatePayout(w.ctx); err != nil {
		t.Fatal(err)
	}
	w.settle()
	if got := w.balance(code); got != 0 {
		t.Fatalf("whop clearing after the payout %d (fees would stay in clearing)", got)
	}
	if p := w.payouts(whop); len(p) != 1 || p[0].GrossMinor != 97000 || p[0].PrebookedFeesMinor != 0 || p[0].PostingStatus != "posted" {
		t.Fatalf("whop payout %+v", p)
	}
}

// A listing whose stock the channel holds is never pushed; a push the channel refuses for good pauses only that
// listing (alert push_failed); the product keeps selling everywhere else.
func TestConnectChannelHeldAndFailedPush(t *testing.T) {
	w := newWorld(t)
	a := w.product("HELD-A", 50000, 10)
	b := w.product("HELD-B", 50000, 10)
	shop := w.connectPlatform(commerce.PlatformShopify)
	daraz := w.connectPlatform(commerce.PlatformDaraz)
	w.settle()
	ls := w.publishTo(shop, a, b)
	w.publishTo(daraz, a, b)
	la, lb := linkFor(t, ls, a), linkFor(t, ls, b)
	ctl := w.simCtl(shop)
	ctl.SetChannelHeld(la.ExternalVariantID, true)
	w.sync(shop, "inventory")
	if l := linkFor(t, w.links(shop, "linked"), a); !l.ChannelHeld || l.PushDirty {
		t.Fatalf("the channel-held result must mark the link %+v", l)
	}
	calls := ctl.InventoryCalls()
	before, _ := ctl.ChannelAvailable(la.ExternalVariantID)
	w.receive(a, 5)
	w.settle()
	w.advance(10 * time.Second)
	if after, _ := ctl.ChannelAvailable(la.ExternalVariantID); after != before || ctl.InventoryCalls() != calls {
		t.Fatalf("a channel-held listing was pushed (%d → %d, calls %d → %d)", before, after, calls, ctl.InventoryCalls())
	}
	if dl := linkFor(t, w.links(daraz, "linked"), a); dl.LastPushedQty == nil || dl.LastPushedQty.Whole() != 15 {
		t.Fatalf("the other channel still gets the stock %+v", dl.LastPushedQty)
	}
	// the channel refuses b's listing for good: only that listing pauses, with an alert
	if err := w.env.DB.InTenantTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		_, err := tx.Exec(w.ctx, `UPDATE connect.listing_links SET external_variant_id='removed-on-the-channel' WHERE id=$1`, lb.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	w.sync(shop, "inventory")
	if l := linkFor(t, w.links(shop, "linked"), b); !l.Paused || l.PausedReason != "push_failed" {
		t.Fatalf("failed listing %+v", l)
	}
	if dl := linkFor(t, w.links(daraz, "linked"), b); dl.Paused {
		t.Fatal("a push failure must not pause the product on other channels")
	}
	alerts := testkit.JSON[struct {
		Data []connect.Alert `json:"data"`
	}](t, w.call("GET", "/v1/connect/alerts?status=open", nil, 200)).Data
	if len(alerts) != 1 || alerts[0].Source != "push_failed" || alerts[0].LinkID == nil || *alerts[0].LinkID != lb.ID || alerts[0].LinksPaused != 1 {
		t.Fatalf("alerts %+v", alerts)
	}
	// the stock moves back to the merchant: the owner clears the mark, pushes resume
	ctl.SetChannelHeld(la.ExternalVariantID, false)
	w.call("PATCH", "/v1/connect/links/"+la.ID.String(), map[string]any{"channel_held": false}, 200)
	w.advance(10 * time.Second)
	if ctl.InventoryCalls() == calls {
		t.Fatal("pushes must resume once the mark is cleared")
	}
	cm, _ := w.env.Deps.Platform.Registry.Get(connect.ModuleID)
	where, _ := connect.ListingsForProduct(w.ctx, cm, w.tid, a)
	if len(where) != 2 {
		t.Fatalf("listings %+v", where)
	}
}

// One history policy for every platform: open orders placed before the connection are imported, orders already
// closed before it never are (and stay out when they change later).
func TestConnectHistoryPolicy(t *testing.T) {
	w := newWorld(t)
	tee := w.product("HIST-TEE", 50000, 10)
	daraz := w.connectPlatform(commerce.PlatformDaraz)
	w.settle()
	l := linkFor(t, w.publishTo(daraz, tee), tee)
	open := extID(t, w.simulate(daraz, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1), "placed_days_ago": 5}}))
	closed := extID(t, w.simulate(daraz, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1),
		"placed_days_ago": 5, "status": "delivered"}}))
	w.settle()
	ol := w.orderLinks(daraz)
	if ol[open].State != "imported" || ol[closed].State != "skipped" || ol[closed].SkipReason != "history_closed" || ol[closed].OrderID != nil {
		t.Fatalf("history %+v / %+v", ol[open], ol[closed])
	}
	w.simulate(daraz, map[string]any{"action": "status", "external_order_id": closed, "status": "returned"})
	w.settle()
	if again := w.orderLinks(daraz)[closed]; again.State != "skipped" || again.OrderID != nil {
		t.Fatalf("closed history imported later %+v", again)
	}
}

// connectWith runs the consent round trip with extra start fields.
func (w *world) connectWith(body map[string]any) uuid.UUID {
	w.t.Helper()
	start, cookie := w.startFlow("/v1/connect/connections", body)
	u, _ := url.Parse(start.AuthorizeURL)
	form := u.Query()
	form.Set("decision", "allow")
	form.Set("shop_name", "Settings shop")
	dec := w.env.Do(w.t, "POST", commerce.ConsentPath, "", form.Encode(), "Content-Type", "application/x-www-form-urlencoded")
	testkit.Status(w.t, dec, http.StatusSeeOther)
	cb := w.env.Do(w.t, "GET", pathOf(w.t, dec.Header().Get("Location")), "", nil, "Cookie", cookie)
	back, _ := url.Parse(cb.Header().Get("Location"))
	id, err := uuid.Parse(back.Query().Get("connection"))
	if err != nil {
		w.t.Fatalf("callback %s", back)
	}
	return id
}

// Per-connection platform settings are validated against the platform's profile and reach the adapter (Config) at
// the callback and on every call; account ids keep their case except Shopify shop domains.
func TestConnectPlatformSettingsAndShopIDs(t *testing.T) {
	w := newWorld(t)
	for _, bad := range []map[string]any{{"region": "moon"}, {"no_such_setting": "x"}, {"marketplace_ids": "lowercase-id"}} {
		rec := w.env.Do(t, "POST", "/v1/connect/connections", w.owner, map[string]any{"platform": "amazon", "settings": map[string]any{"platform": bad}})
		if rec.Code != 422 && rec.Code != 400 {
			t.Fatalf("invalid platform setting %v = %d", bad, rec.Code)
		}
	}
	conn := w.connectWith(map[string]any{"platform": "amazon", "settings": map[string]any{"platform": map[string]any{"region": "eu", "marketplace_ids": "A1F83G8C2ARO7P"}}})
	w.settle()
	c := w.conn(conn)
	if c.Settings.Platform["region"] != "eu" || c.Settings.Platform["marketplace_ids"] != "A1F83G8C2ARO7P" {
		t.Fatalf("settings %+v", c.Settings)
	}
	sim := w.env.Deps.Integr.CommerceSimulator()
	if seen, ok := sim.ConfigSeen("amazon", c.ExternalAccountID); !ok || seen.Region != "eu" || seen.Settings["marketplace_ids"] != "A1F83G8C2ARO7P" {
		t.Fatalf("the adapter did not get the settings at connect: %+v", seen)
	}
	w.call("PATCH", "/v1/connect/connections/"+conn.String(), map[string]any{"platform": map[string]any{"region": "na", "marketplace_ids": ""}}, 200)
	w.sync(conn, "orders")
	if seen, _ := sim.ConfigSeen("amazon", c.ExternalAccountID); seen.Region != "na" || seen.Settings["marketplace_ids"] != "" {
		t.Fatalf("the adapter did not get the changed settings: %+v", seen)
	}
	if rec := w.env.Do(t, "PATCH", "/v1/connect/connections/"+conn.String(), w.owner, map[string]any{"platform": map[string]any{"feed_label": "BD"}}); rec.Code != 400 {
		t.Fatalf("another platform's setting = %d", rec.Code)
	}
	shopOf := func() string {
		var s string
		_ = w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
			return tx.QueryRow(w.ctx, `SELECT shop_domain FROM connect.oauth_states ORDER BY created_at DESC, id DESC LIMIT 1`).Scan(&s)
		})
		return s
	}
	w.call("POST", "/v1/connect/connections", map[string]any{"platform": "whop", "shop_domain": "biz_AbCd1234"}, 201)
	if s := shopOf(); s != "biz_AbCd1234" {
		t.Fatalf("whop business id case lost: %q", s)
	}
	w.call("POST", "/v1/connect/connections", map[string]any{"platform": "shopify", "shop_domain": "Dhaka-Threads"}, 201)
	if s := shopOf(); s != "dhaka-threads.myshopify.com" {
		t.Fatalf("shopify domain %q", s)
	}
	if rec := w.env.Do(t, "POST", "/v1/connect/connections", w.owner, map[string]any{"platform": "whop", "shop_domain": "biz with spaces"}); rec.Code != 400 {
		t.Fatalf("account id with spaces = %d", rec.Code)
	}
}
