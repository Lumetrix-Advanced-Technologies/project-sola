package stock_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

var ctx = context.Background()

// harness is a stock test environment with a provisioned tenant (MAIN warehouse) and an owner token.
type harness struct {
	env   *testkit.Env
	mod   module.Module
	owner string
	main  stock.Warehouse
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	mod := stock.New()
	env := testkit.New(t, mod)
	h := &harness{env: env, mod: mod, owner: env.Token(t, "owner")}
	h.action(t, env.Tenant, stock.ActionProvision, nil, false)
	ws := call[pageOf[stock.Warehouse]](t, h, "GET", "/v1/stock/warehouses", h.owner, nil, 200)
	if len(ws.Data) != 1 || ws.Data[0].Code != "MAIN" || !ws.Data[0].IsDefault {
		t.Fatalf("provisioned warehouses = %+v", ws.Data)
	}
	h.main = ws.Data[0]
	return h
}

type pageOf[T any] struct {
	Data       []T     `json:"data"`
	NextCursor *string `json:"next_cursor"`
}

// call performs a request, asserts the status and decodes the body into T.
func call[T any](t *testing.T, h *harness, method, path, token string, body any, want int) T {
	t.Helper()
	rec := h.env.Do(t, method, path, token, body)
	testkit.Status(t, rec, want)
	var zero T
	if rec.Body.Len() == 0 {
		return zero
	}
	return testkit.JSON[T](t, rec)
}

// problem performs a request and asserts status + problem code ("" = any code).
func problem(t *testing.T, h *harness, method, path, token string, body any, want int, code string) {
	t.Helper()
	rec := h.env.Do(t, method, path, token, body)
	if rec.Code != want || (code != "" && testkit.ProblemCode(rec) != code) {
		t.Fatalf("%s %s = %d %q, want %d %q: %s", method, path, rec.Code, testkit.ProblemCode(rec), want, code, rec.Body)
	}
}

// action invokes a manifest action exactly as the ops console does (schema validation, confirmation).
func (h *harness) action(t *testing.T, tenant uuid.UUID, key string, input any, confirm bool) json.RawMessage {
	t.Helper()
	var raw json.RawMessage
	if input != nil {
		b, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		raw = b
	}
	res, err := h.env.Deps.Platform.Registry.Invoke(ctx, module.ActionCall{Key: key, TenantID: &tenant, Input: raw,
		Actor: audit.System("test"), Confirm: confirm}, nil)
	if err != nil {
		t.Fatalf("action %s: %v", key, err)
	}
	b, _ := json.Marshal(res)
	return b
}

func (h *harness) setSettings(t *testing.T, values map[string]any) {
	t.Helper()
	if _, err := h.env.Deps.Settings.Set(ctx, &h.env.Tenant, stock.ModuleID, values, "test"); err != nil {
		t.Fatal(err)
	}
}

func (h *harness) setFlag(t *testing.T, key string, on bool) {
	t.Helper()
	if err := h.env.Deps.Flags.Set(ctx, &h.env.Tenant, key, on, "test"); err != nil {
		t.Fatal(err)
	}
}

