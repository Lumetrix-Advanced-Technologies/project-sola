package all

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/constant"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
)

// The source analysis behind the API-shape snapshot (apishape_test.go): it type-checks every non-test package of the
// Go module (go/types over the compiler's export data, standard library only) and follows values through the code to
// the constants and the static types they come from. A value's static type gives its JSON shape (json tags,
// omitempty, a type with its own MarshalJSON by what that method marshals; a map literal with constant keys by its
// keys). The event analysis (apishape_events_test.go) and the HTTP analysis (apishape_http_test.go) build on it.
const corePkg = "github.com/patihash/owletly/core/"

// sourcePkg is one type-checked package.
type sourcePkg struct {
	path  string
	files []*ast.File
	info  *types.Info
}

var (
	loadOnce   sync.Once
	loadedPkgs []*sourcePkg
	loadErr    error
	sourceFset = token.NewFileSet() // the positions of every loaded file
)

// loadSource type-checks every non-test package of services/core except the test kits (once per test binary).
func loadSource(t *testing.T) []*sourcePkg {
	t.Helper()
	loadOnce.Do(func() { loadedPkgs, loadErr = typeCheckModule() })
	if loadErr != nil {
		t.Fatalf("snapshot tool: %v", loadErr)
	}
	return loadedPkgs
}

func typeCheckModule() ([]*sourcePkg, error) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(goBin, "list", "-export", "-deps", "-json=ImportPath,Export,Dir,GoFiles,Standard", "./...")
	cmd.Dir = filepath.Join("..", "..", "..") // services/core
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list: %v: %s", err, stderr.String())
	}
	type listed struct {
		ImportPath, Export, Dir string
		GoFiles                 []string
		Standard                bool
	}
	exports := map[string]string{}
	var targets []listed
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var p listed
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			return nil, err
		}
		exports[p.ImportPath] = p.Export
		if strings.HasPrefix(p.ImportPath, corePkg) && !strings.Contains(p.ImportPath, "/testkit") {
			targets = append(targets, p)
		}
	}
	fset := sourceFset
	imp := importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) {
		f, ok := exports[path]
		if !ok || f == "" {
			return nil, fmt.Errorf("no export data for %s", path)
		}
		return os.Open(f)
	})
	var pkgs []*sourcePkg
	for _, p := range targets {
		sp := &sourcePkg{path: p.ImportPath, info: &types.Info{
			Types: map[ast.Expr]types.TypeAndValue{}, Defs: map[*ast.Ident]types.Object{},
			Uses: map[*ast.Ident]types.Object{}, Selections: map[*ast.SelectorExpr]*types.Selection{},
			Instances: map[*ast.Ident]types.Instance{}, // substFor binds a generic callee's type parameters from these
		}}
		for _, name := range p.GoFiles {
			f, err := parser.ParseFile(fset, filepath.Join(p.Dir, name), nil, parser.SkipObjectResolution)
			if err != nil {
				return nil, err
			}
			sp.files = append(sp.files, f)
		}
		conf := types.Config{Importer: imp.(types.ImporterFrom), Error: func(error) {}}
		if _, err := conf.Check(p.ImportPath, fset, sp.files, sp.info); err != nil {
			return nil, fmt.Errorf("type-check %s: %w", p.ImportPath, err)
		}
		pkgs = append(pkgs, sp)
	}
	return pkgs, nil
}

// resolved is what an argument resolves to inside a function: constant strings / payload shapes, or a parameter.
type resolved struct {
	vals  []string
	param int // -1: not a parameter
	ok    bool
}

// funcCtx is one function declaration under analysis.
type funcCtx struct {
	pkg    *sourcePkg
	decl   *ast.FuncDecl
	params map[types.Object]int
	pkgVar map[types.Object]ast.Expr // the package's variables with their initialiser
	prog   *program
	subst  *substEnv // the type arguments of the call being followed into a generic function (nil: none)
}

// self is the full name of the function fc declares.
func (fc *funcCtx) self() string { return fc.pkg.info.Defs[fc.decl.Name].(*types.Func).FullName() }

// substEnv maps the type parameters of a generic function (or of a generic type's method) to the type arguments of one
// call or instance; the arguments are written in the caller's terms, so they are shaped in the parent environment.
type substEnv struct {
	m      map[*types.TypeParam]types.Type
	parent *substEnv
}

// program indexes every function declaration (by types.Func.FullName) and every value written to a struct field (by
// "<type>.<field>": composite literals and assignments), so a value can be followed through a function's results and
// through a struct such as a list of pending events.
type program struct {
	funcs   map[string]*funcCtx
	fields  map[string][]fieldSite
	callers map[string][]callSite
}

type callSite struct {
	fc   *funcCtx
	call *ast.CallExpr
}

type fieldSite struct {
	fc   *funcCtx
	lit  *ast.CompositeLit // nil for an assignment
	expr ast.Expr
}

// fieldKey names the field of a struct type (through a pointer); "" when t is no named struct.
func fieldKey(t types.Type, field string) string {
	t = types.Unalias(t)
	if p, ok := t.(*types.Pointer); ok {
		t = types.Unalias(p.Elem())
	}
	n, ok := t.(*types.Named)
	if !ok {
		return ""
	}
	if _, isStruct := n.Underlying().(*types.Struct); !isStruct {
		return ""
	}
	return types.TypeString(n.Origin(), nil) + "." + field
}

