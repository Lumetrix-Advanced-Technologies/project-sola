package all

import (
	"go/ast"
	"go/constant"
	"go/types"
	"reflect"
	"sort"
	"strings"
)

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
