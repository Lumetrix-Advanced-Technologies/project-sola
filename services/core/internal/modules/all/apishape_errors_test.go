package all

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// The error answers of each route, read from the source (handlers.txt, "!" lines): every problem a route's handler can
// build, wherever it is built. From the handler the analysis follows every call and every function value it names
// (an interface method of a core interface to every method of that name whose type has the interface's methods: class
// hierarchy analysis by name), and collects each apperr constructor call (its status and code), each apperr.Error
// literal, each field error (apperr.Field, an apperr.FieldError literal) and each package variable holding one (a
// sentinel such as ErrInsufficientStock). A code that is a parameter of the function it is built in is taken from the
// caller's argument (apperr.Field(name, "invalid_id", …) in httpx.URLParamUUID gets "id" from the handler), through
// any number of calls. It over-approximates (a code built on a path the request never takes still counts) and pins
// what the compaction must keep: a route that can answer 409 sku_taken today still can, and a route that cannot answer
// a code does not start to. Not listed per route: the codes apperr.From derives from driver errors (not_found from no
// rows, already_exists, reference_invalid, constraint_violation, retry, forbidden, timeout, canceled) and 500 internal,
// which any route touching the database can answer; the refusals of the route's middleware (routes.txt).

// errVal is one part of an error item: a constant, or the parameter p of the function the item was found in.
type errVal struct {
	s string
	p int // >= 0: a parameter
}

// errItem is one error a function can build: status and code, or ("field", field name, code) for a field error.
type errItem struct {
	status string
	a, b   errVal
	field  bool
}

func (it errItem) key() string {
	return fmt.Sprintf("%s|%t|%s|%d|%s|%d", it.status, it.field, it.a.s, it.a.p, it.b.s, it.b.p)
}

// text is the item as handlers.txt writes it ("409:sku_taken", "field:phone:invalid_phone"); a part still bound to a
// parameter is "?".
func (it errItem) text() string {
	v := func(x errVal) string {
		if x.p >= 0 {
			return "?"
		}
		return x.s
	}
	if it.field {
		return "field:" + v(it.a) + ":" + v(it.b)
	}
	return it.status + ":" + v(it.a)
}

// errEdge is a call (args set) or a reference to a function value (args nil) from one node to another.
type errEdge struct {
	from *errNode
	to   *errNode
	args []ast.Expr
	call bool
}

// errNode is a function declaration, or the function literal a route's handler is.
type errNode struct {
	fc      *funcCtx
	body    ast.Node
	local   []errItem
	edges   []errEdge
	callers []errEdge
	items   map[string]errItem
	linked  bool // edges built
}

// errAnalysis holds the nodes and the method index of the class hierarchy analysis.
type errAnalysis struct {
	prog      *program
	nodes     map[ast.Node]*errNode // by *ast.FuncDecl or *ast.FuncLit
	methods   map[string][]*funcCtx // program methods by name
	impls     map[string][]*funcCtx // interface method → implementations
	sentinels map[types.Object][]errItem
	unbound   map[string]int // where a code could not be resolved (logged)
}

const apperrPkg = corePkg + "internal/platform/apperr"

// errFixed are the apperr constructors with a fixed code (Internal is left out: 500 internal is any route's).
var errFixed = map[string]string{"NotFound": "404:not_found", "Invalid": "400:validation_failed",
	"Unauthorized": "401:unauthorized", "RateLimited": "429:rate_limited"}

// errDefault is the code a constructor with a code argument gives for "" (apperr.orDefault).
var errDefault = map[string]string{"Conflict": "conflict", "Forbidden": "forbidden", "UnauthorizedCode": "unauthorized",
	"Unprocessable": "unprocessable", "Unavailable": "unavailable"}

var (
	errOnce   sync.Once
	errShared *errAnalysis
)

// errorAnalysis is the analysis over the loaded source (built once per test binary).
func errorAnalysis(t *testing.T) *errAnalysis {
	prog, ctxs := loadProgram(t)
	errOnce.Do(func() { errShared = newErrAnalysis(prog, ctxs) })
	return errShared
}

func newErrAnalysis(prog *program, ctxs []*funcCtx) *errAnalysis {
	a := &errAnalysis{prog: prog, nodes: map[ast.Node]*errNode{}, methods: map[string][]*funcCtx{},
		impls: map[string][]*funcCtx{}, sentinels: map[types.Object][]errItem{}, unbound: map[string]int{}}
	for _, fc := range ctxs {
		if fc.decl.Recv != nil {
			a.methods[fc.decl.Name.Name] = append(a.methods[fc.decl.Name.Name], fc)
		}
	}
	// sentinels: package variables whose initialiser builds an apperr value
	pkgs := map[*sourcePkg]bool{}
	for _, fc := range ctxs {
		if pkgs[fc.pkg] {
			continue
		}
		pkgs[fc.pkg] = true
		for obj, init := range fc.pkgVar {
			var items []errItem
			a.localItems(&funcCtx{pkg: fc.pkg, params: map[types.Object]int{}, pkgVar: fc.pkgVar, prog: prog}, init, &items)
			a.sentinels[obj] = items
		}
	}
	return a
}

