package pos_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/pos"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Branch scope (B2): a cashier of CTG works CTG's registers only — lists narrow to CTG, MAIN's register, sessions,
// sales and receipts are 403 branch_forbidden, and a sale at MAIN's register is refused before anything is written;
// a branch manager of CTG opens registers for CTG only.
func TestPosBranchScope(t *testing.T) {
	w := newWorld(t)
	p := w.product("SCP-1", 40_000, 5, w.main.DefaultWarehouseID)
	q := w.product("SCP-2", 40_000, 0, w.ctg.DefaultWarehouseID)
	w.call("POST", "/v1/stock/moves", w.owner, map[string]any{"kind": "receipt", "ref": "RCPT-CTG", "lines": []map[string]any{{"product_id": q,
		"qty": 5, "warehouse_id": w.ctg.DefaultWarehouseID, "unit_cost_minor": 20_000}}}, 201)
	mainReg := w.register(w.owner, w.main, "MIR-1", nil)
	mainSess := w.open(w.owner, mainReg, 0)
	mainSale := testkit.JSON[pos.Sale](t, w.call("POST", "/v1/pos/registers/"+mainReg.ID.String()+"/sales", w.owner,
		map[string]any{"client_id": "m-1", "lines": []any{line(p, 1)}, "payments": []any{cash(40_000)}}, 201))

	manager := w.member("mgr@counter.test", []string{"branch_manager"}, w.ctg.ID)
	cashier := w.member("till@counter.test", []string{"cashier"}, w.ctg.ID)
	w.problem("POST", "/v1/pos/registers", manager, map[string]any{"branch_id": w.main.ID, "code": "MIR-X", "name": "x"}, 403, "branch_forbidden")
	ctgReg := w.register(manager, w.ctg, "CTG-1", nil)
	if ctgReg.WarehouseID != w.ctg.DefaultWarehouseID {
		t.Fatalf("CTG register sells from %s", ctgReg.WarehouseID)
	}

	regs := testkit.JSON[struct{ Data []pos.Register }](t, w.call("GET", "/v1/pos/registers", cashier, nil, 200)).Data
	if len(regs) != 1 || regs[0].ID != ctgReg.ID {
		t.Fatalf("the cashier sees registers %+v", regs)
	}
	w.problem("GET", "/v1/pos/registers?branch_id="+w.main.ID.String(), cashier, nil, 403, "branch_forbidden")
	for _, path := range []string{"/v1/pos/registers/" + mainReg.ID.String(), "/v1/pos/sessions/" + mainSess.ID.String(),
		"/v1/pos/sessions/" + mainSess.ID.String() + "/report", "/v1/pos/sales/" + mainSale.ID.String(), "/v1/pos/sales/" + mainSale.ID.String() + "/receipt"} {
		w.problem("GET", path, cashier, nil, 403, "branch_forbidden")
	}
	orders := w.count(`SELECT count(*) FROM sales.orders`)
	w.problem("POST", "/v1/pos/registers/"+mainReg.ID.String()+"/sales", cashier, map[string]any{"client_id": "c-1", "lines": []any{line(p, 1)},
		"payments": []any{cash(40_000)}}, 403, "branch_forbidden")
	w.problem("POST", "/v1/pos/registers/"+mainReg.ID.String()+"/sessions", cashier, map[string]any{"opening_float_minor": 0}, 403, "branch_forbidden")
	w.problem("POST", "/v1/pos/sales/"+mainSale.ID.String()+"/returns", cashier, map[string]any{"client_id": "c-r"}, 403, "branch_forbidden")
	// a replayed client_id of MAIN's register is no way in either
	w.problem("POST", "/v1/pos/registers/"+mainReg.ID.String()+"/sales", cashier, map[string]any{"client_id": "m-1", "lines": []any{line(p, 1)},
		"payments": []any{cash(40_000)}}, 403, "branch_forbidden")
	if n := w.count(`SELECT count(*) FROM sales.orders`); n != orders {
		t.Fatal("a refused sale created an order")
	}

	// a cashier works the counter, never the register's set-up (selling past the stock, its methods: the manager's)
	w.problem("PATCH", "/v1/pos/registers/"+ctgReg.ID.String(), cashier, map[string]any{"allow_negative": true, "version": ctgReg.Version},
		403, "permission_denied")
	w.problem("POST", "/v1/pos/registers", cashier, map[string]any{"branch_id": w.ctg.ID, "code": "CTG-9", "name": "x"}, 403, "permission_denied")

	// the cashier sells at CTG: the order is CTG's
	ctgSess := w.open(cashier, ctgReg, 50_000)
	sale := testkit.JSON[pos.Sale](t, w.call("POST", "/v1/pos/registers/"+ctgReg.ID.String()+"/sales", cashier,
		map[string]any{"client_id": "c-2", "lines": []any{line(q, 1)}, "payments": []any{cash(50_000)}}, 201))
	if o := w.order(sale.OrderID); o.BranchID != w.ctg.ID || sale.CashierName == "" {
		t.Fatalf("CTG sale's order is %s's (cashier %q)", o.BranchID, sale.CashierName)
	}
	list := testkit.JSON[struct{ Data []pos.Sale }](t, w.call("GET", "/v1/pos/sales", cashier, nil, 200)).Data
	if len(list) != 1 || list[0].ID != sale.ID {
		t.Fatalf("the cashier lists sales %+v", list)
	}
	rcpt := testkit.JSON[pos.Receipt](t, w.call("GET", "/v1/pos/sales/"+sale.ID.String()+"/receipt", cashier, nil, 200))
	if rcpt.Number != "CTG-1-000001" || rcpt.Seller.Branch != "Chattogram Agrabad" || rcpt.Seller.Name != "Counter Test Ltd." || rcpt.Change != 10_000 ||
		rcpt.Customer != "Walk-in customer" || rcpt.Mushak63 {
		t.Fatalf("receipt %+v", rcpt)
	}
	// the cashier pays cash out for an expense and closes the shift; posting to revenue is no way round books.journal.post
	mv := "/v1/pos/sessions/" + ctgSess.ID.String() + "/cash-movements"
	w.problem("POST", mv, cashier, map[string]any{"kind": "in", "amount_minor": 1_000, "reason": "x", "account_code": "4100"}, 422, "account_not_allowed")
	w.call("POST", mv, cashier, map[string]any{"kind": "out", "amount_minor": 1_000, "reason": "tea", "account_code": "6900"}, 201)
	w.call("POST", "/v1/pos/sessions/"+ctgSess.ID.String()+"/close", cashier, map[string]any{"counted_cash_minor": 89_000}, 200)
}

