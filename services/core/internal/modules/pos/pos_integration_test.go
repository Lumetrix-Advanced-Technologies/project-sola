package pos_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/books"
	"github.com/patihash/owletly/core/internal/modules/crm"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/modules/pos"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// world is a workspace signed up through identity, with stock, sales, books, crm and pos registered for real.
type world struct {
	t     *testing.T
	env   *testkit.Env
	tid   uuid.UUID
	owner string
	ctx   context.Context
	main  branch // the default branch (MAIN) and its warehouse
	ctg   branch // a second branch, Chattogram
}

type branch struct {
	ID                 uuid.UUID `json:"id"`
	Code               string    `json:"code"`
	IsDefault          bool      `json:"is_default"`
	DefaultWarehouseID uuid.UUID `json:"default_warehouse_id"`
}

func newWorld(t *testing.T, extra ...module.Module) *world {
	t.Helper()
	env := testkit.New(t, append([]module.Module{identity.New(), books.New(), stock.New(), crm.New(), sales.New(), pos.New()}, extra...)...)
	signup := env.Do(t, "POST", "/public/v1/identity/auth/signup", "", map[string]string{"tenant_name": "Counter Test Ltd.", "slug": "counter-test",
		"email": "owner@counter.test", "password": "long-enough-pass", "name": "Owner", "country": "BD"})
	testkit.Status(t, signup, 201)
	sess := testkit.JSON[struct {
		AccessToken string `json:"access_token"`
		Tenant      struct {
			ID uuid.UUID `json:"id"`
		} `json:"tenant"`
	}](t, signup)
	w := &world{t: t, env: env, tid: sess.Tenant.ID, owner: sess.AccessToken, ctx: context.Background()}
	if _, err := env.Deps.Platform.Registry.Invoke(w.ctx, module.ActionCall{Key: stock.ActionProvision, TenantID: &w.tid, Actor: audit.System("test")}, nil); err != nil {
		t.Fatal(err)
	}
	w.ctg = testkit.JSON[branch](t, w.call("POST", "/v1/stock/branches", w.owner, map[string]any{"code": "CTG", "name": "Chattogram Agrabad",
		"address": map[string]any{"line1": "12 Agrabad C/A", "district": "Chattogram", "division": "Chattogram"}}, 201))
	for _, b := range testkit.JSON[struct{ Data []branch }](t, w.call("GET", "/v1/stock/branches", w.owner, nil, 200)).Data {
		if b.IsDefault {
			w.main = b
		}
	}
	if w.main.ID == uuid.Nil || w.ctg.DefaultWarehouseID == uuid.Nil {
		t.Fatalf("branches: main %+v ctg %+v", w.main, w.ctg)
	}
	w.settle()
	return w
}

func (w *world) call(method, path, token string, body any, want int) *httptest.ResponseRecorder {
	w.t.Helper()
	rec := w.env.Do(w.t, method, path, token, body)
	if rec.Code != want {
		w.t.Fatalf("%s %s = %d, want %d: %s", method, path, rec.Code, want, rec.Body.String())
	}
	return rec
}

func (w *world) problem(method, path, token string, body any, want int, code string) {
	w.t.Helper()
	rec := w.env.Do(w.t, method, path, token, body)
	if rec.Code != want || testkit.ProblemCode(rec) != code {
		w.t.Fatalf("%s %s = %d %s, want %d %s", method, path, rec.Code, rec.Body.String(), want, code)
	}
}

// settle delivers the outbox and runs due jobs until nothing moves (books invoices from sales' events, stock books
// the returns in).
func (w *world) settle() {
	w.t.Helper()
	for i := 0; i < 20; i++ {
		if w.env.Drain(w.t)+w.env.RunJobs(w.t) == 0 {
			return
		}
	}
}

// product creates a stockable product (VAT as the workspace prices: inclusive) and receives n units into a warehouse.
func (w *world) product(sku string, priceMinor int64, n int64, warehouse uuid.UUID) uuid.UUID {
	w.t.Helper()
	p := testkit.JSON[struct {
		ID uuid.UUID `json:"id"`
	}](w.t, w.call("POST", "/v1/stock/products", w.owner, map[string]any{"sku": sku, "name": "Product " + sku, "list_price_minor": priceMinor,
		"cost_minor": priceMinor / 2}, 201))
	if n > 0 {
		w.call("POST", "/v1/stock/moves", w.owner, map[string]any{"kind": "receipt", "ref": "RCPT-" + sku, "lines": []map[string]any{{"product_id": p.ID,
			"qty": n, "warehouse_id": warehouse, "unit_cost_minor": priceMinor / 2}}}, 201)
	}
	return p.ID
}

