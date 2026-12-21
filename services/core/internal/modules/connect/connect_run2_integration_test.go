package connect_test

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
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/vault"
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

// App credential extras (public, and secret ones from OWLETLY_CONNECT_* variables, sealed) never reach the audit log.
func TestConnectAppCredentialExtras(t *testing.T) {
	w := newWorld(t)
	t.Setenv("OWLETLY_CONNECT_AMZ_SECRET", "amazon-lwa-secret-value-9876")
	t.Setenv("OWLETLY_CONNECT_AMZ_EXTRA", "very-secret-extra-value-5555")
	res, err := w.env.Deps.Platform.Registry.Invoke(w.ctx, module.ActionCall{Key: connect.ActionSetAppCreds, Confirm: true,
		Input: []byte(`{"platform":"amazon","client_id":"amzn1.application-oa2-client.x","client_secret_env":"OWLETLY_CONNECT_AMZ_SECRET",
			"extra":{"application_id":"amzn1.sp.solution.abc","pii_role":"false"},"extra_secret_env":{"aws_secret":"OWLETLY_CONNECT_AMZ_EXTRA"}}`),
		Actor: audit.System("test")}, w.env.Deps.Audit)
	if err != nil {
		t.Fatal(err)
	}
	m := res.(map[string]any)
	if b, _ := json.Marshal(m["extra"]); !strings.Contains(string(b), "amzn1.sp.solution.abc") || strings.Contains(string(b), "very-secret") {
		t.Fatalf("result %v", m)
	}
	var row struct {
		extra, sealed string
	}
	_ = w.env.DB.InPlatformReadTx(w.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT extra::text, sealed_extra FROM connect.app_credentials WHERE platform='amazon'`).Scan(&row.extra, &row.sealed)
	})
	if !strings.Contains(row.extra, "amzn1.sp.solution.abc") || !strings.HasPrefix(row.sealed, "owv1.") || strings.Contains(row.sealed, "very-secret") ||
		strings.Contains(row.extra, "very-secret") {
		t.Fatalf("stored %+v", row)
	}
	var auditBlob string
	_ = w.env.DB.InPlatformReadTx(w.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT coalesce(string_agg(coalesce(before::text,'')||coalesce(after::text,''), ' '),'') FROM platform.audit_log`).Scan(&auditBlob)
	})
	if strings.Contains(auditBlob, "very-secret-extra") || strings.Contains(auditBlob, "amazon-lwa-secret") {
		t.Fatal("a secret reached the audit log")
	}
	// a later call without extras keeps them; "" removes a public one
	if _, err := w.env.Deps.Platform.Registry.Invoke(w.ctx, module.ActionCall{Key: connect.ActionSetAppCreds, Confirm: true,
		Input: []byte(`{"platform":"amazon","client_id":"amzn1.application-oa2-client.x","extra":{"pii_role":""}}`), Actor: audit.System("test")}, nil); err != nil {
		t.Fatal(err)
	}
	_ = w.env.DB.InPlatformReadTx(w.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT extra::text, sealed_extra FROM connect.app_credentials WHERE platform='amazon'`).Scan(&row.extra, &row.sealed)
	})
	if strings.Contains(row.extra, "pii_role") || !strings.Contains(row.extra, "application_id") || row.sealed == "" {
		t.Fatalf("merged %+v", row)
	}
	if _, err := w.env.Deps.Platform.Registry.Invoke(w.ctx, module.ActionCall{Key: connect.ActionSetAppCreds, Confirm: true,
		Input: []byte(`{"platform":"amazon","client_id":"x","extra_secret_env":{"k":"HOME"}}`), Actor: audit.System("test")}, nil); err == nil {
		t.Fatal("arbitrary environment variables must not be readable")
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