// Forced RLS: pos rows of one workspace are invisible from another's transaction.
func TestPosRowLevelSecurity(t *testing.T) {
	w := newWorld(t)
	reg := w.register(w.owner, w.main, "MIR-1", nil)
	w.open(w.owner, reg, 0)
	other := testkit.NewTenant(t, w.env.DB)
	for _, table := range []string{"registers", "sessions", "sales", "sale_lines", "payments", "returns", "cash_movements"} {
		var n int
		if err := w.env.DB.InTenantReadTx(w.ctx, other, func(tx pgx.Tx) error {
			return tx.QueryRow(w.ctx, fmt.Sprintf(`SELECT count(*) FROM pos.%s`, table)).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatalf("pos.%s: another workspace sees %d rows", table, n)
		}
	}
	if n := w.count(`SELECT count(*) FROM pos.registers`); n != 1 {
		t.Fatalf("own registers %d", n)
	}
	var forced bool
	if err := w.env.DB.InPlatformReadTx(w.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT bool_and(relforcerowsecurity AND relrowsecurity) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = 'pos' AND c.relkind = 'r'`).Scan(&forced)
	}); err != nil || !forced {
		t.Fatalf("every pos table forces RLS: %v %v", forced, err)
	}
}

// POS outlets are counted for billing's warn-first limit (track B9): the branches with a register that is not
// archived — two registers of one branch are one outlet, a branch whose registers are all archived is none, and
// another workspace's registers never count. Other keys are not pos's to count.
func TestPOSOutletsCounted(t *testing.T) {
	w := newWorld(t)
	counter, ok := ports.MustGet[contracts.POSDays](w.env.Deps.Ports).(contracts.UsageCounter)
	if !ok {
		t.Fatal("pos's POSDays port does not count usage")
	}
	outlets := func() int64 {
		t.Helper()
		n, ok, err := counter.CountUsage(w.ctx, w.tid, contracts.LimitPOSOutlets, time.Time{}, time.Time{})
		if err != nil || !ok {
			t.Fatalf("count: %v %v", ok, err)
		}
		return n
	}
	if n := outlets(); n != 0 {
		t.Fatalf("%d outlets before any register", n)
	}
	w.register(w.owner, w.main, "OUT-1", nil)
	w.register(w.owner, w.main, "OUT-2", nil)
	if n := outlets(); n != 1 {
		t.Fatalf("two registers of one branch count %d outlets, want 1", n)
	}
	ctg := w.register(w.owner, w.ctg, "OUT-3", nil)
	if n := outlets(); n != 2 {
		t.Fatalf("%d outlets with registers at two branches, want 2", n)
	}
	w.call("PATCH", "/v1/pos/registers/"+ctg.ID.String(), w.owner, map[string]any{"archived": true}, 200)
	if n := outlets(); n != 1 {
		t.Fatalf("%d outlets after the second branch's only register was archived, want 1", n)
	}
	if n, ok, err := counter.CountUsage(w.ctx, uuid.New(), contracts.LimitPOSOutlets, time.Time{}, time.Time{}); err != nil || !ok || n != 0 {
		t.Fatalf("another workspace counts %d (%v %v)", n, ok, err)
	}
	if _, ok, err := counter.CountUsage(w.ctx, w.tid, contracts.LimitLocations, time.Time{}, time.Time{}); ok || err != nil {
		t.Fatalf("pos counted locations (%v %v)", ok, err)
	}
}

// The till's account is books' account of cash payments (BUG-1320): cash sales post to books' cash method account
// (books payment_method_accounts.cash), the variance, cash movements and late-sale corrections to pos's
// till_account_code. While they differ nothing is posted against the till: a session does not open, a posted cash
// movement, a close with a variance and a late sale's correction are refused (409 till_account_mismatch, naming both;
// the till holds the late sale and nothing of it is written); set alike, the till posts to that account. The register's
// own checks come first: an unknown register is 404, another branch's 403, as anywhere.
func TestTillAccountIsBooksCashAccount(t *testing.T) {
	w := newWorld(t)
	a := w.product("MIR-A", 1_000, 10, w.main.DefaultWarehouseID)
	reg := w.register(w.owner, w.main, "MIR-1", nil)
	sales := "/v1/pos/registers/" + reg.ID.String() + "/sales"
	// a shift counted and closed without the sale an offline device made in it, then the next shift
	t0 := w.env.Clock.Now()
	first := w.open(w.owner, reg, 0)
	w.env.Clock.Set(t0.Add(time.Hour))
	w.call("POST", "/v1/pos/sessions/"+first.ID.String()+"/close", w.owner, map[string]any{"counted_cash_minor": 0}, 200)
	w.env.Clock.Set(t0.Add(2 * time.Hour))
	ss := w.open(w.owner, reg, 50_000)
	late := map[string]any{"client_id": "mir-late", "session_id": first.ID, "sold_at": t0.Add(30 * time.Minute), "lines": []any{line(a, 1)},
		"payments": []any{cash(1_000)}}
	if _, err := w.env.Deps.Settings.Set(w.ctx, &w.tid, "books", map[string]any{"payment_method_accounts": map[string]any{"cash": "1102"}}, "test"); err != nil {
		t.Fatal(err)
	}
	mv := "/v1/pos/sessions/" + ss.ID.String() + "/cash-movements"
	rec := w.call("POST", mv, w.owner, map[string]any{"kind": "out", "amount_minor": 1_000, "reason": "tea", "account_code": "6900"}, 409)
	if p := testkit.JSON[map[string]any](t, rec); p["code"] != "till_account_mismatch" || p["till_account_code"] != "1101" || p["cash_account_code"] != "1102" {
		t.Fatalf("problem %v", p)
	}
	w.call("POST", mv, w.owner, map[string]any{"kind": "in", "amount_minor": 1_000, "reason": "from the safe"}, 201) // not posted: allowed
	w.problem("POST", "/v1/pos/sessions/"+ss.ID.String()+"/close", w.owner, map[string]any{"counted_cash_minor": 0}, 409, "till_account_mismatch")
	other := w.register(w.owner, w.main, "MIR-2", nil)
	w.problem("POST", "/v1/pos/registers/"+other.ID.String()+"/sessions", w.owner, map[string]any{"opening_float_minor": 0}, 409, "till_account_mismatch")
	w.problem("POST", "/v1/pos/registers/"+uuid.NewString()+"/sessions", w.owner, map[string]any{"opening_float_minor": 0}, 404, "not_found")
	cashier := w.member("ctg-cashier@counter.test", []string{"cashier"}, w.ctg.ID)
	w.problem("POST", "/v1/pos/registers/"+other.ID.String()+"/sessions", cashier, map[string]any{"opening_float_minor": 0}, 403, "branch_forbidden")
	// the late sale's correction would post to the till: refused whole, the till holds the sale
	w.problem("POST", sales, w.owner, late, 409, "till_account_mismatch")
	if n := w.count(`SELECT count(*) FROM pos.sales`); n != 0 {
		t.Fatalf("%d sales after the late sale was refused", n)
	}
	if n := w.count(`SELECT count(*) FROM sales.orders`); n != 0 {
		t.Fatalf("%d orders after the late sale was refused", n)
	}
	if r := testkit.JSON[pos.SessionReport](t, w.call("GET", "/v1/pos/sessions/"+first.ID.String()+"/report", w.owner, nil, 200)); r.Cash.ExpectedMinor != 0 ||
		r.LateSales != 0 {
		t.Fatalf("the closed session was restated %+v", r)
	}
	if ev := w.outbox(pos.EventSessionRestated); len(ev) != 0 {
		t.Fatalf("pos.session.restated %v", ev)
	}

	if _, err := w.env.Deps.Settings.Set(w.ctx, &w.tid, pos.ModuleID, map[string]any{"till_account_code": "1102",
		"cash_transfer_account_codes": []any{"1101", "1110", "1111"}}, "test"); err != nil {
		t.Fatal(err)
	}
	w.settle()
	petty := w.balance("1102")
	w.call("POST", mv, w.owner, map[string]any{"kind": "out", "amount_minor": 1_000, "reason": "tea", "account_code": "6900"}, 201)
	w.settle()
	if got := petty - w.balance("1102"); got != 1_000 {
		t.Fatalf("the cash paid out left 1102 by %d, want 1000", got)
	}
	w.open(w.owner, other, 0)
	// the held late sale goes through once they agree: its correction posts to the till's account, 1102
	sale := testkit.JSON[pos.Sale](t, w.call("POST", sales, w.owner, late, 201))
	if sale.SessionID != first.ID || !sale.Late || sale.LateEntryID == nil {
		t.Fatalf("late sale %+v", sale)
	}
	if n := w.count(`SELECT count(*) FROM books.journal_lines l JOIN books.accounts a ON a.id = l.account_id
		WHERE l.entry_id = $1 AND a.code = '1102' AND l.credit_minor = 1000`, *sale.LateEntryID); n != 1 {
		t.Fatalf("the late sale's correction credits 1102 on %d lines, want 1", n)
	}
}