// node returns the analysed node of a function declaration (or of a route's function literal, body = its body).
func (a *errAnalysis) node(fc *funcCtx, key ast.Node, body ast.Node) *errNode {
	if n, ok := a.nodes[key]; ok {
		return n
	}
	n := &errNode{fc: fc, body: body, items: map[string]errItem{}}
	a.nodes[key] = n
	a.localItems(fc, body, &n.local)
	return n
}

// resolve gives the values an expression of fc can hold: constants, a parameter of fc, or "?" (logged).
func (a *errAnalysis) resolve(fc *funcCtx, e ast.Expr, dflt string) []errVal {
	if fc.decl == nil { // a package variable's initialiser: constants only
		if tv := fc.pkg.info.Types[ast.Unparen(e)]; tv.Value != nil && tv.Value.Kind() == constant.String {
			return []errVal{{s: orDefault(constant.StringVal(tv.Value), dflt), p: -1}}
		}
		a.unresolved(e)
		return []errVal{{s: "?", p: -1}}
	}
	v := fc.consts(e, 0, constant.String)
	switch {
	case v.ok && v.param >= 0:
		return []errVal{{p: v.param}}
	case v.ok:
		out := make([]errVal, 0, len(v.vals))
		for _, s := range v.vals {
			out = append(out, errVal{s: orDefault(strings.TrimPrefix(s, enumMark), dflt), p: -1})
		}
		return out
	}
	p := a.pattern(fc, e)
	if p == "?" {
		a.unresolved(e)
	}
	return []errVal{{s: p, p: -1}}
}

// pattern writes a value built at run time with its constant parts kept and each other part as "?": a field name
// such as f+".qty" or fmt.Sprintf("lines[%d].qty", i) is "?.qty" or "lines[?].qty".
func (a *errAnalysis) pattern(fc *funcCtx, e ast.Expr) string {
	e = ast.Unparen(e)
	info := fc.pkg.info
	if tv := info.Types[e]; tv.Value != nil && tv.Value.Kind() == constant.String {
		return constant.StringVal(tv.Value)
	}
	switch x := e.(type) {
	case *ast.BinaryExpr:
		if x.Op == token.ADD {
			return a.pattern(fc, x.X) + a.pattern(fc, x.Y)
		}
	case *ast.CallExpr:
		if tv := info.Types[x.Fun]; tv.IsType() && len(x.Args) == 1 {
			return a.pattern(fc, x.Args[0])
		}
		fn := calleeOf(info, x)
		if fn != nil && fn.FullName() == "fmt.Sprintf" && len(x.Args) > 0 {
			if tv := info.Types[x.Args[0]]; tv.Value != nil && tv.Value.Kind() == constant.String {
				args := x.Args[1:]
				return printfVerb.ReplaceAllStringFunc(constant.StringVal(tv.Value), func(verb string) string {
					if verb == "%%" {
						return "%"
					}
					if len(args) == 0 {
						return "?"
					}
					arg := args[0]
					args = args[1:]
					if v := fc.consts(arg, 0, constant.String); v.ok && v.param < 0 && len(v.vals) == 1 {
						return strings.TrimPrefix(v.vals[0], enumMark)
					}
					return "?"
				})
			}
		}
	}
	return "?"
}

// printfVerb matches one fmt verb (flags, width and precision included).
var printfVerb = regexp.MustCompile(`%[-+# 0]*[0-9*]*(\.[0-9*]*)?[a-zA-Z%]`)

func (a *errAnalysis) unresolved(e ast.Expr) { a.unbound[posKey(e)]++ }

func orDefault(s, d string) string {
	if s == "" && d != "" {
		return d
	}
	return s
}

