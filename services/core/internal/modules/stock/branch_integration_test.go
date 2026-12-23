package stock_test

import (
	"context"
	"io/fs"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/migrate"
	"github.com/patihash/owletly/core/internal/platform/migrations"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Branches (public beta, track B1): the default branch every workspace has, its link to the default warehouse, the
// CRUD and the invariants the console relies on.

// The deterministic default-branch id is computed twice — in Go (contracts.DefaultBranchID) and in SQL
// (platform.default_branch_id, so books, sales and pulse backfill without reading stock's schema) — and the two
// must never drift.
func TestDefaultBranchIDMatchesTheDatabase(t *testing.T) {
	h := newHarness(t)
	for _, tid := range []uuid.UUID{h.env.Tenant, uuid.New(), uuid.Nil, uuid.MustParse("ffffffff-ffff-ffff-ffff-ffffffffffff")} {
		var got uuid.UUID
		if err := h.env.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT platform.default_branch_id($1)`, tid).Scan(&got)
		}); err != nil {
			t.Fatal(err)
		}
		if want := contracts.DefaultBranchID(tid); got != want {
			t.Errorf("default_branch_id(%s) = %s in SQL, %s in Go", tid, got, want)
		}
		if got.Version() != 3 || got.Variant() != uuid.RFC4122 {
			t.Errorf("default_branch_id(%s) = %s: version %d variant %v, want a v3 RFC 4122 uuid", tid, got, got.Version(), got.Variant())
		}
	}
}

// Provisioning a workspace creates its default branch under the deterministic id, with the MAIN warehouse as its
// default warehouse; the Branches port answers the same; a second provisioning changes nothing.
func TestProvisioningCreatesTheDefaultBranch(t *testing.T) {
	h := newHarness(t)
	bs := call[pageOf[stock.Branch]](t, h, "GET", "/v1/stock/branches", h.owner, nil, 200)
	if len(bs.Data) != 1 {
		t.Fatalf("branches = %+v", bs.Data)
	}
	b := bs.Data[0]
	if b.ID != contracts.DefaultBranchID(h.env.Tenant) || !b.IsDefault || b.Code != "MAIN" || b.Name != "Main branch" {
		t.Fatalf("default branch = %+v", b)
	}
	if b.DefaultWarehouseID == nil || *b.DefaultWarehouseID != h.main.ID {
		t.Fatalf("default_warehouse_id = %v, want MAIN %s", b.DefaultWarehouseID, h.main.ID)
	}
	if h.main.BranchID != b.ID {
		t.Fatalf("MAIN warehouse branch = %s, want %s", h.main.BranchID, b.ID)
	}
	if b.Timezone != "Asia/Dhaka" || b.OpeningHours == nil {
		t.Fatalf("branch defaults = %+v", b)
	}
	h.action(t, h.env.Tenant, stock.ActionProvision, nil, false)
	again := call[pageOf[stock.Branch]](t, h, "GET", "/v1/stock/branches", h.owner, nil, 200)
	if len(again.Data) != 1 || again.Data[0].ID != b.ID {
		t.Fatalf("a second provisioning changed the branches: %+v", again.Data)
	}
	port, err := ports.Get[contracts.Branches](h.env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	def, err := port.DefaultBranch(ctx, h.env.Tenant)
	if err != nil || def.ID != b.ID || def.DefaultWarehouseID == nil || *def.DefaultWarehouseID != h.main.ID {
		t.Fatalf("port DefaultBranch = %+v, %v", def, err)
	}
	list, err := port.ListBranches(ctx, h.env.Tenant)
	if err != nil || len(list) != 1 || list[0].Code != "MAIN" {
		t.Fatalf("port ListBranches = %+v, %v", list, err)
	}
	if _, err := port.GetBranch(ctx, h.env.Tenant, uuid.New()); err == nil || !contracts.ErrBranchNotFound.Is(err) {
		t.Fatalf("GetBranch(unknown) = %v, want ErrBranchNotFound", err)
	}
	// a fresh tenant with nothing provisioned: DefaultBranch provisions it
	other := newTenant(t, h)
	od, err := port.DefaultBranch(ctx, other)
	if err != nil || od.ID != contracts.DefaultBranchID(other) || od.DefaultWarehouseID == nil {
		t.Fatalf("DefaultBranch(fresh tenant) = %+v, %v", od, err)
	}
	if evts := h.outbox(t, stock.EvtBranchCreated); len(evts) != 1 || evts[0]["branch_id"] != b.ID.String() || evts[0]["is_default"] != true {
		t.Fatalf("stock.branch.created events = %v", evts)
	}
}

// POST /branches creates the branch and its own default warehouse (or adopts one), PATCH edits and archives it; the
// default branch cannot be archived, a branch with stock cannot either, codes are unique, and another branch's
// default warehouse cannot be taken.
func TestBranchCRUD(t *testing.T) {
	h := newHarness(t)
	ctg := call[stock.Branch](t, h, "POST", "/v1/stock/branches", h.owner, map[string]any{"code": "ctg", "name": "Chattogram Agrabad",
		"address": map[string]any{"line1": "Plot 7", "district": "Chattogram", "country": "BD"}, "trade_licence": "TRAD/CCC/1", "bin": "001122334-0101",
		"phone": "+8801811000002", "opening_hours": map[string]string{"sat": "10:00-21:00", "fri": "closed"}}, 201)
	if ctg.Code != "CTG" || ctg.IsDefault || ctg.DefaultWarehouseID == nil || ctg.Timezone != "Asia/Dhaka" || ctg.BIN != "001122334-0101" {
		t.Fatalf("created branch = %+v", ctg)
	}
	wh := call[stock.WarehouseDetail](t, h, "GET", "/v1/stock/warehouses/"+ctg.DefaultWarehouseID.String(), h.owner, nil, 200)
	if wh.Code != "CTG" || wh.BranchID != ctg.ID || wh.IsDefault || len(wh.Locations) != 1 {
		t.Fatalf("branch warehouse = %+v", wh)
	}
	// the default branch keeps MAIN; the list puts the default first
	bs := call[pageOf[stock.Branch]](t, h, "GET", "/v1/stock/branches", h.owner, nil, 200)
	if len(bs.Data) != 2 || !bs.Data[0].IsDefault || bs.Data[1].ID != ctg.ID {
		t.Fatalf("branches = %+v", bs.Data)
	}

	// validation and uniqueness
	problem(t, h, "POST", "/v1/stock/branches", h.owner, map[string]any{"code": "CTG", "name": "Again"}, 409, "branch_code_taken")
	problem(t, h, "POST", "/v1/stock/branches", h.owner, map[string]any{"code": "SYL", "name": "Sylhet", "timezone": "Mars/Olympus"}, 400, "")
	problem(t, h, "POST", "/v1/stock/branches", h.owner, map[string]any{"code": "SYL", "name": "Sylhet", "opening_hours": map[string]string{"mon": "late"}}, 400, "")
	problem(t, h, "POST", "/v1/stock/branches", h.owner, map[string]any{"code": "bad code", "name": "x"}, 400, "")
	// a warehouse that is its branch's default cannot be adopted by another branch
	problem(t, h, "POST", "/v1/stock/branches", h.owner, map[string]any{"code": "SYL", "name": "Sylhet", "warehouse_id": h.main.ID}, 422, "branch_default_warehouse")
	// an extra MAIN-branch warehouse can be adopted: it moves to the new branch and becomes its default
	extra := call[stock.WarehouseDetail](t, h, "POST", "/v1/stock/warehouses", h.owner, map[string]any{"code": "SYL-GODOWN", "name": "Sylhet godown"}, 201)
	if extra.BranchID != contracts.DefaultBranchID(h.env.Tenant) {
		t.Fatalf("a warehouse created without branch_id went to %s", extra.BranchID)
	}
	syl := call[stock.Branch](t, h, "POST", "/v1/stock/branches", h.owner, map[string]any{"code": "SYL", "name": "Sylhet", "warehouse_id": extra.ID}, 201)
	if syl.DefaultWarehouseID == nil || *syl.DefaultWarehouseID != extra.ID {
		t.Fatalf("adopted branch = %+v", syl)
	}
	if w := call[stock.WarehouseDetail](t, h, "GET", "/v1/stock/warehouses/"+extra.ID.String(), h.owner, nil, 200); w.BranchID != syl.ID {
		t.Fatalf("adopted warehouse branch = %s, want %s", w.BranchID, syl.ID)
	}
	// the viewer may read, not write
	viewer := h.env.Token(t, "viewer")
	call[pageOf[stock.Branch]](t, h, "GET", "/v1/stock/branches", viewer, nil, 200)
	problem(t, h, "POST", "/v1/stock/branches", viewer, map[string]any{"code": "X", "name": "x"}, 403, "")

	// edits
	upd := call[stock.Branch](t, h, "PATCH", "/v1/stock/branches/"+ctg.ID.String(), h.owner, map[string]any{"name": "Chattogram Agrabad store",
		"opening_hours": map[string]string{"sun": "09:00-20:00"}, "timezone": "Asia/Dhaka"}, 200)
	if upd.Name != "Chattogram Agrabad store" || upd.OpeningHours["sun"] != "09:00-20:00" || upd.OpeningHours["sat"] != "" {
		t.Fatalf("patched branch = %+v", upd)
	}
	problem(t, h, "PATCH", "/v1/stock/branches/"+ctg.ID.String(), h.owner, map[string]any{"default_warehouse_id": h.main.ID}, 422, "branch_mismatch")
	problem(t, h, "PATCH", "/v1/stock/branches/"+uuid.New().String(), h.owner, map[string]any{"name": "x"}, 404, "")

	// default-branch invariants: exactly one, it cannot be archived nor un-defaulted; making another the default moves it
	main := bs.Data[0]
	problem(t, h, "PATCH", "/v1/stock/branches/"+main.ID.String(), h.owner, map[string]any{"archived": true}, 422, "default_branch")
	problem(t, h, "PATCH", "/v1/stock/branches/"+main.ID.String(), h.owner, map[string]any{"is_default": false}, 422, "default_required")
	call[stock.Branch](t, h, "PATCH", "/v1/stock/branches/"+ctg.ID.String(), h.owner, map[string]any{"is_default": true}, 200)
	bs = call[pageOf[stock.Branch]](t, h, "GET", "/v1/stock/branches", h.owner, nil, 200)
	defaults := 0
	for _, b := range bs.Data {
		if b.IsDefault {
			defaults++
			if b.ID != ctg.ID {
				t.Fatalf("default moved to %s, want CTG", b.Code)
			}
		}
	}
	if defaults != 1 {
		t.Fatalf("%d default branches", defaults)
	}
	call[stock.Branch](t, h, "PATCH", "/v1/stock/branches/"+main.ID.String(), h.owner, map[string]any{"is_default": true}, 200)

	// archive: refused while the branch's warehouses hold stock, allowed once empty; archived branches take no writes
	p := h.product(t, "BR-1", 500, nil)
	h.receive(t, p.ID, 3, 20000, ctg.DefaultWarehouseID)
	problem(t, h, "PATCH", "/v1/stock/branches/"+ctg.ID.String(), h.owner, map[string]any{"archived": true}, 422, "branch_has_stock")
	call[stock.Operation](t, h, "POST", "/v1/stock/moves", h.owner, map[string]any{"kind": "write_off", "lines": []map[string]any{
		{"product_id": p.ID, "qty": 3, "warehouse_id": ctg.DefaultWarehouseID}}}, 201)
	arch := call[stock.Branch](t, h, "PATCH", "/v1/stock/branches/"+ctg.ID.String(), h.owner, map[string]any{"archived": true}, 200)
	if arch.ArchivedAt == nil {
		t.Fatal("branch not archived")
	}
	live := call[pageOf[stock.Branch]](t, h, "GET", "/v1/stock/branches", h.owner, nil, 200)
	all := call[pageOf[stock.Branch]](t, h, "GET", "/v1/stock/branches?include_archived=true", h.owner, nil, 200)
	if len(live.Data) != 2 || len(all.Data) != 3 {
		t.Fatalf("live %d / all %d branches", len(live.Data), len(all.Data))
	}
	problem(t, h, "POST", "/v1/stock/warehouses", h.owner, map[string]any{"code": "CTG-2", "name": "x", "branch_id": ctg.ID}, 422, "branch_archived")
	problem(t, h, "POST", "/v1/stock/moves", h.owner, map[string]any{"kind": "receipt", "branch_id": ctg.ID, "lines": []map[string]any{
		{"product_id": p.ID, "qty": 1}}}, 422, "branch_archived")
	problem(t, h, "PATCH", "/v1/stock/branches/"+ctg.ID.String(), h.owner, map[string]any{"is_default": true}, 422, "branch_archived")
	restored := call[stock.Branch](t, h, "PATCH", "/v1/stock/branches/"+ctg.ID.String(), h.owner, map[string]any{"archived": false}, 200)
	if restored.ArchivedAt != nil {
		t.Fatal("branch not restored")
	}
	// the branch's default warehouse cannot be archived under it
	problem(t, h, "PATCH", "/v1/stock/warehouses/"+ctg.DefaultWarehouseID.String(), h.owner, map[string]any{"archived": true}, 422, "branch_default_warehouse")

	if created := h.outbox(t, stock.EvtBranchCreated); len(created) != 3 { // MAIN (provisioning), CTG, SYL
		t.Fatalf("stock.branch.created events = %d", len(created))
	}
	updated := h.outbox(t, stock.EvtBranchUpdated)
	if len(updated) < 5 || updated[len(updated)-1]["branch_id"] != ctg.ID.String() || updated[len(updated)-1]["archived"] != false {
		t.Fatalf("stock.branch.updated events = %v", updated)
	}
}

// Every operation carries the branch it was done for: its warehouse's when the lines name one, the explicit
// branch_id of POST /moves (whose default warehouse takes lines that name none), never another branch's warehouse;
// /operations and /moves filter by it and stock.move.completed carries it.
func TestOperationsCarryTheirBranch(t *testing.T) {
	h := newHarness(t)
	mainBranch := contracts.DefaultBranchID(h.env.Tenant)
	ctg := call[stock.Branch](t, h, "POST", "/v1/stock/branches", h.owner, map[string]any{"code": "CTG", "name": "Chattogram"}, 201)
	p := h.product(t, "OPB-1", 800, nil)

	// derived from the warehouse
	op1 := h.receive(t, p.ID, 5, 30000, ctg.DefaultWarehouseID)
	if op1.BranchID != ctg.ID {
		t.Fatalf("receipt into CTG has branch %s, want %s", op1.BranchID, ctg.ID)
	}
	op2 := h.receive(t, p.ID, 2, 30000, nil)
	if op2.BranchID != mainBranch {
		t.Fatalf("receipt into MAIN has branch %s, want the default %s", op2.BranchID, mainBranch)
	}
	// explicit branch, no warehouse on the line: the branch's default warehouse
	op3 := call[stock.Operation](t, h, "POST", "/v1/stock/moves", h.owner, map[string]any{"kind": "receipt", "branch_id": ctg.ID,
		"lines": []map[string]any{{"product_id": p.ID, "qty": 4, "unit_cost_minor": 30000}}}, 201)
	if op3.BranchID != ctg.ID || op3.WarehouseID == nil || *op3.WarehouseID != *ctg.DefaultWarehouseID {
		t.Fatalf("branch receipt = %+v", op3)
	}
	if got := h.available(t, p.ID, ctg.DefaultWarehouseID); got != q(9) {
		t.Fatalf("CTG available = %s, want 9", got)
	}
	// explicit branch against another branch's warehouse: refused — whichever line names it (the first line decides
	// the operation's warehouse; a later line in MAIN's warehouse is no less a mismatch), for receipts, counts,
	// write-offs and the source of a transfer alike
	problem(t, h, "POST", "/v1/stock/moves", h.owner, map[string]any{"kind": "receipt", "branch_id": ctg.ID,
		"lines": []map[string]any{{"product_id": p.ID, "qty": 1, "warehouse_id": h.main.ID}}}, 422, "branch_mismatch")
	p2 := h.product(t, "OPB-2", 500, nil)
	problem(t, h, "POST", "/v1/stock/moves", h.owner, map[string]any{"kind": "receipt", "branch_id": ctg.ID,
		"lines": []map[string]any{{"product_id": p.ID, "qty": 1, "unit_cost_minor": 30000},
			{"product_id": p2.ID, "qty": 1, "unit_cost_minor": 20000, "warehouse_id": h.main.ID}}}, 422, "branch_mismatch")
	problem(t, h, "POST", "/v1/stock/moves", h.owner, map[string]any{"kind": "adjustment", "branch_id": ctg.ID,
		"lines": []map[string]any{{"product_id": p.ID, "qty": 1}, {"product_id": p.ID, "qty": -1, "warehouse_id": h.main.ID}}}, 422, "branch_mismatch")
	problem(t, h, "POST", "/v1/stock/moves", h.owner, map[string]any{"kind": "transfer", "branch_id": ctg.ID,
		"lines": []map[string]any{{"product_id": p.ID, "qty": 1, "to_warehouse_id": h.main.ID},
			{"product_id": p.ID, "qty": 1, "from_warehouse_id": h.main.ID, "to_warehouse_id": *ctg.DefaultWarehouseID}}}, 422, "branch_mismatch")
	problem(t, h, "POST", "/v1/stock/moves", h.owner, map[string]any{"kind": "receipt", "branch_id": uuid.New(),
		"lines": []map[string]any{{"product_id": p.ID, "qty": 1}}}, 404, "")
	if got := h.available(t, p.ID, ctg.DefaultWarehouseID); got != q(9) {
		t.Fatalf("a refused operation moved stock: CTG available = %s, want 9", got)
	}
	// a transfer from the branch (default warehouse) to MAIN is the branch's operation: goods may be sent to
	// another branch's warehouse (the destination), on every line
	op4 := call[stock.Operation](t, h, "POST", "/v1/stock/moves", h.owner, map[string]any{"kind": "transfer", "branch_id": ctg.ID,
		"lines": []map[string]any{{"product_id": p.ID, "qty": 1, "to_warehouse_id": h.main.ID}}}, 201)
	if op4.BranchID != ctg.ID || len(op4.Moves) != 1 || op4.Moves[0].BranchID != ctg.ID {
		t.Fatalf("branch transfer = %+v", op4)
	}

	// filters
	ops := call[pageOf[stock.Operation]](t, h, "GET", "/v1/stock/operations?branch_id="+ctg.ID.String(), h.owner, nil, 200)
	if len(ops.Data) != 3 {
		t.Fatalf("CTG operations = %d, want 3", len(ops.Data))
	}
	for _, o := range ops.Data {
		if o.BranchID != ctg.ID {
			t.Fatalf("operation %s has branch %s", o.ID, o.BranchID)
		}
	}
	mainOps := call[pageOf[stock.Operation]](t, h, "GET", "/v1/stock/operations?branch_id="+mainBranch.String(), h.owner, nil, 200)
	if len(mainOps.Data) != 1 || mainOps.Data[0].ID != op2.ID {
		t.Fatalf("MAIN operations = %+v", mainOps.Data)
	}
	moves := call[pageOf[stock.Move]](t, h, "GET", "/v1/stock/moves?branch_id="+ctg.ID.String(), h.owner, nil, 200)
	if len(moves.Data) != 3 {
		t.Fatalf("CTG moves = %d, want 3", len(moves.Data))
	}
	for _, m := range moves.Data {
		if m.BranchID != ctg.ID {
			t.Fatalf("move %s has branch %s", m.ID, m.BranchID)
		}
	}
	problem(t, h, "GET", "/v1/stock/moves?branch_id=nope", h.owner, nil, 400, "")

	// the event books posts COGS from names the branch
	evts := h.outbox(t, stock.EvtMoveCompleted)
	if len(evts) != 4 {
		t.Fatalf("stock.move.completed events = %d", len(evts))
	}
	if evts[0]["branch_id"] != ctg.ID.String() || evts[1]["branch_id"] != mainBranch.String() || evts[3]["branch_id"] != ctg.ID.String() {
		t.Fatalf("event branches = %v %v %v", evts[0]["branch_id"], evts[1]["branch_id"], evts[3]["branch_id"])
	}
}

// Migration 0003 on a database that already has warehouses and operations: every tenant gets its default branch
// under the deterministic id, named after its default warehouse; every warehouse joins it and becomes (the default
// one) the branch's default warehouse; operations take their warehouse's branch, the default branch without one.
func TestBranchMigrationBackfillsASeededDatabase(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	// an owner pool on a throw-away database with the platform and stock migrations BEFORE 0003
	database := testkit.NewDB(t) // platform only: no module registered
	owner, err := db.Open(ctx, testkit.URL(database), db.Options{Admin: true, MaxConns: 2, AppName: "branch-backfill"})
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	full, err := fs.Sub(stock.New().Migrations(), "migrations")
	if err != nil {
		t.Fatal(err)
	}
	before := fstest.MapFS{}
	for _, name := range []string{"0001_schema.sql", "0002_init.sql"} {
		b, err := fs.ReadFile(full, name)
		if err != nil {
			t.Fatal(err)
		}
		before[name] = &fstest.MapFile{Data: b}
	}
	runner := migrate.New(owner.Pool(), testkit.Logger())
	platformSrc := migrate.Source{Module: migrate.PlatformModule, FS: migrations.FS}
	if _, err := runner.Up(ctx, []migrate.Source{platformSrc, {Module: stock.ModuleID, FS: before}}); err != nil {
		t.Fatalf("migrate to 0002: %v", err)
	}

	// two tenants: one with MAIN (default) + CTG and three operations, one with no warehouse at all
	t1, t2 := testkit.NewTenant(t, database), testkit.NewTenant(t, database)
	main, ctg, opMain, opCtg, opNone := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	if err := owner.InPlatformTx(ctx, func(tx pgx.Tx) error {
		for _, q := range []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO stock.warehouses (id, tenant_id, code, name, address, is_default, created_at, updated_at)
			  VALUES ($1, $2, 'MAIN', 'Dhaka-Mirpur Main', '{"line1":"House 14"}', true, now(), now())`, []any{main, t1}},
			{`INSERT INTO stock.warehouses (id, tenant_id, code, name, is_default, created_at, updated_at)
			  VALUES ($1, $2, 'CTG', 'Chattogram Hub', false, now(), now())`, []any{ctg, t1}},
			{`INSERT INTO stock.operations (id, tenant_id, kind, state, warehouse_id, created_at, updated_at, done_at)
			  VALUES ($1, $2, 'receipt', 'done', $3, now(), now(), now())`, []any{opMain, t1, main}},
			{`INSERT INTO stock.operations (id, tenant_id, kind, state, warehouse_id, created_at, updated_at, done_at)
			  VALUES ($1, $2, 'receipt', 'done', $3, now(), now(), now())`, []any{opCtg, t1, ctg}},
			{`INSERT INTO stock.operations (id, tenant_id, kind, state, created_at, updated_at, done_at)
			  VALUES ($1, $2, 'adjustment', 'done', now(), now(), now())`, []any{opNone, t1}},
		} {
			if _, err := tx.Exec(ctx, q.sql, q.args...); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := runner.Up(ctx, []migrate.Source{platformSrc, {Module: stock.ModuleID, FS: full}}); err != nil {
		t.Fatalf("migrate 0003: %v", err)
	}
	type row struct {
		id, dw   uuid.UUID
		name     string
		isDef    bool
		whBranch map[uuid.UUID]uuid.UUID
		opBranch map[uuid.UUID]uuid.UUID
	}
	read := func(tid uuid.UUID) row {
		var r row
		var dw *uuid.UUID
		// read through the runtime (app) pool: the owner is a superuser in dev and would bypass RLS
		if err := database.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
			if err := tx.QueryRow(ctx, `SELECT id, name, is_default, default_warehouse_id FROM stock.branches`).Scan(&r.id, &r.name, &r.isDef, &dw); err != nil {
				return err
			}
			r.whBranch, r.opBranch = map[uuid.UUID]uuid.UUID{}, map[uuid.UUID]uuid.UUID{}
			rows, err := tx.Query(ctx, `SELECT id, branch_id FROM stock.warehouses`)
			if err != nil {
				return err
			}
			for rows.Next() {
				var w, b uuid.UUID
				if err := rows.Scan(&w, &b); err != nil {
					return err
				}
				r.whBranch[w] = b
			}
			rows.Close()
			rows, err = tx.Query(ctx, `SELECT id, branch_id FROM stock.operations`)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var o, b uuid.UUID
				if err := rows.Scan(&o, &b); err != nil {
					return err
				}
				r.opBranch[o] = b
			}
			return rows.Err()
		}); err != nil {
			t.Fatal(err)
		}
		if dw != nil {
			r.dw = *dw
		}
		return r
	}
	r1 := read(t1)
	if r1.id != contracts.DefaultBranchID(t1) || !r1.isDef || r1.name != "Dhaka-Mirpur Main" || r1.dw != main {
		t.Fatalf("tenant 1 default branch = %+v", r1)
	}
	if r1.whBranch[main] != r1.id || r1.whBranch[ctg] != r1.id || len(r1.whBranch) != 2 {
		t.Fatalf("tenant 1 warehouses' branches = %v", r1.whBranch)
	}
	if r1.opBranch[opMain] != r1.id || r1.opBranch[opCtg] != r1.id || r1.opBranch[opNone] != r1.id {
		t.Fatalf("tenant 1 operations' branches = %v", r1.opBranch)
	}
	r2 := read(t2)
	if r2.id != contracts.DefaultBranchID(t2) || !r2.isDef || r2.name != "Main branch" || r2.dw != uuid.Nil || len(r2.whBranch) != 0 {
		t.Fatalf("tenant 2 (no warehouse) default branch = %+v", r2)
	}
	// RLS: the second tenant sees only its own branch
	var n int
	if err := database.InTenantReadTx(ctx, t2, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM stock.branches`).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("tenant 2 sees %d branches", n)
	}
}

// Billing's warn-first limits (P2-14, D-1059): the ERP tiers publish "1 location" / "up to 3 locations", and stock
// counts them through its Branches port — the warehouses in use (every live branch has a live default warehouse, so
// a branch is never counted twice); an archived warehouse is not a location any more. Nothing is refused.
func TestBranchesCountLocations(t *testing.T) {
	h := newHarness(t)
	impl, err := ports.Get[contracts.Branches](h.env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	counter, ok := impl.(contracts.UsageCounter)
	if !ok {
		t.Fatalf("%T does not count usage", impl)
	}
	locations := func() int64 {
		t.Helper()
		n, ok, err := counter.CountUsage(ctx, h.env.Tenant, contracts.LimitLocations, time.Time{}, time.Time{})
		if err != nil || !ok {
			t.Fatalf("count locations: %d ok=%v err=%v", n, ok, err)
		}
		return n
	}
	if n := locations(); n != 1 {
		t.Fatalf("a provisioned workspace has %d locations, want 1 (MAIN)", n)
	}
	ctg := call[stock.Branch](t, h, "POST", "/v1/stock/branches", h.owner, map[string]any{"code": "CTG", "name": "Chattogram"}, 201)
	if n := locations(); n != 2 {
		t.Fatalf("after a second branch (with its default warehouse): %d locations, want 2", n)
	}
	w2 := call[stock.WarehouseDetail](t, h, "POST", "/v1/stock/warehouses", h.owner, map[string]any{"code": "MAIN2", "name": "Overflow store"}, 201)
	if n := locations(); n != 3 {
		t.Fatalf("after a second warehouse of MAIN: %d locations, want 3", n)
	}
	call[stock.WarehouseDetail](t, h, "PATCH", "/v1/stock/warehouses/"+w2.ID.String(), h.owner, map[string]any{"archived": true}, 200)
	if n := locations(); n != 2 {
		t.Fatalf("an archived warehouse still counts: %d locations, want 2", n)
	}
	if ctg.DefaultWarehouseID == nil {
		t.Fatal("CTG has no default warehouse")
	}
	// only its own key
	for _, other := range []string{contracts.LimitSeats, contracts.LimitOrdersPerMonth, "warehouses", ""} {
		if n, ok, err := counter.CountUsage(ctx, h.env.Tenant, other, time.Time{}, time.Time{}); ok || err != nil || n != 0 {
			t.Fatalf("counting %q = %d ok=%v err=%v, want not counted", other, n, ok, err)
		}
	}
	// another tenant's warehouses are not this workspace's
	if n, ok, err := counter.CountUsage(ctx, uuid.New(), contracts.LimitLocations, time.Time{}, time.Time{}); err != nil || !ok || n != 0 {
		t.Fatalf("a tenant without stock: %d ok=%v err=%v", n, ok, err)
	}
}