// indexFields records the field values written in fc.
func (prog *program) indexFields(fc *funcCtx) {
	info := fc.pkg.info
	ast.Inspect(fc.decl.Body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.CallExpr:
			if fn := calleeOf(info, x); fn != nil {
				prog.callers[fn.FullName()] = append(prog.callers[fn.FullName()], callSite{fc, x})
			}
		case *ast.CompositeLit:
			t := info.TypeOf(x)
			if t == nil {
				return true
			}
			st, ok := t.Underlying().(*types.Struct)
			if !ok {
				return true
			}
			for i, el := range x.Elts {
				name, val := "", el
				if kv, isKV := el.(*ast.KeyValueExpr); isKV {
					id, _ := kv.Key.(*ast.Ident)
					if id == nil {
						continue
					}
					name, val = id.Name, kv.Value
				} else if i < st.NumFields() {
					name = st.Field(i).Name()
				}
				if k := fieldKey(t, name); k != "" {
					prog.fields[k] = append(prog.fields[k], fieldSite{fc: fc, lit: x, expr: val})
				}
			}
		case *ast.AssignStmt:
			if len(x.Lhs) != len(x.Rhs) {
				return true
			}
			for i, l := range x.Lhs {
				sel, ok := l.(*ast.SelectorExpr)
				if !ok || info.Selections[sel] == nil || info.Selections[sel].Kind() != types.FieldVal {
					continue
				}
				if k := fieldKey(info.TypeOf(sel.X), sel.Sel.Name); k != "" {
					prog.fields[k] = append(prog.fields[k], fieldSite{fc: fc, expr: x.Rhs[i]})
				}
			}
		}
		return true
	})
}

// fieldOf returns the field key of a selector x.f reading a struct field.
func (fc *funcCtx) fieldOf(e ast.Expr) (string, *ast.SelectorExpr) {
	sel, ok := ast.Unparen(e).(*ast.SelectorExpr)
	if !ok {
		return "", nil
	}
	s := fc.pkg.info.Selections[sel]
	if s == nil || s.Kind() != types.FieldVal {
		return "", nil
	}
	return fieldKey(fc.pkg.info.TypeOf(sel.X), sel.Sel.Name), sel
}

// sites returns the values written to the field a selector reads. When the selector reads the value variable of a
// range over a slice (for _, e := range evs), only the struct literals that slice can hold count: those put into it in
// this function, or, for a parameter, those its callers pass (every literal of the type when the slice is a field).
func (fc *funcCtx) sites(key string, sel *ast.SelectorExpr) []fieldSite {
	all := fc.prog.fields[key]
	id, ok := ast.Unparen(sel.X).(*ast.Ident)
	if !ok {
		return all
	}
	obj := fc.pkg.info.Uses[id]
	var ranged ast.Expr
	ast.Inspect(fc.decl.Body, func(n ast.Node) bool {
		if rs, ok := n.(*ast.RangeStmt); ok {
			if v, isID := rs.Value.(*ast.Ident); isID && fc.pkg.info.Defs[v] == obj {
				ranged = rs.X
			}
		}
		return ranged == nil
	})
	if ranged == nil {
		return all
	}
	lits := map[*ast.CompositeLit]bool{}
	fc.literalsIn(ranged, lits, 0)
	if len(lits) == 0 { // a slice held in a struct field (range t.events): any literal of the type
		return all
	}
	var out []fieldSite
	for _, s := range all {
		if s.lit != nil && lits[s.lit] {
			out = append(out, s)
		}
	}
	return out
}

// literalsIn collects the composite literals an expression can carry: written in it, assigned to the local it names
// (also from a call's results: evs, err := s.transition(…)), returned by the function it calls, or passed by the
// callers for the parameter it names.
func (fc *funcCtx) literalsIn(e ast.Expr, lits map[*ast.CompositeLit]bool, depth int) {
	if depth > 4 {
		return
	}
	info := fc.pkg.info
	ast.Inspect(e, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.CompositeLit:
			lits[x] = true
		case *ast.CallExpr:
			fc.resultLiterals(x, 0, lits, depth+1)
		case *ast.Ident:
			obj := info.Uses[x]
			if obj == nil {
				return true
			}
			if i, isParam := fc.params[obj]; isParam {
				self := fc.self()
				for _, c := range fc.prog.callers[self] {
					if i < len(c.call.Args) {
						c.fc.literalsIn(c.call.Args[i], lits, depth+1)
					}
				}
				return true
			}
			if v, isVar := obj.(*types.Var); !isVar || v.Parent() == nil || v.Parent() == v.Pkg().Scope() {
				return true
			}
			ast.Inspect(fc.decl.Body, func(n ast.Node) bool {
				switch s := n.(type) {
				case *ast.AssignStmt:
					for i, l := range s.Lhs {
						id, isID := l.(*ast.Ident)
						if !isID || (info.Defs[id] != obj && info.Uses[id] != obj) {
							continue
						}
						if len(s.Lhs) == len(s.Rhs) {
							fc.literalsIn(s.Rhs[i], lits, depth+1)
						} else if call, isCall := s.Rhs[0].(*ast.CallExpr); isCall && len(s.Rhs) == 1 {
							fc.resultLiterals(call, i, lits, depth+1)
						}
					}
				case *ast.ValueSpec:
					for i, id := range s.Names {
						if info.Defs[id] == obj && i < len(s.Values) {
							fc.literalsIn(s.Values[i], lits, depth+1)
						}
					}
				}
				return true
			})
		}
		return true
	})
}

