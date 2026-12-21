package stock_test

import (
	"context"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// fakeWorkspace stands in for identity's contracts.Workspace (embedded: a new method panics instead of compiling
// silently). err makes Profile fail (identity unreachable).
type fakeWorkspace struct {
	contracts.Workspace
	country, currency string
	err               error
}

func (f fakeWorkspace) Profile(_ context.Context, tenantID uuid.UUID) (contracts.WorkspaceProfile, error) {
	if f.err != nil {
		return contracts.WorkspaceProfile{}, f.err
	}
	return contracts.WorkspaceProfile{TenantID: tenantID, Country: f.country, Currency: f.currency,
		Pack: countrypack.ForTenant(f.country, f.currency)}, nil
}

// BUG-0490: a product created without a currency was BDT whatever the workspace, so an Australian merchant's
// checkout orders and card payments were in BDT (the e2e worked around it with explicit AUD products, D-491).
// Products, imports, channel-imported products, price events and purchase orders that name no currency now take the
// workspace's operating currency; variants keep their template's; an explicit currency still wins.
func TestNewRecordsTakeTheWorkspaceCurrency(t *testing.T) {
	t.Run("international workspace", func(t *testing.T) {
		h := newHarness(t)
		ports.Replace[contracts.Workspace](h.env.Deps.Ports, fakeWorkspace{country: "AU", currency: "AUD"})

		tee := h.product(t, "AU-TEE", 45, map[string]any{"variants": []map[string]any{{"attributes": map[string]string{"size": "M"}}}})
		if tee.Currency != "AUD" || len(tee.Variants) != 1 || tee.Variants[0].Currency != "AUD" || tee.Quote.Price.Currency != "AUD" {
			t.Fatalf("AU product without a currency: %s %+v quote %+v", tee.Currency, tee.Variants, tee.Quote)
		}
		l := call[stock.Product](t, h, "POST", "/v1/stock/products/"+tee.ID.String()+"/variants", h.owner,
			map[string]any{"attributes": map[string]string{"size": "L"}}, 201)
		if l.Currency != "AUD" {
			t.Fatalf("added variant: %s", l.Currency)
		}
		usd := h.product(t, "AU-USD", 10, map[string]any{"currency": "usd"})
		if usd.Currency != "USD" {
			t.Fatalf("explicit currency: %s", usd.Currency)
		}

		// bulk import and the catalog port (connect channel imports) default the same way
		res := call[stock.ImportResult](t, h, "POST", "/v1/stock/products/import", h.owner, map[string]any{"products": []map[string]any{
			{"sku": "AU-IMP-1", "name": "Imported row", "list_price_minor": 2000}}}, 200)
		if res.Created != 1 || res.Rows[0].ID == nil {
			t.Fatalf("import: %+v", res)
		}
		if imp := call[stock.ProductDetail](t, h, "GET", "/v1/stock/products/"+res.Rows[0].ID.String(), h.owner, nil, 200); imp.Currency != "AUD" {
			t.Fatalf("imported product: %s", imp.Currency)
		}
		cp, err := h.catalog(t).CreateProduct(ctx, h.env.Tenant, contracts.NewProduct{SKU: "AU-SHOP-1", Name: "Shop listing",
			BasePrice: money.Amount{Minor: 1500}})
		if err != nil || cp.BasePrice.Currency != "AUD" {
			t.Fatalf("catalog port product: %+v %v", cp.BasePrice, err)
		}

		// price events: a product's fixed price is in that product's currency (else it never applies), a store-wide
		// one in the workspace's
		at := time.Date(2027, 3, 1, 4, 0, 0, 0, time.UTC)
		ev := func(code string, extra map[string]any) stock.PriceEvent {
			body := map[string]any{"code": code, "name": code, "kind": "flash", "starts_at": at.Add(-time.Hour), "ends_at": at.Add(time.Hour)}
			for k, v := range extra {
				body[k] = v
			}
			return call[stock.PriceEvent](t, h, "POST", "/v1/stock/price-events", h.owner, body, 201)
		}
		if e := ev("au_flash", map[string]any{"price_minor": 3900, "product_id": tee.ID, "priority": 20}); e.Currency != "AUD" {
			t.Fatalf("product event: %s", e.Currency)
		}
		if e := ev("usd_flash", map[string]any{"price_minor": 900, "product_id": usd.ID, "priority": 20}); e.Currency != "USD" {
			t.Fatalf("event of a USD product: %s", e.Currency)
		}
		if e := ev("au_sale", map[string]any{"percent_off_bps": 1000, "priority": 5}); e.Currency != "AUD" || e.Scope != stock.ScopeAll {
			t.Fatalf("store-wide event: %s %s", e.Currency, e.Scope)
		}
		quote := func(id uuid.UUID) contracts.Quote {
			return call[contracts.Quote](t, h, "GET", "/v1/stock/quote?product_id="+id.String()+"&at="+url.QueryEscape(at.Format(time.RFC3339)),
				h.owner, nil, 200)
		}
		if q := quote(tee.Variants[0].ID); q.Rule != "event:au_flash" || q.Price != money.New(3900, "AUD") {
			t.Fatalf("AUD flash price not applied: %+v", q)
		}
		if q := quote(usd.ID); q.Rule != "event:usd_flash" || q.Price != money.New(900, "USD") {
			t.Fatalf("USD flash price not applied: %+v", q)
		}

		// a purchase order without a currency is in the workspace's, so its AUD lines are accepted
		po := call[stock.PurchaseOrder](t, h, "POST", "/v1/stock/purchase-orders", h.owner, map[string]any{"vendor_name": "Sydney Supplies",
			"lines": []map[string]any{{"product_id": tee.Variants[0].ID, "qty": 5, "unit_cost_minor": 2000}}}, 201)
		if po.Currency != "AUD" || po.TotalMinor != 10000 {
			t.Fatalf("AU purchase order: %+v", po)
		}
	})

	t.Run("Bangladesh stays BDT", func(t *testing.T) {
		h := newHarness(t)
		ports.Replace[contracts.Workspace](h.env.Deps.Ports, fakeWorkspace{country: "BD", currency: "BDT"})
		p := h.product(t, "BD-PNJ", 2450, nil)
		po := call[stock.PurchaseOrder](t, h, "POST", "/v1/stock/purchase-orders", h.owner, map[string]any{"vendor_name": "Rangpur",
			"lines": []map[string]any{{"product_id": p.ID, "qty": 1, "unit_cost_minor": 100000}}}, 201)
		if p.Currency != "BDT" || p.Quote.Price.Currency != "BDT" || po.Currency != "BDT" {
			t.Fatalf("BD workspace: product %s, PO %s", p.Currency, po.Currency)
		}
	})

	// the workspace's currency cannot be read: refused (503), never stored in a guessed BDT (review of BUG-0490)
	t.Run("identity unreachable is refused", func(t *testing.T) {
		h := newHarness(t)
		ports.Replace[contracts.Workspace](h.env.Deps.Ports, fakeWorkspace{err: apperr.Unavailable("down", "identity down")})
		rec := h.env.Do(t, "POST", "/v1/stock/products", h.owner, map[string]any{"sku": "NO-WS", "name": "No workspace", "list_price_minor": 10})
		if rec.Code != 503 || testkit.ProblemCode(rec) != "workspace_unavailable" {
			t.Fatalf("product without the workspace currency: %d %s", rec.Code, rec.Body)
		}
		if _, err := h.catalog(t).GetProductBySKU(ctx, h.env.Tenant, "NO-WS"); !apperr.IsNotFound(err) {
			t.Fatalf("a product was stored anyway: %v", err)
		}
		if _, err := h.catalog(t).CreateProduct(ctx, h.env.Tenant, contracts.NewProduct{SKU: "NO-WS-2", Name: "Channel listing",
			BasePrice: money.Amount{Minor: 1500}}); apperr.From(err).Code != "workspace_unavailable" {
			t.Fatalf("catalog port product without the workspace currency: %v", err)
		}
		if rec := h.env.Do(t, "POST", "/v1/stock/price-events", h.owner, map[string]any{"code": "ws_down", "name": "Workspace down", "kind": "flash",
			"percent_off_bps": 1000, "starts_at": time.Now(), "ends_at": time.Now().Add(time.Hour)}); rec.Code != 503 {
			t.Fatalf("price event without the workspace currency: %d %s", rec.Code, rec.Body)
		}
	})

	// no identity module provides the port (a single-country build): the platform default
	t.Run("no workspace port is BDT", func(t *testing.T) {
		h := newHarness(t)
		if p := h.product(t, "NO-PORT", 10, nil); p.Currency != money.DefaultCurrency {
			t.Fatalf("default currency: %s", p.Currency)
		}
	})
}