func (w *world) available(pid, warehouse uuid.UUID) qty.Qty {
	w.t.Helper()
	q, err := ports.MustGet[contracts.Inventory](w.env.Deps.Ports).Available(w.ctx, w.tid, pid, &warehouse)
	if err != nil {
		w.t.Fatal(err)
	}
	return q
}

func (w *world) balance(code string) int64 {
	w.t.Helper()
	b, err := ports.MustGet[contracts.Ledger](w.env.Deps.Ports).BalanceOf(w.ctx, w.tid, code, w.env.Clock.Now().Add(24*time.Hour))
	if err != nil {
		w.t.Fatalf("balance of %s: %v", code, err)
	}
	return b.Balance.Minor
}

func (w *world) order(id uuid.UUID) contracts.OrderSnapshot {
	w.t.Helper()
	o, err := ports.MustGet[contracts.Orders](w.env.Deps.Ports).GetOrder(w.ctx, w.tid, id)
	if err != nil {
		w.t.Fatal(err)
	}
	return o
}

// count reads one number from the tenant's tables (forced RLS).
func (w *world) count(q string, args ...any) int {
	w.t.Helper()
	var n int
	if err := w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error { return tx.QueryRow(w.ctx, q, args...).Scan(&n) }); err != nil {
		w.t.Fatal(err)
	}
	return n
}

func (w *world) outbox(typ string) []map[string]any {
	w.t.Helper()
	var out []map[string]any
	err := w.env.DB.InPlatformTx(w.ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(w.ctx, `SELECT data FROM platform.outbox WHERE tenant_id = $1 AND type = $2 ORDER BY created_at, id`, w.tid, typ)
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
		w.t.Fatal(err)
	}
	return out
}

func (w *world) register(token string, b branch, code string, extra map[string]any) pos.Register {
	w.t.Helper()
	body := map[string]any{"branch_id": b.ID, "code": code, "name": "Counter " + code}
	for k, v := range extra {
		body[k] = v
	}
	return testkit.JSON[pos.Register](w.t, w.call("POST", "/v1/pos/registers", token, body, 201))
}

func (w *world) open(token string, reg pos.Register, float int64) pos.Session {
	w.t.Helper()
	return testkit.JSON[pos.Session](w.t, w.call("POST", "/v1/pos/registers/"+reg.ID.String()+"/sessions", token,
		map[string]any{"opening_float_minor": float}, 201))
}

func line(pid uuid.UUID, n int) map[string]any { return map[string]any{"product_id": pid, "qty": n} }

func cash(amount int64) map[string]any {
	return map[string]any{"method": "cash", "amount_minor": amount}
}

// member invites a branch-scoped member (cashier, branch_manager) and signs them in.
func (w *world) member(email string, roles []string, branches ...uuid.UUID) string {
	w.t.Helper()
	w.call("POST", "/v1/identity/users", w.owner, map[string]any{"email": email, "name": email, "roles": roles, "branch_ids": branches,
		"password": "a-strong-password"}, 201)
	rec := w.call("POST", "/public/v1/identity/auth/login", "", map[string]string{"email": email, "password": "a-strong-password"}, 200)
	return testkit.JSON[struct {
		AccessToken string `json:"access_token"`
	}](w.t, rec).AccessToken
}