// resultLiterals collects the literals a called function can return as its result number i.
func (fc *funcCtx) resultLiterals(call *ast.CallExpr, i int, lits map[*ast.CompositeLit]bool, depth int) {
	fn := calleeOf(fc.pkg.info, call)
	if fn == nil {
		return
	}
	callee := fc.prog.funcs[fn.FullName()]
	if callee == nil || depth > 4 {
		return
	}
	ast.Inspect(callee.decl.Body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.ReturnStmt:
			if i < len(x.Results) {
				callee.literalsIn(x.Results[i], lits, depth+1)
			}
		}
		return true
	})
}

// fromSites resolves every value written to a field, each in its own function.
func (fc *funcCtx) fromSites(key string, sel *ast.SelectorExpr, depth int, resolve func(*funcCtx, ast.Expr, int) resolved) resolved {
	sites := fc.sites(key, sel)
	if key == "" || len(sites) == 0 {
		return resolved{param: -1}
	}
	var vals []string
	for _, site := range sites {
		v := resolve(site.fc, site.expr, depth+1)
		if !v.ok || v.param >= 0 {
			return resolved{param: -1}
		}
		vals = append(vals, v.vals...)
	}
	return resolved{vals: uniqSorted(vals), param: -1, ok: true}
}

// results resolves what a called function returns (its first result, every return statement outside closures).
func (fc *funcCtx) results(call *ast.CallExpr, depth int, kind constant.Kind) resolved {
	fn := calleeOf(fc.pkg.info, call)
	if fn == nil {
		return resolved{param: -1}
	}
	callee := fc.prog.funcs[fn.FullName()]
	if callee == nil {
		return resolved{param: -1}
	}
	return callee.returns(callee.decl.Body, depth, kind)
}

// returns resolves the first result of every return statement of body (closures inside it left out), in fc.
func (fc *funcCtx) returns(body *ast.BlockStmt, depth int, kind constant.Kind) resolved {
	var vals []string
	ok, any := true, false
	ast.Inspect(body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.ReturnStmt:
			if len(x.Results) == 0 {
				ok = false
				return false
			}
			v := fc.consts(x.Results[0], depth+1, kind)
			if !v.ok || v.param >= 0 {
				ok = false
			}
			vals, any = append(vals, v.vals...), true
		}
		return true
	})
	if !ok || !any {
		return resolved{param: -1}
	}
	return resolved{vals: uniqSorted(vals), param: -1, ok: true}
}

// paramResults resolves what the function a caller passes for parameter i returns, over every caller: a function
// literal (fn func(…) (string, error) handed to a helper) or a named function.
func (fc *funcCtx) paramResults(i, depth int, kind constant.Kind) resolved {
	callers := fc.prog.callers[fc.self()]
	if len(callers) == 0 || depth > 4 {
		return resolved{param: -1}
	}
	var vals []string
	for _, c := range callers {
		if i >= len(c.call.Args) {
			return resolved{param: -1}
		}
		var v resolved
		switch arg := ast.Unparen(c.call.Args[i]).(type) {
		case *ast.FuncLit:
			v = c.fc.returns(arg.Body, depth+1, kind)
		default:
			fn, _ := funcObject(c.fc.pkg.info, arg).(*types.Func)
			if fn == nil || fc.prog.funcs[fn.Origin().FullName()] == nil {
				return resolved{param: -1}
			}
			callee := fc.prog.funcs[fn.Origin().FullName()]
			v = callee.returns(callee.decl.Body, depth+1, kind)
		}
		if !v.ok || v.param >= 0 {
			return resolved{param: -1}
		}
		vals = append(vals, v.vals...)
	}
	return resolved{vals: uniqSorted(vals), param: -1, ok: true}
}

// calleeOf returns the function a call invokes (the generic origin), or nil.
func calleeOf(info *types.Info, call *ast.CallExpr) *types.Func {
	fun := ast.Unparen(call.Fun)
	switch f := fun.(type) {
	case *ast.IndexExpr:
		fun = f.X
	case *ast.IndexListExpr:
		fun = f.X
	}
	fn, _ := funcObject(info, fun).(*types.Func)
	if fn != nil {
		fn = fn.Origin()
	}
	return fn
}

// funcObject is the object an identifier or a selector names (a method through its selection).
func funcObject(info *types.Info, e ast.Expr) types.Object {
	switch f := ast.Unparen(e).(type) {
	case *ast.Ident:
		return info.Uses[f]
	case *ast.SelectorExpr:
		if sel := info.Selections[f]; sel != nil {
			return sel.Obj()
		}
		return info.Uses[f.Sel]
	}
	return nil
}

