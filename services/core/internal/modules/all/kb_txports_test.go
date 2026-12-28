package all

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// portTypeName is the contracts port an expression's type names (contracts.X or *contracts.X), or "".
func portTypeName(e ast.Expr) string {
	if st, ok := e.(*ast.StarExpr); ok {
		e = st.X
	}
	if sel, ok := e.(*ast.SelectorExpr); ok {
		if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "contracts" {
			return sel.Sel.Name
		}
	}
	return ""
}

func isContextType(e ast.Expr) bool {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "context" && sel.Sel.Name == "Context"
}

// txModule is one module's code as the transaction scan needs it.
type txModule struct {
	name     string
	funcs    map[string][]*ast.FuncDecl // by name (methods of every receiver together: the scan over-approximates)
	fields   map[string]string          // struct field → the port its type is
	returns  map[string]string          // function or method → the port its first result is
	wrappers map[string]bool            // module functions that return db.WithTx(...) themselves (books' withTx)
}

func loadTxModule(t *testing.T, dir, name string) *txModule {
	t.Helper()
	m := &txModule{name: name, funcs: map[string][]*ast.FuncDecl{}, fields: map[string]string{}, returns: map[string]string{}, wrappers: map[string]bool{}}
	fset := token.NewFileSet()
	entries, err := os.ReadDir(dir)
	must.NoErr(t, err)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, e.Name()), nil, parser.SkipObjectResolution)
		must.NoErr(t, err)
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.StructType:
				for _, fl := range x.Fields.List {
					if p := portTypeName(fl.Type); p != "" {
						for _, id := range fl.Names {
							m.fields[id.Name] = p
						}
					}
				}
			case *ast.FuncDecl:
				m.funcs[x.Name.Name] = append(m.funcs[x.Name.Name], x)
				if x.Type.Results != nil && len(x.Type.Results.List) > 0 {
					if p := portTypeName(x.Type.Results.List[0].Type); p != "" {
						m.returns[x.Name.Name] = p
					}
				}
				if x.Body != nil && len(x.Body.List) == 1 {
					if r, ok := x.Body.List[0].(*ast.ReturnStmt); ok && len(r.Results) == 1 && isWithTxCall(r.Results[0], nil) {
						m.wrappers[x.Name.Name] = true
					}
				}
			}
			return true
		})
	}
	return m
}

// isWithTxCall: a call of db.WithTx (or of a module wrapper of it).
func isWithTxCall(e ast.Expr, wrappers map[string]bool) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	switch f := call.Fun.(type) {
	case *ast.SelectorExpr:
		if pkg, ok := f.X.(*ast.Ident); ok && pkg.Name == "db" && f.Sel.Name == "WithTx" {
			return true
		}
	case *ast.Ident:
		return wrappers[f.Name]
	}
	return false
}

// ctxParam is the name of a function's first context.Context parameter, or "".
func ctxParam(fn *ast.FuncDecl) string {
	for _, fl := range fn.Type.Params.List {
		if isContextType(fl.Type) && len(fl.Names) > 0 {
			return fl.Names[0].Name
		}
		return ""
	}
	return ""
}

// scanTxCoupledPorts: for each port (as contracts names it), the modules under root that call one of its methods with
// a context carrying their own transaction (db.WithTx, or a module's own wrapper of it), so the provider joins that
// transaction (db.InTenantTx; ADR-0002, hosting-topology.md MOD-1). The context is followed through assignments
// (tctx := db.WithTx(ctx, tx), sysCtx(tctx)) and into the module's own functions and methods whose first context
// parameter receives it, matched by name (so the scan errs on the side of listing). A port value is recognised by its
// declared type (a parameter, variable or struct field of type contracts.X), by ports.Get / MustGet[contracts.X], or
// by a module function whose first result is a port. Tests are left out.
func scanTxCoupledPorts(t *testing.T, root string) map[string]map[string]bool {
	t.Helper()
	out := map[string]map[string]bool{}
	entries, err := os.ReadDir(root)
	must.NoErr(t, err)
	for _, e := range entries {
		if !e.IsDir() || e.Name() == "all" {
			continue
		}
		m := loadTxModule(t, filepath.Join(root, e.Name()), e.Name())
		for port := range m.coupled() {
			if out[port] == nil {
				out[port] = map[string]bool{}
			}
			out[port][e.Name()] = true
		}
	}
	return out
}