func (h *harness) inventory(t *testing.T) contracts.Inventory {
	t.Helper()
	inv, err := ports.Get[contracts.Inventory](h.env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	return inv
}

func (h *harness) catalog(t *testing.T) contracts.Catalog {
	t.Helper()
	c, err := ports.Get[contracts.Catalog](h.env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// product creates a standalone stockable product.
func (h *harness) product(t *testing.T, sku string, priceTaka int64, extra map[string]any) stock.ProductDetail {
	t.Helper()
	body := map[string]any{"sku": sku, "name": "Product " + sku, "list_price_minor": priceTaka * 100, "cost_minor": priceTaka * 50}
	for k, v := range extra {
		body[k] = v
	}
	return call[stock.ProductDetail](t, h, "POST", "/v1/stock/products", h.owner, body, 201)
}

// receive books n units of product into warehouse (default MAIN) at unitCost minor via a manual receipt.
func (h *harness) receive(t *testing.T, productID uuid.UUID, n int64, unitCost int64, warehouse *uuid.UUID) stock.Operation {
	t.Helper()
	wid := h.main.ID
	if warehouse != nil {
		wid = *warehouse
	}
	return call[stock.Operation](t, h, "POST", "/v1/stock/moves", h.owner, map[string]any{"kind": "receipt",
		"ref": fmt.Sprintf("RCPT-%s", uuid.NewString()[:8]), "lines": []map[string]any{{"product_id": productID,
			"qty": n, "warehouse_id": wid, "unit_cost_minor": unitCost}}}, 201)
}

func (h *harness) available(t *testing.T, productID uuid.UUID, warehouse *uuid.UUID) qty.Qty {
	t.Helper()
	q, err := h.inventory(t).Available(ctx, h.env.Tenant, productID, warehouse)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

// outbox returns the payloads of the tenant's events of type typ (oldest first).
func (h *harness) outbox(t *testing.T, typ string) []map[string]any {
	t.Helper()
	var out []map[string]any
	err := h.env.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT data FROM platform.outbox WHERE tenant_id=$1 AND type=$2 ORDER BY created_at, id`,
			h.env.Tenant, typ)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var b []byte
			if err := rows.Scan(&b); err != nil {
				return err
			}
			var m map[string]any
			if err := json.Unmarshal(b, &m); err != nil {
				return err
			}
			out = append(out, m)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// publish writes an event for the tenant to the outbox and delivers it to the subscriptions.
func (h *harness) publish(t *testing.T, typ string, data any) {
	t.Helper()
	evt := events.MustNew(h.env.Tenant, typ, "", data)
	if err := h.env.DB.InPlatformTx(ctx, func(tx pgx.Tx) error { return h.env.Deps.Bus.PublishTx(ctx, tx, evt) }); err != nil {
		t.Fatal(err)
	}
	h.env.Drain(t)
}

// quantRows returns (qty, reserved) per product at every internal location, read straight from the table.
func (h *harness) quantTotals(t *testing.T, productID uuid.UUID) (qty.Qty, qty.Qty) {
	t.Helper()
	var on, res qty.Qty
	err := h.env.DB.InTenantReadTx(ctx, h.env.Tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT coalesce(sum(q.qty),0), coalesce(sum(q.reserved_qty),0) FROM stock.quants q
			JOIN stock.locations l ON l.tenant_id = q.tenant_id AND l.id = q.location_id
			WHERE q.product_id = $1 AND l.kind = 'internal'`, productID).Scan(&on, &res)
	})
	if err != nil {
		t.Fatal(err)
	}
	return on, res
}

func q(n int64) qty.Qty { return qty.Int(n) }

func actionCall(h *harness, key, input string, confirm bool) module.ActionCall {
	tid := h.env.Tenant
	return module.ActionCall{Key: key, TenantID: &tid, Input: json.RawMessage(input), Actor: audit.System("test"), Confirm: confirm}
}

func mustJSON(t *testing.T, raw []byte, dst any) {
	t.Helper()
	if err := json.Unmarshal(raw, dst); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
}

func newTenant(t *testing.T, h *harness) uuid.UUID {
	t.Helper()
	return testkit.NewTenant(t, h.env.DB)
}

// exec runs SQL in the harness tenant's transaction (to corrupt or inspect state behind the module's back).
func (h *harness) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if err := h.env.DB.InTenantTx(ctx, h.env.Tenant, func(tx pgx.Tx) error { _, err := tx.Exec(ctx, sql, args...); return err }); err != nil {
		t.Fatal(err)
	}
}

// publishFor publishes an event for another tenant and delivers it.
func (h *harness) publishFor(t *testing.T, tenant uuid.UUID, typ string, data any) {
	t.Helper()
	evt := events.MustNew(tenant, typ, "", data)
	if err := h.env.DB.InPlatformTx(ctx, func(tx pgx.Tx) error { return h.env.Deps.Bus.PublishTx(ctx, tx, evt) }); err != nil {
		t.Fatal(err)
	}
	h.env.Drain(t)
}