// assignments returns every expression assigned to the local obj in the function (nil, false when one is not a plain
// assignment). With calls, the first of several results of a call counts too (evt, err := fn(…)): the call stands for
// its first result.
func (fc *funcCtx) assignments(obj types.Object, calls bool) ([]ast.Expr, bool) {
	var out []ast.Expr
	ok := true
	ast.Inspect(fc.decl.Body, func(n ast.Node) bool {
		switch s := n.(type) {
		case *ast.AssignStmt:
			for i, l := range s.Lhs {
				id, isID := l.(*ast.Ident)
				if !isID || (fc.pkg.info.Defs[id] != obj && fc.pkg.info.Uses[id] != obj) {
					continue
				}
				if s.Tok != token.ASSIGN && s.Tok != token.DEFINE {
					ok = false
					continue
				}
				if len(s.Lhs) != len(s.Rhs) {
					// v, ok := x.(T) and v, ok := m[k]: v has the static type of the single right-hand side
					if i != 0 || len(s.Rhs) != 1 {
						ok = false
						continue
					}
					switch ast.Unparen(s.Rhs[0]).(type) {
					case *ast.TypeAssertExpr, *ast.IndexExpr:
					case *ast.CallExpr:
						if !calls {
							ok = false
							continue
						}
					default:
						ok = false
						continue
					}
				}
				out = append(out, s.Rhs[min(i, len(s.Rhs)-1)])
			}
		case *ast.ValueSpec:
			for i, id := range s.Names {
				if fc.pkg.info.Defs[id] != obj {
					continue
				}
				if len(s.Values) != len(s.Names) {
					if len(s.Values) != 0 || len(s.Names) != 1 {
						ok = false
					}
					continue
				}
				out = append(out, s.Values[i])
			}
		case *ast.RangeStmt:
			for _, e := range []ast.Expr{s.Key, s.Value} {
				if id, isID := e.(*ast.Ident); isID && fc.pkg.info.Defs[id] == obj {
					ok = false
				}
			}
		}
		return true
	})
	return out, ok && len(out) > 0
}

// rangedLiteral returns what obj takes when it is the key or the value of a range over a literal (for _, k := range
// []string{"a", "b"}, for k, dst := range map[string]*int{…}): the literal's keys or its values.
func (fc *funcCtx) rangedLiteral(obj types.Object) ([]ast.Expr, bool) {
	info := fc.pkg.info
	var out []ast.Expr
	found := false
	ast.Inspect(fc.decl.Body, func(n ast.Node) bool {
		rs, ok := n.(*ast.RangeStmt)
		if !ok || found {
			return !found
		}
		isKey := false
		if id, isID := rs.Key.(*ast.Ident); isID && info.Defs[id] == obj {
			isKey = true
		} else if id, isID := rs.Value.(*ast.Ident); !isID || info.Defs[id] != obj {
			return true
		}
		found = true
		lit, isLit := ast.Unparen(rs.X).(*ast.CompositeLit)
		if id, isID := ast.Unparen(rs.X).(*ast.Ident); isID {
			lit, isLit = fc.pkgVar[info.Uses[id]].(*ast.CompositeLit)
		}
		if !isLit {
			return false
		}
		_, isMap := info.TypeOf(lit).Underlying().(*types.Map)
		if isKey && !isMap {
			return false // an index
		}
		for _, el := range lit.Elts {
			switch kv, isKV := el.(*ast.KeyValueExpr); {
			case isKV && isKey:
				out = append(out, kv.Key)
			case isKV:
				out = append(out, kv.Value)
			default:
				out = append(out, el)
			}
		}
		return false
	})
	return out, len(out) > 0
}

// closureArgs returns the arguments passed for obj when obj is a parameter of a function literal bound to a local
// (finish := func(status, evType string) {…}; finish(stFailed, EventPaymentFailed)).
func (fc *funcCtx) closureArgs(obj types.Object) ([]ast.Expr, *funcCtx, bool) {
	info := fc.pkg.info
	var lit *ast.FuncLit
	idx := -1
	ast.Inspect(fc.decl.Body, func(n ast.Node) bool {
		fl, ok := n.(*ast.FuncLit)
		if !ok || lit != nil {
			return lit == nil
		}
		i := 0
		for _, f := range fl.Type.Params.List {
			for _, id := range f.Names {
				if info.Defs[id] == obj {
					lit, idx = fl, i
				}
				i++
			}
			if len(f.Names) == 0 {
				i++
			}
		}
		return lit == nil
	})
	if lit == nil {
		return nil, nil, false
	}
	var bound types.Object
	ast.Inspect(fc.decl.Body, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if !ok || len(as.Lhs) != len(as.Rhs) {
			return true
		}
		for i, r := range as.Rhs {
			if ast.Unparen(r) == lit {
				if id, isID := as.Lhs[i].(*ast.Ident); isID {
					bound = info.Defs[id]
					if bound == nil {
						bound = info.Uses[id]
					}
				}
			}
		}
		return true
	})
	if bound == nil {
		return nil, nil, false
	}
	var args []ast.Expr
	ast.Inspect(fc.decl.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if id, isID := ast.Unparen(call.Fun).(*ast.Ident); isID && info.Uses[id] == bound && idx < len(call.Args) {
			args = append(args, call.Args[idx])
		}
		return true
	})
	return args, fc, len(args) > 0
}

// strings resolves an event-type argument.
func (fc *funcCtx) strings(e ast.Expr, depth int) resolved {
	return fc.consts(e, depth, constant.String)
}

// enumMark prefixes a value taken from every constant of a named string type (an enum) where the expression itself
// cannot be followed further (the receiver of contracts.OrderStatus.EventType()): the event analysis keeps such a value
// only when a manifest declares it.
const enumMark = "~"

// consts resolves an argument to the constants (of kind) it can hold, or to a parameter of fc.
func (fc *funcCtx) consts(e ast.Expr, depth int, kind constant.Kind) resolved {
	e = ast.Unparen(e)
	if tv, ok := fc.pkg.info.Types[e]; ok && tv.Value != nil && tv.Value.Kind() == kind {
		return resolved{vals: []string{constText(tv.Value)}, param: -1, ok: true}
	}
	if depth > 4 {
		return resolved{param: -1}
	}
	r := fc.follow(e, depth, kind)
	if !r.ok && kind == constant.String {
		if vals, ok := enumValues(fc.pkg.info.TypeOf(e)); ok {
			return resolved{vals: vals, param: -1, ok: true}
		}
	}
	return r
}