// A counter sale goes through the sales command path: an order (channel pos, the register's branch, its warehouse,
// source.pos_sale_id) delivered at once, no delivery charge, stock committed, the invoice and COGS posted by books
// from the order's events, and the cash recorded on the order and on the till account — once, even though books echoes
// the payment back to sales. The same client_id again returns the same sale and changes nothing.
func TestCounterSaleEffects(t *testing.T) {
	w := newWorld(t)
	a := w.product("POS-A", 120_000, 10, w.main.DefaultWarehouseID)
	b := w.product("POS-B", 50_000, 5, w.main.DefaultWarehouseID)
	reg := w.register(w.owner, w.main, "MIR-1", nil)
	if reg.WarehouseID != w.main.DefaultWarehouseID || reg.BranchID != w.main.ID || len(reg.PaymentMethods) != 3 {
		t.Fatalf("register %+v", reg)
	}
	path := "/v1/pos/registers/" + reg.ID.String() + "/sales"
	body := map[string]any{"client_id": "till-0001", "lines": []any{line(a, 2), line(b, 1)}, "payments": []any{cash(300_000)}}
	w.problem("POST", path, w.owner, body, 409, "no_open_session")
	w.open(w.owner, reg, 200_000)
	// a VAT-registered branch: its receipts are Mushak-6.3 invoices (checked below)
	w.call("PATCH", "/v1/stock/branches/"+w.main.ID.String(), w.owner, map[string]any{"bin": "000123456-0101"}, 200)

	cash1101 := w.balance("1101")
	rec := w.call("POST", path, w.owner, body, 201)
	sale := testkit.JSON[pos.Sale](t, rec)
	// prices are the catalogue's (VAT inclusive): 2 × 1,200 + 500 = 2,900; change from 3,000
	if sale.TotalMinor != 290_000 || sale.ChangeMinor != 10_000 || sale.TenderedMinor != 300_000 || sale.PaidMinor != 290_000 ||
		sale.Number != "MIR-1-000001" || len(sale.Lines) != 2 || len(sale.Payments) != 1 || sale.Payments[0].AmountMinor != 290_000 ||
		sale.Oversold {
		t.Fatalf("sale %+v", sale)
	}
	o := w.order(sale.OrderID)
	if o.Channel != contracts.ChannelPOS || o.Status != contracts.StatusDelivered || o.BranchID != w.main.ID || o.Source.POSSaleID == nil ||
		*o.Source.POSSaleID != sale.ID || o.Totals.Delivery.Minor != 0 || o.Totals.Total.Minor != 290_000 || o.Totals.Paid.Minor != 290_000 ||
		o.Totals.Due.Minor != 0 {
		t.Fatalf("order %+v", o)
	}
	for _, l := range o.Lines {
		if l.WarehouseID == nil || *l.WarehouseID != reg.WarehouseID {
			t.Fatalf("an order line ships from %v, not the register's warehouse", l.WarehouseID)
		}
	}
	if got := w.available(a, reg.WarehouseID); got != qty.Int(8) {
		t.Fatalf("available A after the sale %s, want 8", got)
	}

	// replay: the same sale, nothing more
	rec = w.call("POST", path, w.owner, body, 200)
	again := testkit.JSON[pos.Sale](t, rec)
	if !again.Replayed || again.ID != sale.ID || again.OrderID != sale.OrderID {
		t.Fatalf("replay %+v", again)
	}
	if n := w.count(`SELECT count(*) FROM sales.orders WHERE channel = 'pos'`); n != 1 {
		t.Fatalf("%d pos orders after a replay", n)
	}
	if got := w.available(a, reg.WarehouseID); got != qty.Int(8) {
		t.Fatalf("available A after the replay %s", got)
	}

	w.settle()
	inv, err := ports.MustGet[contracts.Invoicing](w.env.Deps.Ports).InvoiceForOrder(w.ctx, w.tid, sale.OrderID)
	if err != nil || inv.Total.Minor != 290_000 || inv.AmountDue.Minor != 0 {
		t.Fatalf("invoice %+v %v", inv, err)
	}
	if got := w.balance("1101") - cash1101; got != 290_000 {
		t.Fatalf("till account moved %d, want 290000 (the change is not the shop's)", got)
	}
	if w.balance("5100") != 145_000 { // COGS: 2 × 600 + 250
		t.Fatalf("COGS %d", w.balance("5100"))
	}
	if o := w.order(sale.OrderID); o.Totals.Paid.Minor != 290_000 || o.Totals.Due.Minor != 0 {
		t.Fatalf("after books' echo the order shows paid %d due %d", o.Totals.Paid.Minor, o.Totals.Due.Minor)
	}
	if ev := w.outbox(pos.EventSaleRecorded); len(ev) != 1 || ev[0]["sale_id"] != sale.ID.String() || ev[0]["order_id"] != sale.OrderID.String() {
		t.Fatalf("pos.sale.recorded events %v", ev)
	}
	// a VAT-registered branch prints a Mushak-6.3 receipt: the seller's BIN and the VAT split of the order
	rc := testkit.JSON[pos.Receipt](t, w.call("GET", "/v1/pos/sales/"+sale.ID.String()+"/receipt", w.owner, nil, 200))
	if !rc.Mushak63 || rc.Seller.BIN != "000123456-0101" || rc.Total != 290_000 || rc.Tax != sale.TaxMinor || len(rc.Taxes) == 0 ||
		rc.Customer != "Walk-in customer" || len(rc.Lines) != 2 || rc.Change != 10_000 {
		t.Fatalf("receipt %+v", rc)
	}

	// split: the merchant's card terminal and bKash QR, recorded with their references; the card's clearing account
	// is created on first use
	rec = w.call("POST", path, w.owner, map[string]any{"client_id": "till-0002", "lines": []any{line(b, 2)}, "payments": []any{
		map[string]any{"method": "merchant_card_terminal", "amount_minor": 60_000, "reference": "APPR-77"},
		map[string]any{"method": "merchant_bkash_qr", "amount_minor": 40_000, "reference": "BKX9TRX01"}}}, 201)
	split := testkit.JSON[pos.Sale](t, rec)
	if split.TotalMinor != 100_000 || split.ChangeMinor != 0 || split.Number != "MIR-1-000002" || split.Payments[1].Reference != "BKX9TRX01" {
		t.Fatalf("split sale %+v", split)
	}
	w.settle()
	if w.balance("1154") != 60_000 || w.balance("1150") != 40_000 {
		t.Fatalf("card clearing %d, bKash wallet %d", w.balance("1154"), w.balance("1150"))
	}

	// refused sales change nothing
	orders := w.count(`SELECT count(*) FROM sales.orders`)
	w.problem("POST", path, w.owner, map[string]any{"client_id": "till-0003", "lines": []any{line(b, 1)}, "payments": []any{cash(10_000)}}, 422, "underpaid")
	w.problem("POST", path, w.owner, map[string]any{"client_id": "till-0003", "lines": []any{line(b, 1)}, "payments": []any{
		map[string]any{"method": "merchant_bkash_qr", "amount_minor": 60_000, "reference": "X"}}}, 422, "change_without_cash")
	w.problem("POST", path, w.owner, map[string]any{"client_id": "till-0003", "lines": []any{line(b, 1)}, "payments": []any{
		map[string]any{"method": "merchant_nagad", "amount_minor": 50_000, "reference": "N1"}}}, 422, "method_unavailable")
	w.problem("POST", path, w.owner, map[string]any{"client_id": "till-0003", "lines": []any{line(b, 1)}, "payments": []any{
		map[string]any{"method": "merchant_bkash_qr", "amount_minor": 50_000}}}, 400, "validation_failed")
	w.problem("POST", path, w.owner, map[string]any{"client_id": "till-0003", "lines": []any{line(a, 50)}, "payments": []any{cash(10_000_000)}}, 422, "insufficient_stock")
	if n := w.count(`SELECT count(*) FROM sales.orders`); n != orders {
		t.Fatalf("a refused sale left %d orders", n-orders)
	}
	if n := w.count(`SELECT count(*) FROM pos.sales`); n != 2 {
		t.Fatalf("%d pos sales", n)
	}
}

