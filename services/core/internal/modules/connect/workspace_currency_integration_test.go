package connect_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// auWorkspace is identity's contracts.Workspace for an Australian workspace (owners unchanged).
type auWorkspace struct{ contracts.Workspace }

func (a auWorkspace) Profile(ctx context.Context, tid uuid.UUID) (contracts.WorkspaceProfile, error) {
	p, err := a.Workspace.Profile(ctx, tid)
	p.Country, p.Currency, p.Pack = "AU", "AUD", countrypack.ForTenant("AU", "AUD")
	return p, err
}

// BUG-0490 (review): a product added from a supplier offer without a currency was priced in the connection's
// currency, which for a supplier is the one its offers are quoted in (AliExpress: USD by default), else in an assumed
// BDT. A Bangladeshi merchant's selling price became USD and an Australian one's BDT. It is now in the currency the
// owner names, else the workspace's.
func TestSourcedProductsTakeTheWorkspaceCurrency(t *testing.T) {
	w := newWorld(t)
	ae := w.connectPlatform(commerce.PlatformAliExpress)
	w.settle()
	// a live AliExpress connection quotes its offers in USD (the simulator's follows the workspace)
	if err := w.env.DB.InTenantTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		_, err := tx.Exec(w.ctx, `UPDATE connect.connections SET currency='USD' WHERE id=$1`, ae)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	offers := testkit.JSON[struct {
		Data []commerce.SourcingOffer `json:"data"`
	}](t, w.call("GET", "/v1/connect/sourcing/offers?connection_id="+ae.String()+"&q=saree", nil, 200)).Data
	if len(offers) == 0 {
		t.Fatal("no offers")
	}
	imp := func(sku string, extra map[string]any) contracts.Product {
		t.Helper()
		body := map[string]any{"offer_id": offers[0].ExternalID, "sku": sku, "price_minor": 150000}
		for k, v := range extra {
			body[k] = v
		}
		return testkit.JSON[struct {
			Product contracts.Product `json:"product"`
		}](t, w.call("POST", "/v1/connect/sourcing/import?connection_id="+ae.String(), body, 201)).Product
	}

	if p := imp("AE-BD-1", nil); p.BasePrice.Currency != "BDT" || p.BasePrice.Minor != 150000 {
		t.Fatalf("BD selling price: %+v (not the supplier's USD)", p.BasePrice)
	}
	if p := imp("AE-USD-1", map[string]any{"currency": "usd"}); p.BasePrice.Currency != "USD" {
		t.Fatalf("selling price in the currency the owner named: %+v", p.BasePrice)
	}
	ident, err := ports.Get[contracts.Workspace](w.env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	ports.Replace[contracts.Workspace](w.env.Deps.Ports, auWorkspace{ident})
	if p := imp("AE-AU-1", nil); p.BasePrice.Currency != "AUD" {
		t.Fatalf("AU selling price: %+v", p.BasePrice)
	}
}