// constText is a constant as the snapshot writes it (a string unquoted).
func constText(v constant.Value) string {
	if v.Kind() == constant.String {
		return constant.StringVal(v)
	}
	return v.ExactString()
}

// follow resolves a non-constant expression: a parameter, a variable through its assignments (or the arguments of the
// closure it is a parameter of), a struct field through the values written to it, a call through its results, a
// lookup in a map literal of constants, a concatenation or a conversion.
func (fc *funcCtx) follow(e ast.Expr, depth int, kind constant.Kind) resolved {
	info := fc.pkg.info
	switch x := e.(type) {
	case *ast.Ident:
		obj := info.Uses[x]
		if i, ok := fc.params[obj]; ok {
			return resolved{param: i, ok: true}
		}
		if init, ok := fc.pkgVar[obj]; ok {
			return fc.consts(init, depth+1, kind)
		}
		rhs, ok := fc.assignments(obj, true)
		if !ok {
			if rhs, ok = fc.rangedLiteral(obj); !ok {
				if rhs, _, ok = fc.closureArgs(obj); !ok {
					return resolved{param: -1}
				}
			}
		}
		return fc.all(rhs, depth, kind)
	case *ast.SelectorExpr:
		if k, sel := fc.fieldOf(x); k != "" {
			return fc.fromSites(k, sel, depth, func(c *funcCtx, e ast.Expr, d int) resolved { return c.consts(e, d, kind) })
		}
	case *ast.CallExpr:
		if tv := info.Types[x.Fun]; tv.IsType() && len(x.Args) == 1 { // string(s)
			return fc.consts(x.Args[0], depth+1, kind)
		}
		if id, ok := ast.Unparen(x.Fun).(*ast.Ident); ok {
			if i, isParam := fc.params[info.Uses[id]]; isParam { // fn(…) where fn is a parameter
				return fc.paramResults(i, depth, kind)
			}
		}
		return fc.results(x, depth, kind)
	case *ast.BinaryExpr: // "sales.order." + string(s)
		if x.Op != token.ADD || kind != constant.String {
			break
		}
		l, r := fc.consts(x.X, depth+1, kind), fc.consts(x.Y, depth+1, kind)
		if !l.ok || !r.ok || l.param >= 0 || r.param >= 0 {
			break
		}
		var vals []string
		for _, a := range l.vals {
			for _, b := range r.vals {
				mark := ""
				if strings.HasPrefix(a, enumMark) || strings.HasPrefix(b, enumMark) {
					mark = enumMark
				}
				vals = append(vals, mark+strings.TrimPrefix(a, enumMark)+strings.TrimPrefix(b, enumMark))
			}
		}
		return resolved{vals: uniqSorted(vals), param: -1, ok: true}
	case *ast.IndexExpr: // a lookup in a map literal of constants (a package variable or written in place): any value
		lit, isLit := ast.Unparen(x.X).(*ast.CompositeLit)
		if id, isID := ast.Unparen(x.X).(*ast.Ident); isID {
			lit, isLit = fc.pkgVar[info.Uses[id]].(*ast.CompositeLit)
		}
		if !isLit {
			break
		}
		var vals []ast.Expr
		for _, el := range lit.Elts {
			kv, isKV := el.(*ast.KeyValueExpr)
			if !isKV {
				return resolved{param: -1}
			}
			vals = append(vals, kv.Value)
		}
		return fc.all(vals, depth, kind)
	}
	return resolved{param: -1}
}

// all resolves every expression to constants (none may be a parameter) and joins them.
func (fc *funcCtx) all(es []ast.Expr, depth int, kind constant.Kind) resolved {
	var vals []string
	for _, e := range es {
		v := fc.consts(e, depth+1, kind)
		if !v.ok || v.param >= 0 {
			return resolved{param: -1}
		}
		vals = append(vals, v.vals...)
	}
	return resolved{vals: uniqSorted(vals), param: -1, ok: true}
}

// enumValues is every constant of a named string type declared in its package, each marked with enumMark.
func enumValues(t types.Type) ([]string, bool) {
	n, ok := types.Unalias(t).(*types.Named)
	if !ok || n.Obj().Pkg() == nil {
		return nil, false
	}
	if b, isBasic := n.Underlying().(*types.Basic); !isBasic || b.Info()&types.IsString == 0 {
		return nil, false
	}
	scope := n.Obj().Pkg().Scope()
	var vals []string
	for _, name := range scope.Names() {
		if c, isConst := scope.Lookup(name).(*types.Const); isConst && types.Identical(c.Type(), n) && c.Val().Kind() == constant.String {
			vals = append(vals, enumMark+constant.StringVal(c.Val()))
		}
	}
	return uniqSorted(vals), len(vals) > 0
}

