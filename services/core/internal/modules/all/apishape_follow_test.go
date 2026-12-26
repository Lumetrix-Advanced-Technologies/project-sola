package all

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"strings"
)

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
