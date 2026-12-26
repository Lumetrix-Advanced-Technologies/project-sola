package stock_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// B7 end to end through the API and the Catalog port: with the flag off branch prices and branch promotions are
// refused and a quote for a branch is the workspace's; with it on a branch price overrides the product's price at
// its branch only, a promotion limited to a branch applies there and nowhere else (never to an online quote),
// overlapping promotions conflict only where their branches meet, and the till's catalogue feed prices the register's
// branch and asks for a full sync when one of its prices changes. Switching the flag off again stops applying them.
func TestBranchPricesAndPromotions(t *testing.T) {
	h := newHarness(t)
	ctg := h.ctgBranch(t)
	syl := call[stock.Branch](t, h, "POST", "/v1/stock/branches", h.owner, map[string]any{"code": "SYL", "name": "Sylhet"}, 201)
	mainBranch := contracts.DefaultBranchID(h.env.Tenant)
	p := h.product(t, "BP-PANJ", 2450, nil)
	pricePath := "/v1/stock/branches/" + ctg.ID.String() + "/prices/" + p.ID.String()
	quote := func(branch *uuid.UUID) contracts.Quote {
		t.Helper()
		path := "/v1/stock/quote?product_id=" + p.ID.String()
		if branch != nil {
			path += "&branch_id=" + branch.String()
		}
		return call[contracts.Quote](t, h, "GET", path, h.owner, nil, 200)
	}
	start := h.env.Clock.Now().Add(-time.Hour)
	promo := map[string]any{"code": "ctg_opening", "name": "CTG opening week", "kind": "flash", "scope": "all", "percent_off_bps": 2000,
		"starts_at": start, "ends_at": start.Add(7 * 24 * time.Hour), "branch_ids": []uuid.UUID{ctg.ID}}

	// flag off (the default)
	problem(t, h, "PUT", pricePath, h.owner, map[string]any{"price_minor": 199000}, 403, "feature_disabled")
	problem(t, h, "GET", "/v1/stock/branch-prices", h.owner, nil, 403, "feature_disabled")
	problem(t, h, "POST", "/v1/stock/price-events", h.owner, promo, 403, "feature_disabled")
	if q := quote(&ctg.ID); q.Price.Minor != 245000 || q.BranchID != nil {
		t.Fatalf("flag off: CTG quote %+v", q)
	}

	h.setFlag(t, stock.FlagBranchPricing, true)
	problem(t, h, "PUT", pricePath, h.owner, map[string]any{}, 400, "")
	bp := call[stock.BranchPrice](t, h, "PUT", pricePath, h.owner, map[string]any{"price_minor": 199000}, 200)
	if bp.BranchID != ctg.ID || bp.ProductID != p.ID || bp.PriceMinor != 199000 || bp.Currency != "BDT" || bp.Version != 1 {
		t.Fatalf("branch price %+v", bp)
	}
	if bp2 := call[stock.BranchPrice](t, h, "PUT", pricePath, h.owner, map[string]any{"price_minor": 205000, "version": 1}, 200); bp2.ID != bp.ID || bp2.Version != 2 {
		t.Fatalf("replaced branch price %+v", bp2)
	}
	problem(t, h, "PUT", pricePath, h.owner, map[string]any{"price_minor": 1, "version": 1}, 409, "version_conflict")
	call[stock.BranchPrice](t, h, "PUT", pricePath, h.owner, map[string]any{"price_minor": 199000}, 200)
	if q := quote(&ctg.ID); q.Price.Minor != 199000 || q.ListPrice.Minor != 199000 || q.Rule != contracts.RuleBase || q.BranchID == nil || *q.BranchID != ctg.ID {
		t.Fatalf("CTG quote %+v", q)
	}
	if q := quote(&syl.ID); q.Price.Minor != 245000 {
		t.Fatalf("SYL (no branch price) quote %+v", q)
	}
	if q := quote(nil); q.Price.Minor != 245000 || q.BranchID != nil {
		t.Fatalf("online quote %+v", q)
	}
	cat := h.catalog(t)
	if bq, ok := cat.(contracts.BranchQuoter); !ok {
		t.Fatal("the Catalog port is not a BranchQuoter")
	} else if q, err := bq.QuoteBranchPrice(ctx, h.env.Tenant, p.ID, &ctg.ID, time.Time{}); err != nil || q.Price.Minor != 199000 {
		t.Fatalf("port quote at CTG %+v %v", q, err)
	}
	if q, err := contracts.QuoteAt(ctx, cat, h.env.Tenant, p.ID, nil, time.Time{}); err != nil || q.Price.Minor != 245000 {
		t.Fatalf("QuoteAt without a branch %+v %v", q, err)
	}
	if ps := call[pageOf[stock.BranchPrice]](t, h, "GET", "/v1/stock/branch-prices?product_id="+p.ID.String(), h.owner, nil, 200); len(ps.Data) != 1 {
		t.Fatalf("branch prices %+v", ps.Data)
	}

	// a promotion limited to CTG: on CTG's price there, nowhere else
	ev := call[stock.PriceEvent](t, h, "POST", "/v1/stock/price-events", h.owner, promo, 201)
	if len(ev.BranchIDs) != 1 || ev.BranchIDs[0] != ctg.ID {
		t.Fatalf("branch promotion %+v", ev)
	}
	if q := quote(&ctg.ID); q.Price.Minor != 159200 || q.Rule != "event:ctg_opening" {
		t.Fatalf("CTG promotion quote %+v", q)
	}
	if q := quote(&syl.ID); q.Price.Minor != 245000 {
		t.Fatalf("SYL quote under CTG's promotion %+v", q)
	}
	if q := quote(nil); q.Price.Minor != 245000 || q.Rule != contracts.RuleBase {
		t.Fatalf("online quote under CTG's promotion %+v", q)
	}
	// the same target and priority: refused where the branches meet, accepted elsewhere and workspace-wide
	clash := map[string]any{"code": "ctg_syl", "name": "Two outlets", "kind": "flash", "scope": "all", "percent_off_bps": 500,
		"starts_at": start, "ends_at": start.Add(24 * time.Hour), "branch_ids": []uuid.UUID{syl.ID, ctg.ID}}
	problem(t, h, "POST", "/v1/stock/price-events", h.owner, clash, 409, "price_event_overlap")
	clash["branch_ids"] = []uuid.UUID{syl.ID}
	sylEv := call[stock.PriceEvent](t, h, "POST", "/v1/stock/price-events", h.owner, clash, 201)
	problem(t, h, "PATCH", "/v1/stock/price-events/"+sylEv.ID.String(), h.owner, map[string]any{"branch_ids": []uuid.UUID{ctg.ID}}, 409, "price_event_overlap")
	wide := call[stock.PriceEvent](t, h, "POST", "/v1/stock/price-events", h.owner, map[string]any{"code": "eid_all", "name": "Eid", "kind": "festival",
		"scope": "all", "percent_off_bps": 1000, "starts_at": start, "ends_at": start.Add(24 * time.Hour)}, 201)
	if q := quote(&ctg.ID); q.Rule != "event:ctg_opening" { // same priority and scope: the branch's own wins there
		t.Fatalf("CTG under a workspace-wide event %+v", q)
	}
	if q := quote(nil); q.Rule != "event:eid_all" || q.Price.Minor != 220500 {
		t.Fatalf("online under the workspace-wide event %+v", q)
	}
	if es := call[pageOf[stock.PriceEvent]](t, h, "GET", "/v1/stock/price-events?branch_id="+ctg.ID.String(), h.owner, nil, 200); len(es.Data) != 2 {
		t.Fatalf("events at CTG %+v, want its own and the workspace-wide one", es.Data)
	}
	problem(t, h, "POST", "/v1/stock/price-events", h.owner, map[string]any{"code": "ghost", "name": "Ghost", "kind": "flash", "scope": "all",
		"percent_off_bps": 500, "starts_at": start, "ends_at": start.Add(time.Hour), "branch_ids": []uuid.UUID{uuid.New()}}, 400, "")

	// the till's feed prices the register's branch, and a branch price change asks for a full sync
	feed := cat.(contracts.CatalogFeed)
	page, err := feed.CatalogChanges(ctx, h.env.Tenant, contracts.CatalogChangesRequest{WarehouseID: *ctg.DefaultWarehouseID, BranchID: &ctg.ID})
	must.NoErr(t, err)
	var item *contracts.CatalogItem
	for i := range page.Items {
		if page.Items[i].Product.ID == p.ID {
			item = &page.Items[i]
		}
	}
	if item == nil || item.Quote.Price.Minor != 159200 {
		t.Fatalf("feed item at CTG %+v", item)
	}
	since := h.env.Clock.Now()
	h.env.Clock.Advance(time.Minute)
	delta := func(branch *uuid.UUID) bool {
		t.Helper()
		page, err := feed.CatalogChanges(ctx, h.env.Tenant, contracts.CatalogChangesRequest{WarehouseID: *ctg.DefaultWarehouseID, BranchID: branch,
			Since: &since})
		must.NoErr(t, err)
		return page.PricingChanged
	}
	if delta(&ctg.ID) {
		t.Fatal("pricing changed with nothing written")
	}
	call[stock.BranchPrice](t, h, "PUT", pricePath, h.owner, map[string]any{"price_minor": 189000}, 200)
	if !delta(&ctg.ID) || delta(&syl.ID) {
		t.Fatal("a CTG price change: CTG's feed must resync, SYL's need not")
	}

	// removing the branch price restores the product's price there
	rec := h.env.Do(t, "DELETE", pricePath, h.owner, nil)
	if rec.Code != 204 {
		t.Fatalf("delete branch price = %d %s", rec.Code, rec.Body)
	}
	if rec := h.env.Do(t, "DELETE", pricePath, h.owner, nil); rec.Code != 204 { // idempotent
		t.Fatalf("second delete = %d", rec.Code)
	}
	if q := quote(&ctg.ID); q.ListPrice.Minor != 245000 || q.Price.Minor != 196000 {
		t.Fatalf("CTG after the price was removed %+v", q)
	}
	changes := map[string]int{}
	for _, e := range h.outbox(t, stock.EvtPriceRuleChanged) {
		if e["kind"] == "branch_price" {
			changes[e["change"].(string)]++
		}
	}
	if changes["created"] != 1 || changes["updated"] != 3 || changes["deleted"] != 1 {
		t.Fatalf("branch price events %v", changes)
	}

	// flag off again: branch prices and promotions are kept but no quote applies them
	call[stock.BranchPrice](t, h, "PUT", pricePath, h.owner, map[string]any{"price_minor": 150000}, 200)
	h.env.Clock.Advance(time.Minute)
	since = h.env.Clock.Now()
	h.env.Clock.Advance(time.Minute)
	if delta(&ctg.ID) || delta(nil) {
		t.Fatal("pricing changed with nothing written")
	}
	h.setFlag(t, stock.FlagBranchPricing, false)
	// the switch moves prices without a row changing: every till's next delta resyncs, with or without a branch
	if !delta(&ctg.ID) || !delta(nil) {
		t.Fatal("branch pricing switched off: the feed must ask for a full sync")
	}
	h.env.Clock.Advance(time.Minute)
	since = h.env.Clock.Now()
	h.env.Clock.Advance(time.Minute)
	if delta(&ctg.ID) {
		t.Fatal("pricing changed again after the switch was synced")
	}
	if q := quote(&ctg.ID); q.Price.Minor != 220500 || q.Rule != "event:eid_all" || q.BranchID != nil {
		t.Fatalf("flag off again: CTG quote %+v", q)
	}
	// a branch promotion can still be renamed or ended while the flag is off
	call[stock.PriceEvent](t, h, "PATCH", "/v1/stock/price-events/"+ev.ID.String(), h.owner, map[string]any{"name": "CTG opening (ended)"}, 200)
	problem(t, h, "PATCH", "/v1/stock/price-events/"+wide.ID.String(), h.owner, map[string]any{"branch_ids": []uuid.UUID{mainBranch}}, 403, "feature_disabled")
	h.env.Clock.Advance(time.Minute)
	since = h.env.Clock.Now()
	h.env.Clock.Advance(time.Minute)
	h.setFlag(t, stock.FlagBranchPricing, true)
	if !delta(&ctg.ID) {
		t.Fatal("branch pricing switched on again: the feed must ask for a full sync")
	}

	// a branch price is per sellable product: a template with variants never takes one (no inheritance to variants)
	tpl := h.product(t, "BP-TPL", 1000, map[string]any{"variants": []map[string]any{{"attributes": map[string]string{"size": "M"}}}})
	problem(t, h, "PUT", "/v1/stock/branches/"+ctg.ID.String()+"/prices/"+tpl.ID.String(), h.owner, map[string]any{"price_minor": 900}, 422, "variant_required")
}