// boundTypeParam reports whether e, not a parameter of fc, has a type parameter's type that the call being followed
// binds to a type that is not an interface: the result httpx.Call gets from its fn and the body httpx.Apply decodes
// are shaped by the call's type argument (K2). A parameter is still followed into the caller's argument, so a map
// literal handed to httpx.Reply keeps its keys.
func (fc *funcCtx) boundTypeParam(e ast.Expr, t types.Type) bool {
	tp, ok := types.Unalias(t).(*types.TypeParam)
	if !ok {
		return false
	}
	if id, isID := e.(*ast.Ident); isID && isParam(fc, fc.pkg.info.Uses[id]) {
		return false
	}
	for env := fc.subst; env != nil; env = env.parent {
		a, found := env.m[tp]
		if !found {
			continue
		}
		if next, isTP := types.Unalias(a).(*types.TypeParam); isTP { // the caller's own type parameter: its caller binds it
			tp = next
			continue
		}
		_, isIface := a.Underlying().(*types.Interface)
		return !isIface
	}
	return false
}

// payload resolves a payload argument.
func (fc *funcCtx) payload(e ast.Expr, depth int) resolved {
	e = ast.Unparen(e)
	if u, ok := e.(*ast.UnaryExpr); ok && u.Op == token.AND {
		e = ast.Unparen(u.X)
	}
	info := fc.pkg.info
	t := info.TypeOf(e)
	if t == nil {
		return resolved{param: -1}
	}
	if b, ok := t.(*types.Basic); ok && b.Kind() == types.UntypedNil {
		return resolved{vals: []string{"{}"}, param: -1, ok: true} // events.New writes {} for nil
	}
	if _, isIface := t.Underlying().(*types.Interface); !isIface || fc.boundTypeParam(e, t) {
		return resolved{vals: []string{fc.exprShape(e)}, param: -1, ok: true}
	}
	if depth > 4 {
		return resolved{param: -1}
	}
	if k, sel := fc.fieldOf(e); k != "" {
		return fc.fromSites(k, sel, depth, (*funcCtx).payload)
	}
	id, isID := e.(*ast.Ident)
	if !isID {
		return resolved{param: -1}
	}
	obj := info.Uses[id]
	if i, ok := fc.params[obj]; ok {
		return resolved{param: i, ok: true}
	}
	rhs, ok := fc.assignments(obj, false)
	if !ok {
		return resolved{param: -1}
	}
	var vals []string
	for _, r := range rhs {
		v := fc.payload(r, depth+1)
		if !v.ok || v.param >= 0 {
			return resolved{param: -1}
		}
		vals = append(vals, v.vals...)
	}
	return resolved{vals: uniqSorted(vals), param: -1, ok: true}
}

// exprShape is the JSON shape of a payload expression: a map literal (or a local map built from one with constant
// keys) by its keys, anything else by its static type.
func (fc *funcCtx) exprShape(e ast.Expr) string {
	info := fc.pkg.info
	if keys, ok := fc.mapKeys(e); ok {
		return keys
	}
	if id, ok := e.(*ast.Ident); ok {
		if obj, isVar := info.Uses[id].(*types.Var); isVar && !isParam(fc, obj) {
			if _, isMap := obj.Type().Underlying().(*types.Map); isMap {
				if s, ok := fc.localMapShape(obj); ok {
					return s
				}
			}
		}
	}
	return typeShape(info.TypeOf(e), map[*types.Named]bool{}, fc.subst)
}

func isParam(fc *funcCtx, obj types.Object) bool { _, ok := fc.params[obj]; return ok }

// mapKeys renders a map composite literal whose keys are all constant strings.
func (fc *funcCtx) mapKeys(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.CompositeLit)
	if !ok {
		return "", false
	}
	if _, isMap := fc.pkg.info.TypeOf(lit).Underlying().(*types.Map); !isMap {
		return "", false
	}
	fields := map[string]string{}
	for _, el := range lit.Elts {
		kv, isKV := el.(*ast.KeyValueExpr)
		if !isKV {
			return "", false
		}
		tv := fc.pkg.info.Types[kv.Key]
		if tv.Value == nil || tv.Value.Kind() != constant.String {
			return "", false
		}
		fields[constant.StringVal(tv.Value)] = fc.valueShape(kv.Value)
	}
	return renderObject(fields), true
}

// localMapShape renders a local map variable made from a literal and then filled with constant keys only.
func (fc *funcCtx) localMapShape(obj types.Object) (string, bool) {
	rhs, ok := fc.assignments(obj, false)
	if !ok || len(rhs) != 1 {
		return "", false
	}
	lit, isLit := ast.Unparen(rhs[0]).(*ast.CompositeLit)
	if !isLit {
		return "", false
	}
	base, ok := fc.mapKeys(lit)
	if !ok {
		return "", false
	}
	fields := map[string]string{}
	for _, el := range lit.Elts {
		kv := el.(*ast.KeyValueExpr)
		fields[constant.StringVal(fc.pkg.info.Types[kv.Key].Value)] = fc.valueShape(kv.Value)
	}
	ok = true
	ast.Inspect(fc.decl.Body, func(n ast.Node) bool {
		as, isAssign := n.(*ast.AssignStmt)
		if !isAssign {
			return true
		}
		for i, l := range as.Lhs {
			ix, isIndex := l.(*ast.IndexExpr)
			if !isIndex {
				continue
			}
			if id, isID := ast.Unparen(ix.X).(*ast.Ident); !isID || fc.pkg.info.Uses[id] != obj {
				continue
			}
			tv := fc.pkg.info.Types[ix.Index]
			if tv.Value == nil || tv.Value.Kind() != constant.String || len(as.Lhs) != len(as.Rhs) {
				ok = false
				continue
			}
			k := constant.StringVal(tv.Value) + "?" // set on some paths only
			if _, always := fields[constant.StringVal(tv.Value)]; always {
				k = constant.StringVal(tv.Value)
			}
			fields[k] = fc.valueShape(as.Rhs[i])
		}
		return true
	})
	if !ok {
		return base, true
	}
	return renderObject(fields), true
}

