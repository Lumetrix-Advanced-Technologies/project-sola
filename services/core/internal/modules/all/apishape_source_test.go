package all

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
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
	must.NoErr(t, loadErr, "snapshot tool")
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