// Branch scope (B2) on prices: a branch manager sets and removes their own branch's prices, not another's, and writes
// their branch's promotions (stock.branch_price.manage); the workspace's prices and workspace-wide price events stay out
// of reach (rbac denies stock.pricing.manage), as does a promotion for another branch; a cashier reads their branch's prices and nothing else; a scoped reader sees the workspace-wide
// events and their branches' own.
func TestBranchPricingScope(t *testing.T) {
	h := newHarness(t)
	h.setFlag(t, stock.FlagBranchPricing, true)
	ctg := h.ctgBranch(t)
	mainBranch := contracts.DefaultBranchID(h.env.Tenant)
	p := h.product(t, "BP-SCOPE", 1000, nil)
	mgr := h.env.BranchToken(t, []string{"branch_manager"}, ctg.ID)
	cashier := h.env.BranchToken(t, []string{"cashier"}, ctg.ID)
	ctgPath := "/v1/stock/branches/" + ctg.ID.String() + "/prices/" + p.ID.String()
	mainPath := "/v1/stock/branches/" + mainBranch.String() + "/prices/" + p.ID.String()

	call[stock.BranchPrice](t, h, "PUT", ctgPath, mgr, map[string]any{"price_minor": 90000}, 200)
	problem(t, h, "PUT", mainPath, mgr, map[string]any{"price_minor": 90000}, 403, "branch_forbidden")
	call[stock.BranchPrice](t, h, "PUT", mainPath, h.owner, map[string]any{"price_minor": 95000}, 200)
	problem(t, h, "DELETE", mainPath, mgr, nil, 403, "branch_forbidden")
	problem(t, h, "PUT", ctgPath, cashier, map[string]any{"price_minor": 1}, 403, "")
	if ps := call[pageOf[stock.BranchPrice]](t, h, "GET", "/v1/stock/branch-prices", cashier, nil, 200); len(ps.Data) != 1 || ps.Data[0].BranchID != ctg.ID {
		t.Fatalf("cashier sees branch prices %+v", ps.Data)
	}
	problem(t, h, "GET", "/v1/stock/branch-prices?branch_id="+mainBranch.String(), cashier, nil, 403, "branch_forbidden")

	start := h.env.Clock.Now()
	ev := func(code string, branches ...uuid.UUID) map[string]any {
		return map[string]any{"code": code, "name": code, "kind": "flash", "scope": "all", "percent_off_bps": 500, "starts_at": start,
			"ends_at": start.Add(time.Hour), "priority": len(code), "branch_ids": branches}
	}
	// the branch manager writes their branch's promotions (stock.branch_price.manage), never a workspace-wide event
	// (stock.pricing.manage, which rbac denies them) nor another branch's
	mine := call[stock.PriceEvent](t, h, "POST", "/v1/stock/price-events", mgr, ev("mine", ctg.ID), 201)
	problem(t, h, "POST", "/v1/stock/price-events", mgr, ev("all_mine"), 403, "permission_denied")
	problem(t, h, "POST", "/v1/stock/price-events", mgr, ev("theirs", mainBranch), 403, "branch_forbidden")
	call[stock.PriceEvent](t, h, "PATCH", "/v1/stock/price-events/"+mine.ID.String(), mgr, map[string]any{"name": "Mine (renamed)"}, 200)
	problem(t, h, "PATCH", "/v1/stock/price-events/"+mine.ID.String(), mgr, map[string]any{"branch_ids": []uuid.UUID{}}, 403, "permission_denied")
	problem(t, h, "PATCH", "/v1/stock/price-events/"+mine.ID.String(), mgr, map[string]any{"branch_ids": []uuid.UUID{ctg.ID, mainBranch}}, 403, "branch_forbidden")
	if rec := h.env.Do(t, "DELETE", "/v1/stock/price-events/"+mine.ID.String(), mgr, nil); rec.Code != 204 {
		t.Fatalf("branch manager deletes their promotion = %d %s", rec.Code, rec.Body)
	}
	problem(t, h, "POST", "/v1/stock/price-events", cashier, ev("till", ctg.ID), 403, "permission_denied")
	call[stock.PriceEvent](t, h, "POST", "/v1/stock/price-events", h.owner, ev("ctg_only", ctg.ID), 201)
	mainEv := call[stock.PriceEvent](t, h, "POST", "/v1/stock/price-events", h.owner, ev("main_only", mainBranch), 201)
	everyone := call[stock.PriceEvent](t, h, "POST", "/v1/stock/price-events", h.owner, ev("everyone"), 201)
	problem(t, h, "PATCH", "/v1/stock/price-events/"+everyone.ID.String(), mgr, map[string]any{"name": "Hijacked"}, 403, "permission_denied")
	problem(t, h, "DELETE", "/v1/stock/price-events/"+everyone.ID.String(), mgr, nil, 403, "permission_denied")
	problem(t, h, "PATCH", "/v1/stock/price-events/"+mainEv.ID.String(), mgr, map[string]any{"name": "Hijacked"}, 403, "branch_forbidden")
	if es := call[pageOf[stock.PriceEvent]](t, h, "GET", "/v1/stock/price-events", cashier, nil, 200); len(es.Data) != 2 {
		t.Fatalf("cashier sees %d events, want CTG's and the workspace-wide one", len(es.Data))
	}
	problem(t, h, "GET", "/v1/stock/price-events/"+mainEv.ID.String(), cashier, nil, 403, "branch_forbidden")
}