func (fc *funcCtx) valueShape(e ast.Expr) string {
	e = ast.Unparen(e)
	if s, ok := fc.mapKeys(e); ok {
		return s
	}
	t := fc.pkg.info.TypeOf(e)
	if b, ok := t.(*types.Basic); ok && b.Kind() == types.UntypedNil {
		return "null"
	}
	return typeShape(t, map[*types.Named]bool{}, fc.subst)
}

func renderObject(fields map[string]string) string {
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + ":" + fields[k]
	}
	return "{" + strings.Join(parts, ",") + "}"
}

// typeShape is the JSON shape encoding/json gives a value of type t: string, int, float, bool, [elem], {*:elem} for a
// map, {key:shape,…} for a struct (key? omitempty, key?z omitzero, key?ez both), ?shape for a pointer (null). A type that marshals
// itself is shaped by what its MarshalJSON hands to json.Marshal when that method is in the source (httpx.Page[T],
// identity.Member), else by its qualified name (uuid.UUID, time.Time, books.Date); an interface is any. A type
// parameter is shaped by the type argument env gives it.
func typeShape(t types.Type, seen map[*types.Named]bool, env *substEnv) string {
	t = types.Unalias(t)
	if tp, ok := t.(*types.TypeParam); ok {
		for e := env; e != nil; e = e.parent {
			if a, found := e.m[tp]; found {
				return typeShape(a, seen, e.parent)
			}
		}
		return "<" + tp.Obj().Name() + ">"
	}
	if p, ok := t.(*types.Pointer); ok {
		return "?" + typeShape(p.Elem(), seen, env)
	}
	if n, ok := t.(*types.Named); ok {
		if marshalsItself(n) {
			return customShape(n, env)
		}
		if seen[n] {
			return "<" + n.Obj().Name() + ">"
		}
		seen[n] = true
		defer delete(seen, n)
	}
	switch u := t.Underlying().(type) {
	case *types.Basic:
		switch {
		case u.Kind() == types.UntypedNil:
			return "null"
		case u.Info()&types.IsString != 0:
			return "string"
		case u.Info()&types.IsBoolean != 0:
			return "bool"
		case u.Info()&types.IsInteger != 0:
			return "int"
		case u.Info()&types.IsFloat != 0:
			return "float"
		}
		return u.Name()
	case *types.Slice:
		if b, ok := u.Elem().Underlying().(*types.Basic); ok && b.Kind() == types.Byte {
			return "base64"
		}
		return "[" + typeShape(u.Elem(), seen, env) + "]"
	case *types.Array:
		return "[" + typeShape(u.Elem(), seen, env) + "]"
	case *types.Map:
		return "{*:" + typeShape(u.Elem(), seen, env) + "}"
	case *types.Struct:
		fields := map[string]string{}
		structFields(u, seen, fields, env)
		return renderObject(fields)
	case *types.Interface:
		return "any"
	}
	return t.String()
}

// structFields adds the JSON members of st as encoding/json picks them: the fields of an embedded struct without a
// name are promoted; of several fields with one JSON name the shallowest wins, at the same depth the only tagged one,
// and with none or two tagged the name is dropped (typeFields' dominantField). A key is key? with omitempty, key?z
// with omitzero (which also drops a zero struct or time) and key?ez with both.
func structFields(st *types.Struct, seen map[*types.Named]bool, fields map[string]string, env *substEnv) {
	type cand struct {
		key, shape string
		depth      int
		tagged     bool
	}
	byName := map[string][]cand{}
	var order []string
	var walk func(st *types.Struct, depth int, visited map[*types.Struct]bool)
	walk = func(st *types.Struct, depth int, visited map[*types.Struct]bool) {
		if visited[st] {
			return
		}
		visited[st] = true
		defer delete(visited, st)
		for i := 0; i < st.NumFields(); i++ {
			f := st.Field(i)
			tag := reflect.StructTag(st.Tag(i)).Get("json")
			if tag == "-" {
				continue
			}
			name, opts, _ := strings.Cut(tag, ",")
			if f.Embedded() && name == "" {
				ft := types.Unalias(f.Type())
				if p, ok := ft.(*types.Pointer); ok {
					ft = types.Unalias(p.Elem())
				}
				if inner, ok := ft.Underlying().(*types.Struct); ok {
					if n, isNamed := ft.(*types.Named); !isNamed || !marshalsItself(n) {
						walk(inner, depth+1, visited)
						continue
					}
				}
			}
			if !f.Exported() {
				continue
			}
			tagged := name != ""
			if name == "" {
				name = f.Name()
			}
			shape := typeShape(f.Type(), seen, env)
			opt := "," + opts + ","
			if strings.Contains(opt, ",string,") {
				shape = "string"
			}
			key := name
			switch e, z := strings.Contains(opt, ",omitempty,"), strings.Contains(opt, ",omitzero,"); {
			case e && z:
				key += "?ez"
			case e:
				key += "?"
			case z:
				key += "?z"
			}
			if _, known := byName[name]; !known {
				order = append(order, name)
			}
			byName[name] = append(byName[name], cand{key, shape, depth, tagged})
		}
	}
	walk(st, 0, map[*types.Struct]bool{})
	for _, name := range order {
		cs := byName[name]
		top := cs[0].depth
		for _, c := range cs {
			top = min(top, c.depth)
		}
		var at, taggedAt []cand
		for _, c := range cs {
			if c.depth == top {
				at = append(at, c)
				if c.tagged {
					taggedAt = append(taggedAt, c)
				}
			}
		}
		switch {
		case len(at) == 1:
			fields[at[0].key] = at[0].shape
		case len(taggedAt) == 1:
			fields[taggedAt[0].key] = taggedAt[0].shape
		} // otherwise ambiguous: encoding/json writes neither
	}
}