// localItems collects the errors body builds itself (closures inside it included) and the sentinels it names.
func (a *errAnalysis) localItems(fc *funcCtx, body ast.Node, out *[]errItem) {
	info := fc.pkg.info
	ast.Inspect(body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.CallExpr:
			fn := calleeOf(info, x)
			if fn == nil || fn.Pkg() == nil || fn.Pkg().Path() != apperrPkg {
				return true
			}
			if fixed, ok := errFixed[fn.Name()]; ok {
				st, code, _ := strings.Cut(fixed, ":")
				*out = append(*out, errItem{status: st, a: errVal{s: code, p: -1}, b: errVal{p: -1}})
				return true
			}
			if fn.Name() == "Field" && len(x.Args) >= 2 {
				for _, f := range a.resolve(fc, x.Args[0], "") {
					for _, c := range a.resolve(fc, x.Args[1], "") {
						*out = append(*out, errItem{status: "field", field: true, a: f, b: c})
					}
				}
				return true
			}
			if c, ok := errorCtors[fn.Name()]; ok && c.arg < len(x.Args) {
				for _, v := range a.resolve(fc, x.Args[c.arg], errDefault[fn.Name()]) {
					*out = append(*out, errItem{status: c.status, a: v, b: errVal{p: -1}})
				}
			}
		case *ast.CompositeLit:
			named, ok := types.Unalias(info.TypeOf(x)).(*types.Named)
			if !ok || named.Obj().Pkg() == nil || named.Obj().Pkg().Path() != apperrPkg {
				return true
			}
			fields := map[string]ast.Expr{}
			for _, el := range x.Elts {
				if kv, isKV := el.(*ast.KeyValueExpr); isKV {
					if k, isID := kv.Key.(*ast.Ident); isID {
						fields[k.Name] = kv.Value
					}
				}
			}
			switch named.Obj().Name() {
			case "Error":
				status := "?"
				if k := fields["Kind"]; k != nil {
					if tv := info.Types[k]; tv.Value != nil {
						n, _ := constant.Int64Val(tv.Value)
						status = fmt.Sprint((&apperr.Error{Kind: apperr.Kind(n)}).Status())
					}
				}
				if c := fields["Code"]; c != nil {
					for _, v := range a.resolve(fc, c, "") {
						*out = append(*out, errItem{status: status, a: v, b: errVal{p: -1}})
					}
				}
			case "FieldError":
				if fields["Field"] != nil && fields["Code"] != nil {
					for _, f := range a.resolve(fc, fields["Field"], "") {
						for _, c := range a.resolve(fc, fields["Code"], "") {
							*out = append(*out, errItem{status: "field", field: true, a: f, b: c})
						}
					}
				}
			}
		}
		return true
	})
}

// link builds the edges of n: every call of a function in the source (an interface method to its implementations)
// and every function value named without being called.
func (a *errAnalysis) link(n *errNode) {
	info := n.fc.pkg.info
	called := map[ast.Expr]bool{}
	ast.Inspect(n.body, func(x ast.Node) bool {
		switch e := x.(type) {
		case *ast.CallExpr:
			fun := ast.Unparen(e.Fun)
			switch f := fun.(type) {
			case *ast.IndexExpr:
				fun = f.X
			case *ast.IndexListExpr:
				fun = f.X
			}
			called[fun] = true
			if sel, ok := fun.(*ast.SelectorExpr); ok {
				called[sel.Sel] = true
			}
			fn := calleeOf(info, e)
			if fn == nil {
				return true
			}
			for _, callee := range a.callees(fn) {
				a.edge(n, callee, e.Args, true)
			}
		case *ast.SelectorExpr:
			if called[e] {
				return true
			}
			called[e.Sel] = true
			if fn, ok := funcObject(info, e).(*types.Func); ok {
				for _, callee := range a.callees(fn.Origin()) {
					a.edge(n, callee, nil, false)
				}
			} else if v, ok := info.Uses[e.Sel].(*types.Var); ok {
				a.sentinel(n, v)
			}
		case *ast.Ident:
			if called[e] {
				return true
			}
			switch obj := info.Uses[e].(type) {
			case *types.Func:
				for _, callee := range a.callees(obj.Origin()) {
					a.edge(n, callee, nil, false)
				}
			case *types.Var:
				a.sentinel(n, obj)
			}
		}
		return true
	})
}

// sentinel adds the errors a package variable holds (looked up by position: the variable's own package and an
// importer see distinct objects).
func (a *errAnalysis) sentinel(n *errNode, v *types.Var) {
	if v.Parent() == nil || v.Pkg() == nil || v.Parent() != v.Pkg().Scope() {
		return
	}
	items, ok := a.sentinels[v]
	if !ok {
		items = a.sentinelByName(v)
	}
	n.local = append(n.local, items...)
}

func (a *errAnalysis) sentinelByName(v *types.Var) []errItem {
	for obj, items := range a.sentinels {
		if obj.Pkg() != nil && obj.Pkg().Path() == v.Pkg().Path() && obj.Name() == v.Name() {
			a.sentinels[v] = items
			return items
		}
	}
	a.sentinels[v] = nil
	return nil
}

