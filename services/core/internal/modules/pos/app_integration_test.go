package pos_test

import (
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/modules/pos"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// The POS app's offline catalogue (B4): a full sync in pages with the prices, the VAT rate sales applies, the pricing
// terms and the register warehouse's stock; then a delta with the stock that moved; a price event turns a delta into a
// full sync. Branch-scoped like every pos surface.
func TestCatalogueSync(t *testing.T) {
	w := newWorld(t)
	a := w.product("CAT-A", 120_000, 10, w.main.DefaultWarehouseID)
	b := w.product("CAT-B", 50_000, 0, w.main.DefaultWarehouseID)
	reg := w.register(w.owner, w.main, "MIR-1", nil)
	w.env.Clock.Advance(10 * time.Minute)
	path := "/v1/pos/registers/" + reg.ID.String() + "/catalogue"

	sync := func(query string) (pos.Catalogue, []pos.CatalogueItem) {
		t.Helper()
		var items []pos.CatalogueItem
		var first pos.Catalogue
		cursor := ""
		for i := 0; ; i++ {
			q := query + "&limit=1"
			if cursor != "" {
				q += "&cursor=" + url.QueryEscape(cursor)
			}
			page := testkit.JSON[pos.Catalogue](t, w.call("GET", path+"?"+q, w.owner, nil, 200))
			if i == 0 {
				first = page
			}
			items = append(items, page.Data...)
			if page.NextCursor == nil {
				return first, items
			}
			cursor = *page.NextCursor
		}
	}
	full, items := sync("")
	byID := map[uuid.UUID]pos.CatalogueItem{}
	for _, it := range items {
		byID[it.ProductID] = it
	}
	if !full.Full || full.WarehouseID != reg.WarehouseID || full.Currency != "BDT" || !full.AsOf.Equal(w.env.Clock.Now().Add(-2*time.Minute)) ||
		!full.Pricing.VATInclusive || full.MaxOfflineHours != 72 || len(byID) < 2 {
		t.Fatalf("full sync %+v with %d items", full, len(items))
	}
	if it := byID[a]; !it.Sellable || it.PriceMinor != 120_000 || it.Available != qty.Int(10) || it.SKU != "CAT-A" || it.Type != "stockable" ||
		it.TaxRateBP != full.Pricing.EffectiveRateBP(0) {
		t.Fatalf("A in the catalogue %+v (terms %+v)", it, full.Pricing)
	}
	if byID[b].Available != 0 {
		t.Fatalf("B %+v", byID[b])
	}

	// a sale moves A's stock: the delta lists A's availability only, nothing about the rows
	w.open(w.owner, reg, 0)
	w.env.Clock.Advance(5 * time.Minute)
	w.call("POST", "/v1/pos/registers/"+reg.ID.String()+"/sales", w.owner, map[string]any{"client_id": "cat-1", "lines": []any{line(a, 2)},
		"payments": []any{cash(240_000)}}, 201)
	delta := testkit.JSON[pos.Catalogue](t, w.call("GET", path+"?updated_since="+url.QueryEscape(full.AsOf.Format(time.RFC3339Nano)), w.owner, nil, 200))
	if delta.Full || len(delta.Data) != 0 || len(delta.Stock) != 1 || delta.Stock[0].ProductID != a || delta.Stock[0].Available != qty.Int(8) {
		t.Fatalf("delta after a sale %+v", delta)
	}

	// a price event written since: everything again (full)
	since := delta.AsOf
	w.env.Clock.Advance(5 * time.Minute)
	now := w.env.Clock.Now()
	w.call("POST", "/v1/stock/price-events", w.owner, map[string]any{"code": "cat_flash", "name": "Flash", "kind": "flash",
		"starts_at": now.Add(-time.Minute), "ends_at": now.Add(time.Hour), "percent_off_bps": 1000, "scope": "product", "product_id": a}, 201)
	again, items := sync("updated_since=" + url.QueryEscape(since.Format(time.RFC3339Nano)))
	if !again.Full || len(items) < 2 {
		t.Fatalf("after a price event %+v with %d items", again, len(items))
	}
	for _, it := range items {
		if it.ProductID == a && (it.PriceMinor != 108_000 || it.ListPriceMinor != 120_000 || it.ValidUntil == nil || it.EventName != "Flash") {
			t.Fatalf("A during the flash sale %+v", it)
		}
	}

	w.problem("GET", path+"?updated_since=yesterday", w.owner, nil, 400, "validation_failed")
	w.problem("GET", path+"?cursor=bm9wZQ", w.owner, nil, 400, "validation_failed")
	w.problem("GET", path+"?limit=0", w.owner, nil, 400, "validation_failed")
	cashier := w.member("cashier-ctg@counter.test", []string{"cashier"}, w.ctg.ID)
	w.problem("GET", path, cashier, nil, 403, "branch_forbidden")
}

// An offline sale names its session (B4, closing B3's gap): replayed after its shift was counted and closed, it lands
// in that session as late — never in the session open now — and the closed session's expected cash and variance are
// restated with a correcting entry, so the till account holds the sale's cash once. It is priced as it was sold (a
// price event that began in between does not refuse it). A sale outside its session's time, or naming another
// register's session, is refused with a code the app shows the manager.
func TestOfflineSaleReplay(t *testing.T) {
	w := newWorld(t)
	a := w.product("OFF-A", 120_000, 10, w.main.DefaultWarehouseID)
	reg := w.register(w.owner, w.main, "MIR-1", map[string]any{"bkash_merchant_number": "+880 1712-345678",
		"bkash_qr_payload": "00020101021126360014bd.com.bkash0114017123456785204599953030505802BD", "receipt_width_mm": 58})
	if reg.BkashMerchantNumber != "01712345678" || reg.ReceiptWidthMM != 58 || reg.ReceiptOwletlyFooter || reg.BkashQRPayload == "" {
		t.Fatalf("register %+v", reg)
	}
	w.problem("PATCH", "/v1/pos/registers/"+reg.ID.String(), w.owner, map[string]any{"bkash_merchant_number": "12345"}, 400, "validation_failed")
	w.problem("PATCH", "/v1/pos/registers/"+reg.ID.String(), w.owner, map[string]any{"receipt_width_mm": 76}, 400, "validation_failed")
	reg = testkit.JSON[pos.Register](t, w.call("PATCH", "/v1/pos/registers/"+reg.ID.String(), w.owner, map[string]any{"receipt_owletly_footer": true}, 200))
	if !reg.ReceiptOwletlyFooter || reg.BkashMerchantNumber != "01712345678" {
		t.Fatalf("patched register %+v", reg)
	}
	other := w.register(w.owner, w.main, "MIR-2", nil)

	t0 := w.env.Clock.Now()
	s1 := w.open(w.owner, reg, 100_000)
	sales := "/v1/pos/registers/" + reg.ID.String() + "/sales"
	soldAt := t0.Add(30 * time.Minute)
	// the till sold one A for cash while offline; a price event began after it, before the till came back
	w.env.Clock.Set(t0.Add(40 * time.Minute))
	w.call("POST", "/v1/stock/price-events", w.owner, map[string]any{"code": "off_flash", "name": "Flash", "kind": "flash",
		"starts_at": t0.Add(45 * time.Minute), "ends_at": t0.Add(48 * time.Hour), "percent_off_bps": 1000, "scope": "product", "product_id": a}, 201)
	offline := map[string]any{"client_id": "off-1", "session_id": s1.ID, "sold_at": soldAt,
		"lines": []any{map[string]any{"product_id": a, "qty": 1, "unit_price_minor": 120_000}}, "payments": []any{cash(120_000)}}

	// the manager counted the till (the offline sale's cash in it) and closed the shift from another device; a new one opened
	w.env.Clock.Set(t0.Add(time.Hour))
	w.settle()
	till, diff := w.balance("1101"), w.balance("6990")
	w.call("POST", "/v1/pos/sessions/"+s1.ID.String()+"/close", w.owner, map[string]any{"counted_cash_minor": 220_000}, 200)
	w.settle()
	if w.balance("1101")-till != 120_000 { // the close took the uncounted sale's cash as over
		t.Fatalf("till after the close moved %d", w.balance("1101")-till)
	}
	w.env.Clock.Set(t0.Add(3 * time.Hour))
	s2 := w.open(w.owner, reg, 50_000)
	w.env.Clock.Advance(time.Minute)

	// refused: sold after its session closed; sold before the open session opened (no session named); another
	// register's session. Nothing is written.
	late := map[string]any{"client_id": "off-2", "session_id": s1.ID, "sold_at": t0.Add(2 * time.Hour), "lines": []any{line(a, 1)},
		"payments": []any{cash(200_000)}}
	w.problem("POST", sales, w.owner, late, 422, "sold_outside_session")
	w.problem("POST", sales, w.owner, map[string]any{"client_id": "off-3", "sold_at": soldAt, "lines": []any{line(a, 1)},
		"payments": []any{cash(200_000)}}, 422, "sold_outside_session")
	w.problem("POST", "/v1/pos/registers/"+other.ID.String()+"/sales", w.owner, offline, 422, "session_mismatch")
	if n := w.count(`SELECT count(*) FROM pos.sales`); n != 0 {
		t.Fatalf("%d sales after refusals", n)
	}

	// the replay lands in its own (closed) session, priced as it was sold
	sale := testkit.JSON[pos.Sale](t, w.call("POST", sales, w.owner, offline, 201))
	if sale.SessionID != s1.ID || !sale.Late || sale.LateEntryID == nil || !sale.SoldAt.Equal(soldAt) || sale.TotalMinor != 120_000 {
		t.Fatalf("replayed sale %+v", sale)
	}
	again := testkit.JSON[pos.Sale](t, w.call("POST", sales, w.owner, offline, 200))
	if !again.Replayed || again.ID != sale.ID {
		t.Fatalf("second replay %+v", again)
	}
	r1 := testkit.JSON[pos.SessionReport](t, w.call("GET", "/v1/pos/sessions/"+s1.ID.String()+"/report", w.owner, nil, 200))
	if r1.SalesCount != 1 || r1.LateSales != 1 || r1.Cash.ExpectedMinor != 220_000 || r1.VarianceMinor == nil || *r1.VarianceMinor != 0 {
		t.Fatalf("closed session restated %+v", r1)
	}
	r2 := testkit.JSON[pos.SessionReport](t, w.call("GET", "/v1/pos/sessions/"+s2.ID.String()+"/report", w.owner, nil, 200))
	if r2.SalesCount != 0 || r2.Cash.ExpectedMinor != 50_000 {
		t.Fatalf("the open session took the late sale %+v", r2)
	}
	w.settle()
	if got := w.balance("1101") - till; got != 120_000 {
		t.Fatalf("the till account holds %d of the sale, want it once", got)
	}
	if got := w.balance("6990") - diff; got != 0 {
		t.Fatalf("variance account moved %d: the over at the close is given back", got)
	}
	list := testkit.JSON[struct{ Data []pos.Sale }](t, w.call("GET", "/v1/pos/sales?late=true", w.owner, nil, 200))
	if len(list.Data) != 1 || list.Data[0].ID != sale.ID {
		t.Fatalf("late sales %+v", list.Data)
	}
	if ev := w.outbox(pos.EventSaleRecorded); len(ev) != 1 || ev[0]["late"] != true || ev[0]["session_id"] != s1.ID.String() {
		t.Fatalf("pos.sale.recorded %v", ev)
	}
	// pos.session.closed carried the figures of the close; pos.session.restated carries the restated ones (BUG-1334),
	// once per late sale: the replay publishes nothing again
	if ev := w.outbox(pos.EventSessionClosed); len(ev) != 1 || ev[0]["expected_cash_minor"] != float64(100_000) || ev[0]["variance_minor"] != float64(120_000) {
		t.Fatalf("pos.session.closed %v", ev)
	}
	if ev := w.outbox(pos.EventSessionRestated); len(ev) != 1 || ev[0]["session_id"] != s1.ID.String() || ev[0]["sale_id"] != sale.ID.String() ||
		ev[0]["late_cash_minor"] != float64(120_000) || ev[0]["expected_cash_minor"] != float64(220_000) || ev[0]["counted_cash_minor"] != float64(220_000) ||
		ev[0]["variance_minor"] != float64(0) || ev[0]["late_entry_id"] != sale.LateEntryID.String() {
		t.Fatalf("pos.session.restated %v", ev)
	}

	// now, in the open session, the event's price stands: the old price shown is refused
	w.problem("POST", sales, w.owner, map[string]any{"client_id": "on-1", "session_id": s2.ID, "lines": []any{map[string]any{"product_id": a, "qty": 1,
		"unit_price_minor": 120_000}}, "payments": []any{cash(120_000)}}, 422, "price_changed")
	now := testkit.JSON[pos.Sale](t, w.call("POST", sales, w.owner, map[string]any{"client_id": "on-1", "session_id": s2.ID,
		"lines": []any{line(a, 1)}, "payments": []any{cash(108_000)}}, 201))
	if now.SessionID != s2.ID || now.Late || now.TotalMinor != 108_000 {
		t.Fatalf("sale in the open session %+v", now)
	}
}

// The bounds of an offline replay (B4 review): a sale older than max_offline_hours is refused (sold_too_long_ago), so a
// cashier cannot reach back into a long-closed session or a long-ended price; one already recorded is still answered
// when its till sends it again. Only a manager prices a sale at an earlier instant (priced_at: a held sale rung up again
// at the price the customer paid), never after its sold_at nor older than the bound. The till's provisional receipt
// number is kept with the sale, printed on its receipt and finds it (?number=).
func TestOfflineReplayBounds(t *testing.T) {
	w := newWorld(t)
	a := w.product("BND-A", 120_000, 10, w.main.DefaultWarehouseID)
	reg := w.register(w.owner, w.main, "MIR-1", nil)
	cashier := w.member("cashier-bounds@counter.test", []string{"cashier"}, w.main.ID)
	w.member("mgr-bounds@counter.test", []string{"branch_manager"}, w.main.ID)
	w.member("mgr-ctg-bounds@counter.test", []string{"branch_manager"}, w.ctg.ID)
	t0 := w.env.Clock.Now()
	ss := w.open(w.owner, reg, 0)
	sales := "/v1/pos/registers/" + reg.ID.String() + "/sales"
	first := map[string]any{"client_id": "bnd-1", "session_id": ss.ID, "sold_at": t0.Add(time.Minute), "provisional_number": " MIR-1-PK7Q-00001 ",
		"lines": []any{line(a, 1)}, "payments": []any{cash(120_000)}}
	w.env.Clock.Set(t0.Add(2 * time.Minute))
	sale := testkit.JSON[pos.Sale](t, w.call("POST", sales, cashier, first, 201))
	if sale.ProvisionalNumber != "MIR-1-PK7Q-00001" {
		t.Fatalf("provisional number %q", sale.ProvisionalNumber)
	}
	for _, n := range []string{"mir-1-pk7q-00001", sale.Number, sale.OrderNumber} {
		got := testkit.JSON[struct{ Data []pos.Sale }](t, w.call("GET", "/v1/pos/sales?number="+url.QueryEscape(n), w.owner, nil, 200))
		if len(got.Data) != 1 || got.Data[0].ID != sale.ID {
			t.Fatalf("?number=%s found %+v", n, got.Data)
		}
	}
	if got := testkit.JSON[struct{ Data []pos.Sale }](t, w.call("GET", "/v1/pos/sales?number=MIR-1-P0", w.owner, nil, 200)); len(got.Data) != 0 {
		t.Fatalf("a partial number matched %+v", got.Data)
	}
	rc := testkit.JSON[pos.Receipt](t, w.call("GET", "/v1/pos/sales/"+sale.ID.String()+"/receipt", w.owner, nil, 200))
	if rc.ProvisionalNumber != "MIR-1-PK7Q-00001" || rc.Number != sale.Number {
		t.Fatalf("receipt numbers %q / %q", rc.Number, rc.ProvisionalNumber)
	}

	// three days and more later (the session still open): the old sale is refused, the recorded one still answered
	w.env.Clock.Set(t0.Add(80 * time.Hour))
	login := func(email, password string) string { // the tokens of three days ago have expired
		rec := w.call("POST", "/public/v1/identity/auth/login", "", map[string]string{"email": email, "password": password}, 200)
		return testkit.JSON[struct {
			AccessToken string `json:"access_token"`
		}](t, rec).AccessToken
	}
	w.owner, cashier = login("owner@counter.test", "long-enough-pass"), login("cashier-bounds@counter.test", "a-strong-password")
	manager, other := login("mgr-bounds@counter.test", "a-strong-password"), login("mgr-ctg-bounds@counter.test", "a-strong-password")
	old := map[string]any{"client_id": "bnd-2", "session_id": ss.ID, "sold_at": t0.Add(5 * time.Hour), "lines": []any{line(a, 1)},
		"payments": []any{cash(120_000)}}
	w.problem("POST", sales, cashier, old, 422, "sold_too_long_ago")
	if again := testkit.JSON[pos.Sale](t, w.call("POST", sales, cashier, first, 200)); !again.Replayed || again.ID != sale.ID {
		t.Fatalf("the recorded sale sent again %+v", again)
	}
	old["sold_at"] = t0.Add(79 * time.Hour)
	w.call("POST", sales, cashier, old, 201)

	// a flash price began; the manager rings a held sale up again at the price the customer paid then
	now := w.env.Clock.Now()
	w.call("POST", "/v1/stock/price-events", w.owner, map[string]any{"code": "bnd_flash", "name": "Flash", "kind": "flash",
		"starts_at": now.Add(-time.Minute), "ends_at": now.Add(time.Hour), "percent_off_bps": 1000, "scope": "product", "product_id": a}, 201)
	rering := map[string]any{"client_id": "bnd-3", "session_id": ss.ID, "sold_at": now, "priced_at": now.Add(-2 * time.Hour),
		"lines": []any{map[string]any{"product_id": a, "qty": 1, "unit_price_minor": 120_000}}, "payments": []any{cash(120_000)}}
	w.problem("POST", sales, cashier, rering, 403, "priced_at_forbidden")
	rering["priced_at"] = now.Add(time.Minute)
	w.problem("POST", sales, w.owner, rering, 400, "validation_failed")
	rering["priced_at"] = now.Add(-73 * time.Hour)
	w.problem("POST", sales, w.owner, rering, 422, "sold_too_long_ago")
	rering["priced_at"] = now.Add(-2 * time.Hour)
	if got := testkit.JSON[pos.Sale](t, w.call("POST", sales, w.owner, rering, 201)); got.TotalMinor != 120_000 || got.Late {
		t.Fatalf("rung up again at the old price %+v", got)
	}
	// the branch's own manager (scoped to MAIN, holding pos.register.manage) is the one the till lets re-ring at the price
	// paid; a manager of another branch is refused by the branch scope before anything is priced
	rering = map[string]any{"client_id": "bnd-5", "session_id": ss.ID, "sold_at": now, "priced_at": now.Add(-3 * time.Hour),
		"lines": []any{map[string]any{"product_id": a, "qty": 1, "unit_price_minor": 120_000}}, "payments": []any{cash(120_000)}}
	w.problem("POST", sales, other, rering, 403, "branch_forbidden")
	rering["priced_at"] = now.Add(-73 * time.Hour)
	w.problem("POST", sales, manager, rering, 422, "sold_too_long_ago")
	rering["priced_at"] = now.Add(-3 * time.Hour)
	if got := testkit.JSON[pos.Sale](t, w.call("POST", sales, manager, rering, 201)); got.TotalMinor != 120_000 || got.Late {
		t.Fatalf("the branch manager's re-ring at the old price %+v", got)
	}
	// without priced_at the same manager's sale is priced now (the flash price): the earlier price is never implied
	priced := testkit.JSON[pos.Sale](t, w.call("POST", sales, manager, map[string]any{"client_id": "bnd-6", "session_id": ss.ID, "sold_at": now,
		"lines": []any{line(a, 1)}, "payments": []any{cash(120_000)}}, 201))
	if priced.TotalMinor != 108_000 {
		t.Fatalf("priced now %+v", priced)
	}

	// the bound is a setting: one hour
	_, err := w.env.Deps.Settings.Set(w.ctx, &w.tid, pos.ModuleID, map[string]any{"max_offline_hours": 1}, "test")
	must.NoErr(t, err)
	w.problem("POST", sales, cashier, map[string]any{"client_id": "bnd-4", "session_id": ss.ID, "sold_at": now.Add(-2 * time.Hour),
		"lines": []any{line(a, 1)}, "payments": []any{cash(200_000)}}, 422, "sold_too_long_ago")
}

// A back-dated sale is never cheaper than now unless a manager rings it (BUG-1343, BUG-1337): a sale is priced at its
// sold_at, but when a caller without pos.register.manage states a sold_at earlier than now and the sale costs more now
// (a flash price ended, a price raised), it is priced now, in the open session and in a closed one alike. A till that
// showed the old price is refused price_changed and holds the sale (nothing written, nothing restated); the manager's
// own sale keeps its sold_at, and a price that fell since (an Eid price begun after the sale) still takes the sold_at.
func TestBackdatedSaleIsNeverCheaperThanNow(t *testing.T) {
	w := newWorld(t)
	a := w.product("BKD-A", 120_000, 20, w.main.DefaultWarehouseID)
	reg := w.register(w.owner, w.main, "MIR-1", nil)
	cashier := w.member("cashier-backdated@counter.test", []string{"cashier"}, w.main.ID)
	t0 := w.env.Clock.Now()
	ss := w.open(w.owner, reg, 0)
	sales := "/v1/pos/registers/" + reg.ID.String() + "/sales"
	shown := func(price int64) []any {
		return []any{map[string]any{"product_id": a, "qty": 1, "unit_price_minor": price}}
	}
	w.call("POST", "/v1/stock/price-events", w.owner, map[string]any{"code": "bkd_flash", "name": "Flash", "kind": "flash",
		"starts_at": t0.Add(time.Minute), "ends_at": t0.Add(30 * time.Minute), "percent_off_bps": 1000, "scope": "product", "product_id": a}, 201)

	w.env.Clock.Set(t0.Add(10 * time.Minute))
	if s := testkit.JSON[pos.Sale](t, w.call("POST", sales, cashier, map[string]any{"client_id": "bkd-1", "session_id": ss.ID,
		"lines": shown(108_000), "payments": []any{cash(108_000)}}, 201)); s.TotalMinor != 108_000 {
		t.Fatalf("the flash price while it runs %+v", s)
	}

	// the flash price has ended: a cashier's sale stated as sold during it is priced now
	w.env.Clock.Set(t0.Add(40 * time.Minute))
	w.problem("POST", sales, cashier, map[string]any{"client_id": "bkd-2", "session_id": ss.ID, "sold_at": t0.Add(15 * time.Minute),
		"lines": shown(108_000), "payments": []any{cash(108_000)}}, 422, "price_changed")
	if n := w.count(`SELECT count(*) FROM pos.sales`); n != 1 {
		t.Fatalf("%d sales after the refusal", n)
	}
	if s := testkit.JSON[pos.Sale](t, w.call("POST", sales, cashier, map[string]any{"client_id": "bkd-3", "session_id": ss.ID,
		"sold_at": t0.Add(15 * time.Minute), "lines": []any{line(a, 1)}, "payments": []any{cash(120_000)}}, 201)); s.TotalMinor != 120_000 {
		t.Fatalf("a back-dated cashier's sale priced now %+v", s)
	}
	// the manager's (the owner's) offline sale keeps the price it was sold at
	if s := testkit.JSON[pos.Sale](t, w.call("POST", sales, w.owner, map[string]any{"client_id": "bkd-4", "session_id": ss.ID,
		"sold_at": t0.Add(16 * time.Minute), "lines": shown(108_000), "payments": []any{cash(108_000)}}, 201)); s.TotalMinor != 108_000 {
		t.Fatalf("the manager's sale at its sold_at %+v", s)
	}

	// into the closed session: refused the same way, and the session is not restated
	w.env.Clock.Set(t0.Add(50 * time.Minute))
	w.call("POST", "/v1/pos/sessions/"+ss.ID.String()+"/close", w.owner, map[string]any{"counted_cash_minor": 336_000}, 200)
	w.env.Clock.Set(t0.Add(55 * time.Minute))
	w.problem("POST", sales, cashier, map[string]any{"client_id": "bkd-5", "session_id": ss.ID, "sold_at": t0.Add(20 * time.Minute),
		"lines": shown(108_000), "payments": []any{cash(108_000)}}, 422, "price_changed")
	if ev := w.outbox(pos.EventSessionRestated); len(ev) != 0 {
		t.Fatalf("a refused late sale restated the session %v", ev)
	}

	// a price that fell after the sale (an Eid price begun since): the cashier's replay takes the price it was sold at
	w.env.Clock.Set(t0.Add(70 * time.Minute))
	s2 := w.open(w.owner, reg, 0)
	w.env.Clock.Set(t0.Add(80 * time.Minute))
	w.call("POST", "/v1/stock/price-events", w.owner, map[string]any{"code": "bkd_eid", "name": "Eid", "kind": "festival",
		"starts_at": t0.Add(81 * time.Minute), "ends_at": t0.Add(48 * time.Hour), "percent_off_bps": 2000, "scope": "product", "product_id": a}, 201)
	w.env.Clock.Set(t0.Add(90 * time.Minute))
	if s := testkit.JSON[pos.Sale](t, w.call("POST", sales, cashier, map[string]any{"client_id": "bkd-6", "session_id": s2.ID,
		"sold_at": t0.Add(75 * time.Minute), "lines": shown(120_000), "payments": []any{cash(120_000)}}, 201)); s.TotalMinor != 120_000 {
		t.Fatalf("a replay priced at its sold_at when the price fell since %+v", s)
	}
}