func (m *txModule) coupled() map[string]bool {
	found := map[string]bool{}
	inTx := map[*ast.FuncDecl]bool{}
	var queue []*ast.FuncDecl
	var analyze func(fn *ast.FuncDecl, paramTx bool)
	analyze = func(fn *ast.FuncDecl, paramTx bool) {
		if fn.Body == nil {
			return
		}
		tx := map[string]bool{}
		if paramTx {
			if c := ctxParam(fn); c != "" {
				tx[c] = true
			}
		}
		vars := map[string]string{}
		for _, fl := range fn.Type.Params.List {
			if p := portTypeName(fl.Type); p != "" {
				for _, id := range fl.Names {
					vars[id.Name] = p
				}
			}
		}
		var holdsTx func(e ast.Expr) bool
		holdsTx = func(e ast.Expr) bool {
			hit := false
			ast.Inspect(e, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.Ident:
					if tx[x.Name] {
						hit = true
					}
				case *ast.CallExpr:
					if isWithTxCall(x, m.wrappers) {
						hit = true
					}
				case *ast.FuncLit:
					return false
				}
				return !hit
			})
			return hit
		}
		portOf := func(e ast.Expr) string {
			switch x := e.(type) {
			case *ast.Ident:
				return vars[x.Name]
			case *ast.SelectorExpr:
				return m.fields[x.Sel.Name]
			case *ast.CallExpr:
				switch f := x.Fun.(type) {
				case *ast.SelectorExpr:
					return m.returns[f.Sel.Name]
				case *ast.Ident:
					return m.returns[f.Name]
				case *ast.IndexExpr:
					if sel, ok := f.X.(*ast.SelectorExpr); ok {
						if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "ports" {
							return portTypeName(f.Index)
						}
					}
				}
			}
			return ""
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.AssignStmt:
				for i, r := range x.Rhs {
					if holdsTx(r) && i < len(x.Lhs) {
						if id, ok := x.Lhs[i].(*ast.Ident); ok {
							tx[id.Name] = true
						}
					}
					if p := portOf(r); p != "" && i < len(x.Lhs) {
						if id, ok := x.Lhs[i].(*ast.Ident); ok {
							vars[id.Name] = p
						}
					}
				}
			case *ast.ValueSpec:
				if p := portTypeName(x.Type); p != "" {
					for _, id := range x.Names {
						vars[id.Name] = p
					}
				}
			case *ast.CallExpr:
				if len(x.Args) == 0 || !holdsTx(x.Args[0]) {
					return true
				}
				var callee string
				switch f := x.Fun.(type) {
				case *ast.SelectorExpr:
					if p := portOf(f.X); p != "" {
						found[p] = true
						return true
					}
					callee = f.Sel.Name
				case *ast.Ident:
					callee = f.Name
				}
				for _, g := range m.funcs[callee] {
					if ctxParam(g) != "" && !inTx[g] {
						inTx[g] = true
						queue = append(queue, g)
					}
				}
			}
			return true
		})
	}
	for _, fns := range m.funcs {
		for _, fn := range fns {
			analyze(fn, false)
		}
	}
	for len(queue) > 0 {
		fn := queue[0]
		queue = queue[1:]
		analyze(fn, true)
	}
	return found
}

// txPortRow is one row of the overview's table of transaction-coupled ports (§10.3.1).
type txPortRow struct {
	line              int
	ports             []string
	provided, callers map[string]bool
}

// overviewTxPortRows reads "#### 10.3.1" of the architecture overview up to the next heading.
func overviewTxPortRows(t *testing.T, doc string) []txPortRow {
	t.Helper()
	var rows []txPortRow
	in := false
	for i, l := range strings.Split(doc, "\n") {
		if strings.HasPrefix(l, "#") {
			in = strings.HasPrefix(l, "#### 10.3.1 ")
			continue
		}
		if !in || !strings.HasPrefix(l, "| `") {
			continue
		}
		cells := strings.Split(strings.Trim(l, "|"), "|")
		if len(cells) != 3 {
			t.Errorf("kb/architecture/overview.md:%d: §10.3.1 row with %d cells, want 3 (port, provided by, called in the caller's transaction by)", i+1, len(cells))
			continue
		}
		r := txPortRow{line: i + 1, provided: words(cells[1]), callers: words(withoutParens(cells[2]))}
		for _, m := range portName.FindAllStringSubmatch(withoutParens(cells[0]), -1) {
			r.ports = append(r.ports, m[1])
		}
		rows = append(rows, r)
	}
	return rows
}