// TestCatalogueWorkspacePricesScope (review fix of B7): a product's price fields and the category tree are the
// workspace's prices at every branch and online, so writing them needs stock.pricing.manage and a caller who sees
// every branch, like a workspace-wide price event. A CTG branch manager (stock.product.manage through stock.*, rbac
// denies stock.pricing.manage) still edits a product's other fields and adds a variant that inherits its template's
// price, but is refused a list price, the season rules, the off-season price or the category, by PATCH, create,
// import or a priced variant (403 permission_denied); a CTG-scoped warehouse member, who holds stock.pricing.manage,
// is refused the same (403 branch_forbidden); an unscoped branch manager too (permission_denied).
func TestCatalogueWorkspacePricesScope(t *testing.T) {
	h := newHarness(t)
	ctg := h.ctgBranch(t)
	mgr := h.env.BranchToken(t, []string{"branch_manager"}, ctg.ID)
	whs := h.env.BranchToken(t, []string{"warehouse"}, ctg.ID)
	anyBranchMgr := h.env.Token(t, "branch_manager")
	cat := call[stock.Category](t, h, "POST", "/v1/stock/categories", h.owner, map[string]any{"code": "eid", "name": "Eid"}, 201)
	parent := call[stock.Category](t, h, "POST", "/v1/stock/categories", h.owner, map[string]any{"code": "festive", "name": "Festive"}, 201)
	p := h.product(t, "WS-PRICE", 1000, nil)
	tmpl := h.product(t, "WS-TMPL", 2000, map[string]any{"variants": []map[string]any{{"attributes": map[string]string{"size": "M"}}}})
	path := "/v1/stock/products/" + p.ID.String()

	priced := []map[string]any{
		{"list_price_minor": 1},
		{"off_season_price_minor": 50000},
		{"is_seasonal": true, "active_months": []int{4, 5}},
		{"off_season_behavior": "hide"},
		{"category_id": cat.ID},
	}
	for _, body := range priced {
		problem(t, h, "PATCH", path, mgr, body, 403, "permission_denied")
		problem(t, h, "PATCH", path, anyBranchMgr, body, 403, "permission_denied")
		problem(t, h, "PATCH", path, whs, body, 403, "branch_forbidden")
	}
	newProduct := map[string]any{"sku": "WS-NEW", "name": "New", "list_price_minor": 100}
	problem(t, h, "POST", "/v1/stock/products", mgr, newProduct, 403, "permission_denied")
	problem(t, h, "POST", "/v1/stock/products", whs, newProduct, 403, "branch_forbidden")
	problem(t, h, "POST", "/v1/stock/products/"+tmpl.ID.String()+"/variants", mgr,
		map[string]any{"attributes": map[string]string{"size": "XL"}, "list_price_minor": 1}, 403, "permission_denied")
	problem(t, h, "PATCH", "/v1/stock/categories/"+cat.ID.String(), mgr, map[string]any{"parent_id": parent.ID}, 403, "permission_denied")
	problem(t, h, "PATCH", "/v1/stock/categories/"+cat.ID.String(), whs, map[string]any{"parent_id": parent.ID}, 403, "branch_forbidden")

	// an import reports the refused rows and changes nothing of them: a new product, a changed price; an unchanged
	// price with a new name is fine
	res := call[stock.ImportResult](t, h, "POST", "/v1/stock/products/import", mgr, map[string]any{"update_existing": true,
		"products": []map[string]any{
			{"sku": "WS-IMP", "name": "Imported", "list_price_minor": 100},
			{"sku": "WS-PRICE", "name": p.Name, "list_price_minor": 1},
			{"sku": "WS-PRICE", "name": "Renamed by import", "list_price_minor": p.ListPriceMinor},
		}}, 200)
	if res.Created != 0 || res.Updated != 1 || res.Failed != 2 || res.Rows[0].Code != "permission_denied" || res.Rows[1].Code != "permission_denied" {
		t.Fatalf("branch manager's import = %+v", res)
	}

	// what is not a price stays the branch manager's
	got := call[stock.ProductDetail](t, h, "PATCH", path, mgr, map[string]any{"name": "Renamed", "list_price_minor": p.ListPriceMinor}, 200)
	if got.Name != "Renamed" || got.ListPriceMinor != 100000 || got.CategoryID != nil || got.IsSeasonal {
		t.Fatalf("after the refusals the product is %+v", got.Product)
	}
	v := call[stock.Product](t, h, "POST", "/v1/stock/products/"+tmpl.ID.String()+"/variants", mgr,
		map[string]any{"attributes": map[string]string{"size": "L"}}, 201)
	if v.ListPriceMinor != tmpl.ListPriceMinor {
		t.Fatalf("variant price %d, want the template's %d", v.ListPriceMinor, tmpl.ListPriceMinor)
	}
	call[stock.Category](t, h, "PATCH", "/v1/stock/categories/"+cat.ID.String(), mgr, map[string]any{"name": "Eid ul-Fitr"}, 200)

	// the owner and an unscoped warehouse member price the catalogue
	call[stock.ProductDetail](t, h, "PATCH", path, h.owner, map[string]any{"list_price_minor": 90000, "category_id": cat.ID}, 200)
	call[stock.ProductDetail](t, h, "PATCH", path, h.env.Token(t, "warehouse"), map[string]any{"off_season_price_minor": 50000}, 200)
	call[stock.Category](t, h, "PATCH", "/v1/stock/categories/"+cat.ID.String(), h.owner, map[string]any{"parent_id": parent.ID}, 200)
}