// A receipt shows the seller the sale was rung up under (B9). Here no till sends the block it printed (an API client
// that prints the server's receipt), so the sale keeps the branch as read at recording: a reprint after the branch's
// BIN, name or address changed is still the Mushak-6.3 invoice the customer was given, a sale rung up before the branch
// registered stays a cash memo, and a sale recorded before the sale kept its seller (migration 0007: seller NULL)
// reads the branch now. The till's own path is TestReceiptKeepsTheSellerTheTillPrinted.
func TestReceiptKeepsTheSellerItWasSoldUnder(t *testing.T) {
	w := newWorld(t)
	a := w.product("SEL-A", 100_000, 10, w.main.DefaultWarehouseID)
	reg := w.register(w.owner, w.main, "SEL-1", nil)
	w.open(w.owner, reg, 0)
	path := "/v1/pos/registers/" + reg.ID.String() + "/sales"
	sell := func(client string) pos.Sale {
		return testkit.JSON[pos.Sale](t, w.call("POST", path, w.owner, map[string]any{"client_id": client, "lines": []any{line(a, 1)},
			"payments": []any{cash(100_000)}}, 201))
	}
	receipt := func(id uuid.UUID) pos.Receipt {
		return testkit.JSON[pos.Receipt](t, w.call("GET", "/v1/pos/sales/"+id.String()+"/receipt", w.owner, nil, 200))
	}
	memo := sell("sel-0001") // the branch has no BIN yet
	branchPath := "/v1/stock/branches/" + w.main.ID.String()
	w.call("PATCH", branchPath, w.owner, map[string]any{"bin": "000111222-0101", "name": "Mirpur 10",
		"address": map[string]any{"line1": "Road 2, Mirpur 10", "district": "Dhaka", "division": "Dhaka"}}, 200)
	vat := sell("sel-0002")
	w.call("PATCH", branchPath, w.owner, map[string]any{"bin": "000999888-0101", "name": "Mirpur DOHS",
		"address": map[string]any{"line1": "House 5, Mirpur DOHS", "district": "Dhaka", "division": "Dhaka"}}, 200)

	if rc := receipt(memo.ID); rc.Mushak63 || rc.Seller.BIN != "" || len(rc.Taxes) != 0 || rc.Seller.Name != "Counter Test Ltd." {
		t.Fatalf("a sale rung up before the branch registered reprints as %+v, want its cash memo", rc.Seller)
	}
	rc := receipt(vat.ID)
	if !rc.Mushak63 || rc.Seller.BIN != "000111222-0101" || rc.Seller.Branch != "Mirpur 10" || rc.Seller.Address.Line1 != "Road 2, Mirpur 10" ||
		rc.Seller.Name != "Counter Test Ltd." || len(rc.Taxes) == 0 {
		t.Fatalf("a reprint after the branch changed shows %+v, want the seller it was sold under", rc.Seller)
	}
	if n := w.count(`SELECT count(*) FROM pos.sales WHERE seller ->> 'bin' = '000111222-0101' AND id = $1`, vat.ID); n != 1 {
		t.Fatalf("the sale keeps no seller block (%d)", n)
	}

	// a sale recorded before migration 0007 has no seller block: its receipt reads the branch at print time
	if err := w.env.DB.InTenantTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		_, err := tx.Exec(w.ctx, `UPDATE pos.sales SET seller = NULL WHERE id = $1`, vat.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if rc := receipt(vat.ID); !rc.Mushak63 || rc.Seller.BIN != "000999888-0101" || rc.Seller.Branch != "Mirpur DOHS" {
		t.Fatalf("a sale without a seller block prints %+v, want the branch as it is now", rc.Seller)
	}

	// identity failing (B9 review): a receipt read then still prints the branch's BIN and address, only the name is
	// missing (a sale cannot be recorded then: sales refuses it, workspace_unavailable)
	ws := ports.MustGet[contracts.Workspace](w.env.Deps.Ports)
	ports.Replace[contracts.Workspace](w.env.Deps.Ports, failingWorkspace{ws})
	defer ports.Replace[contracts.Workspace](w.env.Deps.Ports, ws)
	if rc := receipt(vat.ID); !rc.Mushak63 || rc.Seller.BIN != "000999888-0101" || rc.Seller.Address.Line1 != "House 5, Mirpur DOHS" || rc.Seller.Name != "" {
		t.Fatalf("with identity failing a sale without a seller block prints %+v (mushak %v), want the branch's BIN", rc.Seller, rc.Mushak63)
	}
}

// failingWorkspace is identity's Workspace port with Profile failing (identity's database unreachable).
type failingWorkspace struct{ contracts.Workspace }

func (failingWorkspace) Profile(context.Context, uuid.UUID) (contracts.WorkspaceProfile, error) {
	return contracts.WorkspaceProfile{}, fmt.Errorf("identity is unreachable")
}

// The till prints its own receipt before the server answers, online or offline (B4), and sends the seller block it
// printed (B9 review): the sale keeps that block, so a sale rung up offline before the branch registered and synced
// after its BIN was added reprints as the cash memo the customer holds, not as a VAT invoice. A printed block that is
// not the branch as read at recording flags the sale for the manager (?seller_differs=true); a replay keeps the first.
func TestReceiptKeepsTheSellerTheTillPrinted(t *testing.T) {
	w := newWorld(t)
	a := w.product("PRN-A", 100_000, 10, w.main.DefaultWarehouseID)
	reg := w.register(w.owner, w.main, "PRN-1", nil)
	w.open(w.owner, reg, 0)
	path := "/v1/pos/registers/" + reg.ID.String() + "/sales"
	branchPath := "/v1/stock/branches/" + w.main.ID.String()
	// the till's copy of the branch (what it prints from): the branch as GET /stock/branches/{id} answered it
	tillCopy := func() map[string]any {
		b := testkit.JSON[map[string]any](t, w.call("GET", branchPath, w.owner, nil, 200))
		return map[string]any{"name": "Counter Test Ltd.", "branch": b["name"], "address": b["address"], "bin": b["bin"],
			"trade_licence": b["trade_licence"], "phone": b["phone"]}
	}
	sell := func(client string, seller map[string]any, soldAt time.Time) pos.Sale {
		rec := w.env.Do(t, "POST", path, w.owner, map[string]any{"client_id": client, "lines": []any{line(a, 1)},
			"payments": []any{cash(100_000)}, "seller": seller, "sold_at": soldAt})
		if rec.Code != 201 && rec.Code != 200 {
			t.Fatalf("sale %s = %d: %s", client, rec.Code, rec.Body)
		}
		return testkit.JSON[pos.Sale](t, rec)
	}
	receipt := func(id uuid.UUID) pos.Receipt {
		return testkit.JSON[pos.Receipt](t, w.call("GET", "/v1/pos/sales/"+id.String()+"/receipt", w.owner, nil, 200))
	}
	flagged := func() []uuid.UUID {
		var out []uuid.UUID
		for _, s := range testkit.JSON[struct{ Data []pos.Sale }](t, w.call("GET", "/v1/pos/sales?seller_differs=true", w.owner, nil, 200)).Data {
			out = append(out, s.ID)
		}
		return out
	}

	unregistered := tillCopy() // no BIN yet
	online := sell("prn-0001", unregistered, w.env.Clock.Now())
	if online.SellerDiffers {
		t.Fatal("a till that printed the branch as it is flags its sale")
	}
	rungUpOffline := w.env.Clock.Now() // the till is offline: it prints a cash memo and queues the sale

	w.call("PATCH", branchPath, w.owner, map[string]any{"bin": "000333444-0101", "name": "Mirpur 11"}, 200)
	w.env.Clock.Advance(5 * time.Minute)
	late := sell("prn-0002", unregistered, rungUpOffline) // synced after the BIN was added
	if !late.SellerDiffers {
		t.Fatal("a sale printed under another seller than the branch now is not flagged for the manager")
	}
	if rc := receipt(late.ID); rc.Mushak63 || rc.Seller.BIN != "" || len(rc.Taxes) != 0 || rc.Seller.Branch != unregistered["branch"] ||
		rc.Seller.Name != "Counter Test Ltd." {
		t.Fatalf("an offline cash memo synced after registration reprints as %+v (mushak %v), want the cash memo the customer holds",
			rc.Seller, rc.Mushak63)
	}
	// the same sale sent again (the queue retried) answers the first, whatever the till sends now
	if again := sell("prn-0002", tillCopy(), rungUpOffline); !again.Replayed || again.ID != late.ID || !again.SellerDiffers {
		t.Fatalf("replay %+v", again)
	}
	if rc := receipt(late.ID); rc.Mushak63 || rc.Seller.BIN != "" {
		t.Fatalf("a replay changed the kept seller: %+v", rc.Seller)
	}

	// a till that refreshed its copy prints the VAT invoice: kept, not flagged
	vat := sell("prn-0003", tillCopy(), w.env.Clock.Now())
	if rc := receipt(vat.ID); vat.SellerDiffers || !rc.Mushak63 || rc.Seller.BIN != "000333444-0101" || rc.Seller.Branch != "Mirpur 11" || len(rc.Taxes) == 0 {
		t.Fatalf("a current till's sale %v prints %+v", vat.SellerDiffers, rc.Seller)
	}
	// an API client that sends no seller block keeps the branch as read now, unflagged
	api := sell("prn-0004", nil, w.env.Clock.Now())
	if rc := receipt(api.ID); api.SellerDiffers || rc.Seller.BIN != "000333444-0101" {
		t.Fatalf("a sale without a printed seller %v prints %+v", api.SellerDiffers, rc.Seller)
	}
	// stock keeps a branch's address as typed (spaces, any length): the till prints it so and its block is trimmed and
	// bounded on the way in, so a current till's sale is not flagged (B9 review)
	w.call("PATCH", branchPath, w.owner, map[string]any{"address": map[string]any{"line1": "Road 2", "line2": " Block C ", "area": "Mirpur ",
		"upazila": strings.Repeat("প", 320), "district": "Dhaka", "division": "Dhaka"}}, 200)
	typed := tillCopy()
	if addr, _ := typed["address"].(map[string]any); addr["area"] != "Mirpur " {
		t.Fatalf("the branch's address is not kept as typed (%v): the case below tests nothing", addr)
	}
	if spaced := sell("prn-0005", typed, w.env.Clock.Now()); spaced.SellerDiffers {
		t.Fatal("a current till's sale is flagged because the branch's address has spaces or a long field")
	}
	if f := flagged(); len(f) != 1 || f[0] != late.ID {
		t.Fatalf("the manager's seller_differs list %v, want only %s", f, late.ID)
	}
	if n := w.count(`SELECT count(*) FROM platform.audit_log WHERE action = 'pos.sale.recorded' AND (after ->> 'seller_differs')::boolean`); n != 1 {
		t.Fatalf("%d audited sales with seller_differs, want 1", n)
	}
}

// A register that sells past its stock records the sale and flags it oversold for the manager (D-1680); the stock
// goes below zero; a register that does not is refused.
func TestCounterSaleOversold(t *testing.T) {
	w := newWorld(t)
	p := w.product("OVR-1", 30_000, 1, w.main.DefaultWarehouseID)
	reg := w.register(w.owner, w.main, "MIR-9", map[string]any{"allow_negative": true})
	w.open(w.owner, reg, 0)
	rec := w.call("POST", "/v1/pos/registers/"+reg.ID.String()+"/sales", w.owner, map[string]any{"client_id": "ovr-1",
		"lines": []any{line(p, 3)}, "payments": []any{cash(90_000)}}, 201)
	sale := testkit.JSON[pos.Sale](t, rec)
	if !sale.Oversold || len(sale.OversoldProductIDs) != 1 || sale.OversoldProductIDs[0] != p {
		t.Fatalf("sale %+v", sale)
	}
	if got := w.available(p, reg.WarehouseID); got != qty.Int(-2) {
		t.Fatalf("available %s, want -2", got)
	}
	if ev := w.outbox(pos.EventSaleRecorded); len(ev) != 1 || ev[0]["oversold"] != true {
		t.Fatalf("event %v", ev)
	}
	rep := testkit.JSON[pos.SessionReport](t, w.call("GET", "/v1/pos/sessions/"+sale.SessionID.String()+"/report", w.owner, nil, 200))
	if rep.OversoldSales != 1 {
		t.Fatalf("report oversold %d", rep.OversoldSales)
	}
	// the manager's list: the sales sold past the stock
	w.call("POST", "/v1/stock/moves", w.owner, map[string]any{"kind": "receipt", "ref": "RCPT-OVR-2", "lines": []map[string]any{{"product_id": p,
		"qty": 5, "warehouse_id": reg.WarehouseID, "unit_cost_minor": 15_000}}}, 201)
	fine := testkit.JSON[pos.Sale](t, w.call("POST", "/v1/pos/registers/"+reg.ID.String()+"/sales", w.owner, map[string]any{"client_id": "ovr-2",
		"lines": []any{line(p, 1)}, "payments": []any{cash(30_000)}}, 201))
	if fine.Oversold {
		t.Fatalf("a sale within the stock is flagged: %+v", fine)
	}
	flagged := testkit.JSON[struct{ Data []pos.Sale }](t, w.call("GET", "/v1/pos/sales?oversold=true", w.owner, nil, 200)).Data
	if len(flagged) != 1 || flagged[0].ID != sale.ID {
		t.Fatalf("oversold sales %+v", flagged)
	}
	if rest := testkit.JSON[struct{ Data []pos.Sale }](t, w.call("GET", "/v1/pos/sales?oversold=false", w.owner, nil, 200)).Data; len(rest) != 1 ||
		rest[0].ID != fine.ID {
		t.Fatalf("sales within the stock %+v", rest)
	}
	w.problem("GET", "/v1/pos/sales?oversold=maybe", w.owner, nil, 400, "validation_failed")
}

// Two registers of one warehouse that sell past the stock sell its last unit at the same moment: the reservation holds
// the warehouse's stock locked, so the second sale sees the first and exactly one of them is flagged oversold (the
// stock check before the order could not tell).
func TestConcurrentOversellIsFlagged(t *testing.T) {
	w := newWorld(t)
	p := w.product("RACE-1", 30_000, 1, w.main.DefaultWarehouseID)
	var regs [2]pos.Register
	for i := range regs {
		regs[i] = w.register(w.owner, w.main, fmt.Sprintf("RACE-%d", i+1), map[string]any{"allow_negative": true})
		w.open(w.owner, regs[i], 0)
	}
	recs := make([]*httptest.ResponseRecorder, len(regs))
	var wg sync.WaitGroup
	for i := range regs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			recs[i] = w.env.Do(t, "POST", "/v1/pos/registers/"+regs[i].ID.String()+"/sales", w.owner, map[string]any{"client_id": "race",
				"lines": []any{line(p, 1)}, "payments": []any{cash(30_000)}})
		}(i)
	}
	wg.Wait()
	flagged := 0
	for i, rec := range recs {
		if rec.Code != 201 {
			t.Fatalf("sale %d = %d %s", i, rec.Code, rec.Body)
		}
		if testkit.JSON[pos.Sale](t, rec).Oversold {
			flagged++
		}
	}
	if flagged != 1 {
		t.Fatalf("%d of two concurrent sales of the last unit flagged oversold, want 1", flagged)
	}
	if got := w.available(p, w.main.DefaultWarehouseID); got != qty.Int(-1) {
		t.Fatalf("available %s, want -1", got)
	}
}

