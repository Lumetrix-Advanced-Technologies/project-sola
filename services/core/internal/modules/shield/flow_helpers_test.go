package shield_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// The flows through the real modules (stock, crm, sales, checkout, payments, shield …) share these.

// stockedSaree provisions tid's stock and receives 5 of a new Jamdani Saree (sku; Tk 2,500, costing Tk 1,000) into
// its default warehouse under receipt ref: the product's id.
func stockedSaree(t *testing.T, env *testkit.Env, tid uuid.UUID, owner, sku, ref string) uuid.UUID {
	t.Helper()
	_, err := env.Deps.Platform.Registry.Invoke(context.Background(), module.ActionCall{Key: stock.ActionProvision, TenantID: &tid,
		Actor: audit.System("test")}, nil)
	must.NoErr(t, err)
	prod := testkit.JSON[struct {
		ID uuid.UUID `json:"id"`
	}](t, env.Expect(t, "POST", "/v1/stock/products", owner, map[string]any{"sku": sku, "name": "Jamdani Saree", "list_price_minor": 250000,
		"cost_minor": 100000}, 201))
	warehouses := testkit.JSON[struct {
		Data []struct {
			ID uuid.UUID `json:"id"`
		} `json:"data"`
	}](t, env.Expect(t, "GET", "/v1/stock/warehouses", owner, nil, 200))
	env.Expect(t, "POST", "/v1/stock/moves", owner, map[string]any{"kind": "receipt", "ref": ref, "lines": []map[string]any{{"product_id": prod.ID,
		"qty": 5, "warehouse_id": warehouses.Data[0].ID, "unit_cost_minor": 100000}}}, 201)
	return prod.ID
}

// sareeLink issues a Messenger checkout link for one of product: its token.
func sareeLink(t *testing.T, env *testkit.Env, tid, product uuid.UUID) string {
	t.Helper()
	_, tok, err := ports.MustGet[contracts.Links](env.Deps.Ports).IssueOrderLink(context.Background(), tid, contracts.LinkInput{
		Purpose: contracts.LinkCheckout, Channel: contracts.ChannelMessenger, Cart: []contracts.CartLine{{ProductID: product, Qty: qty.Int(1)}}})
	must.NoErr(t, err)
	return tok
}
