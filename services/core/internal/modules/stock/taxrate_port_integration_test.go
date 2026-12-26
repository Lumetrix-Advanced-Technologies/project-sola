package stock_test

import (
	"context"
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// P2-11 (books' scheduled tax-rate switch): stock moves the workspace's products from the old rate to the new one,
// prices untouched, other rates and other workspaces untouched.
func TestReplaceProductTaxRate(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	a := h.product(t, "VAT-A", 100, map[string]any{"tax_rate_bp": 1500})
	b := h.product(t, "VAT-B", 200, map[string]any{"tax_rate_bp": 500})
	other := testkit.NewTenant(t, h.env.DB)
	p, err := ports.Get[contracts.ProductTaxRates](h.env.Deps.Ports)
	must.NoErr(t, err)
	if n, err := p.ReplaceTaxRate(ctx, other, 1500, 1000, "test"); err != nil || n != 0 {
		t.Fatalf("other workspace %d %v", n, err)
	}
	n, err := p.ReplaceTaxRate(ctx, h.env.Tenant, 1500, 1000, "statutory rate change VAT15")
	if err != nil || n != 1 {
		t.Fatalf("moved %d %v", n, err)
	}
	ga := call[stock.ProductDetail](t, h, "GET", "/v1/stock/products/"+a.ID.String(), h.owner, nil, 200)
	gb := call[stock.ProductDetail](t, h, "GET", "/v1/stock/products/"+b.ID.String(), h.owner, nil, 200)
	if ga.TaxRateBP != 1000 || ga.ListPriceMinor != a.ListPriceMinor || gb.TaxRateBP != 500 {
		t.Fatalf("a %+v b %+v", ga.Product, gb.Product)
	}
	if _, err := p.ReplaceTaxRate(ctx, h.env.Tenant, 1000, 1000, "x"); err == nil {
		t.Fatal("a no-op rate change was accepted")
	}
}