// With shield installed and sales verifying orders through it (verification_mode shield, the default), or verifying
// them by hand (manual), a counter sale is still delivered at the counter at once: sales approves it at confirmation,
// shield never assesses it (no risk score, no verification call or SMS) and never books a courier for it.
func TestCounterSaleWhileOrdersAreVerified(t *testing.T) {
	w := newWorld(t, shield.New())
	p := w.product("VER-1", 50_000, 5, w.main.DefaultWarehouseID)
	reg := w.register(w.owner, w.main, "VER-1", nil)
	w.open(w.owner, reg, 0)
	for i, mode := range []string{"shield", "manual"} {
		if _, err := w.env.Deps.Settings.Set(w.ctx, &w.tid, "sales", map[string]any{"verification_mode": mode}, "test"); err != nil {
			t.Fatal(err)
		}
		sale := testkit.JSON[pos.Sale](t, w.call("POST", "/v1/pos/registers/"+reg.ID.String()+"/sales", w.owner, map[string]any{
			"client_id": fmt.Sprintf("ver-%d", i), "customer": map[string]any{"name": "Rahim", "phone": "01711000077"},
			"lines": []any{line(p, 1)}, "payments": []any{cash(50_000)}}, 201))
		w.settle()
		if o := w.order(sale.OrderID); o.Status != contracts.StatusDelivered || o.Totals.Due.Minor != 0 {
			t.Fatalf("verification_mode %s: the counter sale's order is %s (due %d)", mode, o.Status, o.Totals.Due.Minor)
		}
	}
	if n := w.count(`SELECT count(*) FROM shield.assessments`) + w.count(`SELECT count(*) FROM shield.verifications`); n != 0 {
		t.Fatalf("shield assessed or verified %d counter sales", n)
	}
	if n := len(w.outbox(shield.EvParcelBooked)); n != 0 {
		t.Fatalf("%d parcels booked for counter sales", n)
	}
	// an ordinary order still waits for shield
	o, err := ports.MustGet[contracts.Orders](w.env.Deps.Ports).CreateOrder(w.ctx, w.tid, contracts.CreateOrderInput{Channel: contracts.ChannelManual,
		Customer: contracts.Customer{Name: "Karim", Phone: "01711000078"}, Currency: "BDT", Submit: true,
		ShippingAddress: contracts.Address{Line1: "House 12, Road 7", Area: "Dhanmondi", District: "Dhaka"},
		Lines:           []contracts.OrderLineInput{{ProductID: p, Qty: qty.Int(1)}}})
	if err != nil || o.Status != contracts.StatusPendingVerification {
		t.Fatalf("an ordinary order in manual mode: %s %v", o.Status, err)
	}

	// the customer is looked up by phone in the body, never in the URL
	c := testkit.JSON[struct {
		ContactID uuid.UUID `json:"contact_id"`
		Name      string    `json:"name"`
	}](t, w.call("POST", "/v1/pos/customers/lookup", w.owner, map[string]any{"phone": "01711000077"}, 200))
	if c.ContactID == uuid.Nil || c.Name != "Rahim" {
		t.Fatalf("lookup %+v", c)
	}
	w.problem("POST", "/v1/pos/customers/lookup", w.owner, map[string]any{}, 400, "validation_failed")
	if rec := w.env.Do(t, "GET", "/v1/pos/customers?phone=01711000077", w.owner, nil); rec.Code < 400 {
		t.Fatalf("GET /customers?phone= still answers %d", rec.Code)
	}
}