func marshalsItself(n *types.Named) bool {
	ms := types.NewMethodSet(types.NewPointer(n))
	for _, m := range []string{"MarshalJSON", "MarshalText"} {
		if ms.Lookup(n.Obj().Pkg(), m) != nil {
			return true
		}
	}
	return false
}

// shapeProg is the analysed source (set by loadProgram) whose MarshalJSON methods customShape reads.
var (
	shapeProg   *program
	marshalBusy = map[string]bool{} // the types whose MarshalJSON is being shaped (a type marshalling itself again)
)

// customShape is the shape of a type with its own MarshalJSON: the value the method hands to json.Marshal (the first
// such call; ?shape when the method can also write null), with the receiver's type parameters bound to n's type
// arguments. A method outside the source, or one that writes its bytes itself, gives the type's qualified name.
func customShape(n *types.Named, env *substEnv) string {
	name := n.Obj().Pkg().Name() + "." + n.Obj().Name()
	obj, _, _ := types.LookupFieldOrMethod(types.NewPointer(n), true, n.Obj().Pkg(), "MarshalJSON")
	fn, _ := obj.(*types.Func)
	if fn == nil || shapeProg == nil || shapeProg.funcs[fn.Origin().FullName()] == nil {
		return name
	}
	fc := shapeProg.funcs[fn.Origin().FullName()]
	var arg ast.Expr
	null := false
	ast.Inspect(fc.decl.Body, func(x ast.Node) bool {
		call, ok := x.(*ast.CallExpr)
		if !ok {
			return true
		}
		if lit, isLit := call.Fun.(*ast.ArrayType); isLit && lit.Len == nil && len(call.Args) == 1 {
			if b, isStr := call.Args[0].(*ast.BasicLit); isStr && b.Value == `"null"` {
				null = true
			}
		}
		if f := calleeOf(fc.pkg.info, call); arg == nil && f != nil && f.FullName() == "encoding/json.Marshal" && len(call.Args) == 1 {
			arg = call.Args[0]
		}
		return true
	})
	key := types.TypeString(n, nil)
	if arg == nil || marshalBusy[key] {
		return name
	}
	marshalBusy[key] = true
	defer delete(marshalBusy, key)
	sub := &substEnv{m: map[*types.TypeParam]types.Type{}, parent: env}
	// the receiver's type parameters as the method's own (source) declaration has them, not as an importer sees them
	rtp := fc.pkg.info.Defs[fc.decl.Name].Type().(*types.Signature).RecvTypeParams()
	for i := 0; i < rtp.Len() && i < n.TypeArgs().Len(); i++ {
		sub.m[rtp.At(i)] = n.TypeArgs().At(i)
	}
	c := *fc
	c.subst = sub
	s := c.exprShape(ast.Unparen(arg))
	if null && !strings.HasPrefix(s, "?") {
		s = "?" + s
	}
	return s
}

var (
	progOnce sync.Once
	progVal  *program
	progCtxs []*funcCtx
)

// loadProgram indexes every function declaration of the loaded source (once per test binary).
func loadProgram(t *testing.T) (*program, []*funcCtx) {
	pkgs := loadSource(t)
	progOnce.Do(func() {
		progVal, progCtxs = buildProgram(pkgs)
		shapeProg = progVal
	})
	return progVal, progCtxs
}

func buildProgram(pkgs []*sourcePkg) (*program, []*funcCtx) {
	var ctxs []*funcCtx
	prog := &program{funcs: map[string]*funcCtx{}, fields: map[string][]fieldSite{}, callers: map[string][]callSite{}}
	for _, p := range pkgs {
		pkgVar := map[types.Object]ast.Expr{}
		for _, f := range p.files {
			for _, d := range f.Decls {
				gd, ok := d.(*ast.GenDecl)
				if !ok || gd.Tok != token.VAR {
					continue
				}
				for _, s := range gd.Specs {
					vs := s.(*ast.ValueSpec)
					if len(vs.Values) == len(vs.Names) {
						for i, id := range vs.Names {
							pkgVar[p.info.Defs[id]] = vs.Values[i]
						}
					}
				}
			}
		}
		for _, f := range p.files {
			for _, d := range f.Decls {
				fd, ok := d.(*ast.FuncDecl)
				if !ok || fd.Body == nil {
					continue
				}
				fc := &funcCtx{pkg: p, decl: fd, params: map[types.Object]int{}, pkgVar: pkgVar, prog: prog}
				if fn, ok := p.info.Defs[fd.Name].(*types.Func); ok {
					sig := fn.Type().(*types.Signature)
					for i := 0; i < sig.Params().Len(); i++ {
						fc.params[sig.Params().At(i)] = i
					}
					prog.funcs[fn.FullName()] = fc
				}
				prog.indexFields(fc)
				ctxs = append(ctxs, fc)
			}
		}
	}
	return prog, ctxs
}