// hosting-topology.md MOD-1, MOD-11 (ADR-0034): the ports a module calls inside its own transaction tie provider and
// caller to one database transaction, so they decide what can ever run as a separate service. The overview lists them
// (§10.3.1); this fails when the scan finds a port called that way, or a module calling it so, that the table leaves
// out, or when the table names a port no module provides.
func TestOverviewListsEveryTransactionCoupledPort(t *testing.T) {
	needKB(t)
	uses := scanPortUses(t)
	coupled := scanTxCoupledPorts(t, "..")
	rows := overviewTxPortRows(t, readRepoFile(t, "kb/architecture/overview.md"))
	if len(rows) == 0 {
		t.Fatal("kb/architecture/overview.md: no §10.3.1 table of transaction-coupled ports")
	}
	listed := map[string]txPortRow{}
	for _, r := range rows {
		for _, p := range r.ports {
			key := portKey(p)
			if _, ok := uses.providers[key]; !ok {
				t.Errorf("kb/architecture/overview.md:%d: §10.3.1 lists %s, which no module provides", r.line, p)
			}
			for _, m := range sortedKeys(uses.providers[key]) {
				if !r.provided[m] {
					t.Errorf("kb/architecture/overview.md:%d: %s is provided by %s, not named in its row", r.line, p, m)
				}
			}
			listed[key] = r
		}
	}
	found := 0
	for port, callers := range coupled {
		key := portKey(port)
		if _, ok := uses.providers[key]; !ok {
			continue // a contracts type that is not a port (an enum, a DTO)
		}
		found++
		r, ok := listed[key]
		if !ok {
			t.Errorf("kb/architecture/overview.md §10.3.1 has no row for %s, which %s call inside their own transaction", port, strings.Join(sortedKeys(callers), ", "))
			continue
		}
		for _, m := range sortedKeys(callers) {
			if !r.callers[m] {
				t.Errorf("kb/architecture/overview.md:%d: %s is called inside %s's transaction, missing from its row", r.line, port, m)
			}
		}
	}
	// the scan itself still sees the cluster (a refactor that hid every call from it would pass the check above)
	if found < 8 || coupled["Orders"] == nil || coupled["Ledger"] == nil || coupled["Inventory"] == nil {
		t.Errorf("the transaction scan found only %d ports (Orders %v, Ledger %v, Inventory %v): has db.WithTx changed?", found, coupled["Orders"], coupled["Ledger"], coupled["Inventory"])
	}
}

// The scan on a module written for it: a port called with the transaction's context directly, through a variable, a
// struct field, a ports lookup, a getter, a module helper and a wrapped context are all found; a call with the plain
// context and a call inside a function literal that never sees the transaction are not.
func TestTxCoupledPortScan(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "shop")
	must.NoErr(t, os.MkdirAll(dir, 0o755))
	must.NoErr(t, os.WriteFile(filepath.Join(dir, "shop.go"), []byte(`package shop

type service struct {
	ledger contracts.Ledger
	d      deps
}

func (s *service) orders() contracts.Orders { return ports.MustGet[contracts.Orders](s.d.Ports) }

func sysCtx(ctx context.Context) context.Context { return ctx }

func (s *service) Sell(ctx context.Context) error {
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		tctx := sysCtx(db.WithTx(ctx, tx))
		s.orders().Transition(tctx, tid, id, "confirmed", "")
		s.ledger.Post(db.WithTx(ctx, tx), tid, in)
		if inv, ok := ports.Get[contracts.Inventory](s.d.Ports); ok {
			inv.Reserve(tctx, tid, lines)
		}
		var cat contracts.Catalog = s.catalog()
		cat.Product(tctx, tid, pid)
		s.pay(tctx, tid)
		return nil
	})
}

func (s *service) pay(ctx context.Context, tid uuid.UUID) {
	ports.MustGet[contracts.Payments](s.d.Ports).Charge(ctx, tid)
}

func (s *service) Outside(ctx context.Context, risk contracts.Risk) {
	risk.Assess(ctx, tid, in)
	go func() { ports.MustGet[contracts.Messenger](s.d.Ports).Send(context.Background(), tid) }()
}
`), 0o644))
	got := scanTxCoupledPorts(t, root)
	var names []string
	for p, by := range got {
		if !by["shop"] {
			t.Errorf("%s: callers %v", p, sortedKeys(by))
		}
		names = append(names, p)
	}
	sort.Strings(names)
	if strings.Join(names, ",") != "Catalog,Inventory,Ledger,Orders,Payments" {
		t.Errorf("found %v, want Catalog, Inventory, Ledger, Orders, Payments (not Risk, Messenger: their context has no transaction)", names)
	}
}