// callees are the declarations a call of fn can run: fn itself, or for a method of an interface declared in the core
// module every method of that name on a type that has all of the interface's methods.
func (a *errAnalysis) callees(fn *types.Func) []*funcCtx {
	if fn.Pkg() != nil && fn.Pkg().Path() == apperrPkg {
		return nil // its constructors are items; From's codes are any route's
	}
	if fc := a.prog.funcs[fn.FullName()]; fc != nil {
		return []*funcCtx{fc}
	}
	sig, ok := fn.Type().(*types.Signature)
	if !ok || sig.Recv() == nil {
		return nil
	}
	iface, ok := sig.Recv().Type().Underlying().(*types.Interface)
	if !ok || fn.Pkg() == nil || !strings.HasPrefix(fn.Pkg().Path(), corePkg) {
		return nil
	}
	key := fn.FullName()
	if impls, done := a.impls[key]; done {
		return impls
	}
	var names []string
	for i := 0; i < iface.NumMethods(); i++ {
		names = append(names, iface.Method(i).Name())
	}
	var impls []*funcCtx
	seen := map[*funcCtx]bool{}
	for _, m := range a.methods[fn.Name()] {
		recv := m.pkg.info.Defs[m.decl.Name].(*types.Func).Type().(*types.Signature).Recv().Type()
		if p, isPtr := recv.(*types.Pointer); isPtr {
			recv = p.Elem()
		}
		ms := types.NewMethodSet(types.NewPointer(recv))
		all := true
		for _, name := range names {
			if ms.Lookup(m.pkg.info.Defs[m.decl.Name].Pkg(), name) == nil && !hasExported(ms, name) {
				all = false
				break
			}
		}
		if all && !seen[m] {
			seen[m] = true
			impls = append(impls, m)
		}
	}
	a.impls[key] = impls
	return impls
}

func hasExported(ms *types.MethodSet, name string) bool {
	for i := 0; i < ms.Len(); i++ {
		if ms.At(i).Obj().Name() == name {
			return true
		}
	}
	return false
}

func (a *errAnalysis) edge(from *errNode, to *funcCtx, args []ast.Expr, call bool) {
	callee := a.node(to, to.decl, to.decl.Body)
	e := errEdge{from: from, to: callee, args: args, call: call}
	from.edges = append(from.edges, e)
	callee.callers = append(callee.callers, e)
}

// bind turns an item of e.to into items of e.from: each part bound to a parameter takes the caller's argument.
func (a *errAnalysis) bind(it errItem, e errEdge) []errItem {
	part := func(v errVal) []errVal {
		if v.p < 0 {
			return []errVal{v}
		}
		if !e.call || v.p >= len(e.args) {
			return []errVal{{s: "?", p: -1}}
		}
		args := e.args[v.p : v.p+1]
		if sig := e.to.fc.pkg.info.Defs[e.to.fc.decl.Name].Type().(*types.Signature); sig.Variadic() && v.p == sig.Params().Len()-1 {
			args = e.args[v.p:]
		}
		var out []errVal
		for _, arg := range args {
			out = append(out, a.resolve(e.from.fc, arg, "")...)
		}
		return out
	}
	var out []errItem
	for _, x := range part(it.a) {
		if !it.field {
			out = append(out, errItem{status: it.status, a: x, b: it.b})
			continue
		}
		for _, y := range part(it.b) {
			out = append(out, errItem{status: it.status, field: true, a: x, b: y})
		}
	}
	return out
}

// root returns the node of a route's handler: its declaration, or the function literal it is (body).
func (a *errAnalysis) root(fc *funcCtx, body ast.Node) *errNode {
	var key ast.Node = fc.decl
	if body != fc.decl.Body {
		key = body
	}
	return a.node(fc, key, body)
}

// solve links every node reachable from roots, then propagates the items along the edges, callee to caller, until
// nothing changes.
func (a *errAnalysis) solve(roots []*errNode) {
	var order []*errNode
	stack := slices.Clone(roots)
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if n.linked {
			continue
		}
		n.linked = true
		a.link(n)
		order = append(order, n)
		for _, e := range n.edges {
			stack = append(stack, e.to)
		}
	}
	inWork := map[*errNode]bool{}
	for _, n := range order {
		inWork[n] = true
		for _, it := range n.local {
			n.items[it.key()] = it
		}
	}
	work := order
	for len(work) > 0 {
		n := work[0]
		work = work[1:]
		inWork[n] = false
		for _, e := range n.callers {
			changed := false
			for _, it := range n.items {
				for _, b := range a.bind(it, e) {
					if _, ok := e.from.items[b.key()]; !ok {
						e.from.items[b.key()] = b
						changed = true
					}
				}
			}
			if changed && !inWork[e.from] {
				inWork[e.from] = true
				work = append(work, e.from)
			}
		}
	}
}

// texts are a solved node's errors as handlers.txt writes them, sorted.
func (n *errNode) texts() []string {
	set := map[string]bool{}
	for _, it := range n.items {
		set[it.text()] = true
	}
	return slices.Sorted(maps.Keys(set))
}
