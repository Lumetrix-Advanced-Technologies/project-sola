package shield_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/checkout"
	"github.com/patihash/owletly/core/internal/modules/crm"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// D-1686 through the REAL modules (stock, crm, sales, checkout, shield): a cash-on-delivery order submitted on a
// checkout page that showed the fraud-check notice is placed on the network ledger by shield's assessment; the same
// order submitted by a page that sent no notice version is assessed but never writes a network row.
func TestNoticeFromTheCheckoutPageReachesShield(t *testing.T) {
	ctx := context.Background()
	env := testkit.New(t, stock.New(), crm.New(), sales.New(), checkout.New(), shield.New())
	tid, owner := env.Tenant, env.Token(t)
	recordNotice(t, env, contracts.ShopperNoticeVersion)
	settle := func() {
		for i := 0; i < 10; i++ {
			if env.Drain(t)+env.RunJobs(t) == 0 {
				return
			}
		}
	}
	if _, err := env.Deps.Platform.Registry.Invoke(ctx, module.ActionCall{Key: stock.ActionProvision, TenantID: &tid, Actor: audit.System("test")}, nil); err != nil {
		t.Fatal(err)
	}
	rec := env.Do(t, "POST", "/v1/stock/products", owner, map[string]any{"sku": "DT-NOTICE-1", "name": "Jamdani Saree", "list_price_minor": 250000, "cost_minor": 100000})
	testkit.Status(t, rec, 201)
	prod := testkit.JSON[struct {
		ID uuid.UUID `json:"id"`
	}](t, rec)
	wh := testkit.JSON[struct {
		Data []struct {
			ID uuid.UUID `json:"id"`
		} `json:"data"`
	}](t, env.Do(t, "GET", "/v1/stock/warehouses", owner, nil))
	testkit.Status(t, env.Do(t, "POST", "/v1/stock/moves", owner, map[string]any{"kind": "receipt", "ref": "RCPT-NOTICE-1", "lines": []map[string]any{{
		"product_id": prod.ID, "qty": 5, "warehouse_id": wh.Data[0].ID, "unit_cost_minor": 100000}}}), 201)

	placed := []uuid.UUID{}
	place := func(phone string, notice string) uuid.UUID {
		t.Helper()
		_, tok, err := ports.MustGet[contracts.Links](env.Deps.Ports).IssueOrderLink(ctx, tid, contracts.LinkInput{Purpose: contracts.LinkCheckout,
			Channel: contracts.ChannelMessenger, Cart: []contracts.CartLine{{ProductID: prod.ID, Qty: qty.Int(1)}}})
		if err != nil {
			t.Fatal(err)
		}
		body := map[string]any{"name": "Nusrat Jahan", "phone": phone, "payment_method": "cod",
			"address": map[string]any{"line1": "House 12, Road 5", "area": "Dhanmondi", "district": "Dhaka"}}
		if notice != "" {
			body["network_notice_version"] = notice
		}
		testkit.Status(t, env.Do(t, "POST", "/public/v1/checkout/links/"+tok+"/submit", "", body), 201)
		settle()
		var id uuid.UUID
		if err := env.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
			// the test clock stands still: the new submission is the one whose order is not known yet
			return tx.QueryRow(ctx, `SELECT order_id FROM checkout.submissions WHERE NOT (order_id = ANY($1))`, placed).Scan(&id)
		}); err != nil {
			t.Fatal(err)
		}
		placed = append(placed, id)
		return id
	}
	owned, err := pgx.Connect(ctx, testkit.URL(env.DB))
	if err != nil {
		t.Fatal(err)
	}
	defer owned.Close(ctx)
	placements := func(orderID uuid.UUID) (assessed, network int) {
		t.Helper()
		if err := env.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM shield.assessments WHERE order_id = $1`, orderID).Scan(&assessed)
		}); err != nil {
			t.Fatal(err)
		}
		if err := owned.QueryRow(ctx, `SELECT count(*) FROM shield.network_orders WHERE order_key = $1`,
			shield.OrderKey(env.Deps.Config.PIIPepper, orderID)).Scan(&network); err != nil {
			t.Fatal(err)
		}
		return assessed, network
	}

	shown := place("01712345671", contracts.ShopperNoticeVersion)
	if a, n := placements(shown); a != 1 || n != 1 {
		t.Fatalf("an order taken under the notice: %d assessments, %d network rows (want 1, 1)", a, n)
	}
	silent := place("01712345672", "")
	if a, n := placements(silent); a != 1 || n != 0 {
		t.Fatalf("an order without a notice version: %d assessments, %d network rows (want 1, 0)", a, n)
	}
}
