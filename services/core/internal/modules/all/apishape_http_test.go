package all

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"hash/fnv"
	"maps"
	"net/http"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"
	"unsafe"

	"github.com/go-chi/chi/v5"

	"github.com/patihash/owletly/core/internal/platform/app"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// The HTTP contract of every route, read from its handler's source: what it reads (query and form parameters, request
// headers, the JSON body with its shape) and what it answers on success (status, JSON shape, response headers, content
// type). The route's handler is found from the router itself (the function value chi holds; through httpx.H, the
// HandlerFunc it wraps), then followed into every function it hands the ResponseWriter, the request, its parameters,
// its body's bytes or a literal built from them (payment.WebhookInput, commerce.WebhookRequest) to; an interface method
// (payment.Provider.ParseWebhook) into each of its implementations, by the error analysis's class hierarchy analysis.
// So a route lists what any provider adapter it can reach reads (an over-approximation, as its "!" lines are), but not
// a field the handler's literal leaves out. Error answers are errors.txt (a flat set: compaction moves codes between
// files).

// handlerPC is the code address of the function a route's endpoint runs: the http.HandlerFunc itself or, for the
// closure httpx.H returns (its function literal is at wrapLine, wherever the compiler inlined H and however it named
// the closure), the HandlerFunc it captured: its first and only captured variable, read from the closure object (a
// func value points at its code pointer followed by what it captured).
func handlerPC(h http.Handler, wrapLine string) (uintptr, error) {
	hf, ok := h.(http.HandlerFunc)
	if !ok {
		return 0, fmt.Errorf("the endpoint is a %T, not an http.HandlerFunc", h)
	}
	pc := reflect.ValueOf(hf).Pointer()
	if f := runtime.FuncForPC(pc); f != nil && srcKey(f.FileLine(f.Entry())) == wrapLine {
		closure := *(*unsafe.Pointer)(unsafe.Pointer(&hf))
		inner := *(*unsafe.Pointer)(unsafe.Add(closure, unsafe.Sizeof(uintptr(0))))
		pc = *(*uintptr)(inner)
	}
	return pc, nil
}

// handlerIndex finds the declaration (or function literal) a code address belongs to.
type handlerIndex struct {
	decls    map[string]*funcCtx // by runtime name: pkg.(*T).m, pkg.T.m, pkg.f
	lits     map[string][]litSite
	wrapLine string // where the closure httpx.H returns starts
}

type litSite struct {
	fc  *funcCtx
	lit *ast.FuncLit
}

// srcKey names a source line by its path from internal/ on (the same with and without -trimpath).
func srcKey(file string, line int) string {
	file = filepath.ToSlash(file)
	if i := strings.Index(file, "/internal/"); i >= 0 {
		file = file[i:]
	}
	return fmt.Sprintf("%s:%d", file, line)
}

func newHandlerIndex(ctxs []*funcCtx) *handlerIndex {
	idx := &handlerIndex{decls: map[string]*funcCtx{}, lits: map[string][]litSite{}}
	for _, fc := range ctxs {
		name := fc.pkg.path + "." + fc.decl.Name.Name
		if fc.decl.Recv != nil && len(fc.decl.Recv.List) == 1 {
			rt := fc.decl.Recv.List[0].Type
			star := ""
			if s, ok := rt.(*ast.StarExpr); ok {
				rt, star = s.X, "*"
			}
			if id, ok := rt.(*ast.Ident); ok {
				if star != "" {
					name = fmt.Sprintf("%s.(*%s).%s", fc.pkg.path, id.Name, fc.decl.Name.Name)
				} else {
					name = fmt.Sprintf("%s.%s.%s", fc.pkg.path, id.Name, fc.decl.Name.Name)
				}
			}
		}
		idx.decls[name] = fc
		ast.Inspect(fc.decl.Body, func(n ast.Node) bool {
			if lit, ok := n.(*ast.FuncLit); ok {
				p := sourceFset.Position(lit.Type.Func)
				k := srcKey(p.Filename, p.Line)
				idx.lits[k] = append(idx.lits[k], litSite{fc, lit})
			}
			return true
		})
	}
	if h := idx.decls[httpxPkg+"H"]; h != nil {
		ast.Inspect(h.decl.Body, func(n ast.Node) bool {
			if lit, ok := n.(*ast.FuncLit); ok && idx.wrapLine == "" {
				p := sourceFset.Position(lit.Type.Func)
				idx.wrapLine = srcKey(p.Filename, p.Line)
			}
			return idx.wrapLine == ""
		})
	}
	return idx
}

// entry is the frame a route's handler starts in, with its body.
func (idx *handlerIndex) entry(pc uintptr) (*hframe, ast.Node, error) {
	f := runtime.FuncForPC(pc)
	if f == nil {
		return nil, nil, fmt.Errorf("no function at %#x", pc)
	}
	name := strings.TrimSuffix(f.Name(), "-fm") // a method value
	if fc, ok := idx.decls[name]; ok {
		return &hframe{fc: fc}, fc.decl.Body, nil
	}
	file, line := f.FileLine(f.Entry())
	sites := idx.lits[srcKey(file, line)]
	if len(sites) != 1 {
		return nil, nil, fmt.Errorf("%s (%s:%d) matches %d function literals", f.Name(), file, line, len(sites))
	}
	return &hframe{fc: sites[0].fc}, sites[0].lit.Body, nil
}

// hframe is one function on the way from a handler: the declaration its code is in (with the type arguments of the
// call), the arguments its caller passed, and that caller (nil for the handler itself).
type hframe struct {
	fc     *funcCtx
	args   []ast.Expr
	caller *hframe
}

// httpFacts collects a handler's contract as lines: "query NAME", "form NAME", "header NAME", "body SHAPE", "decode
// SHAPE" for what it reads, "STATUS SHAPE", "STATUS", "STATUS raw", "STATUS redirect", "header NAME[=VALUE]" for what
// it answers.
type httpFacts struct {
	in, out    map[string]bool
	unresolved []string // where a value could not be resolved (logged)
	visiting   map[*ast.FuncDecl]bool
	ea         *errAnalysis // its class hierarchy analysis resolves an interface method to its implementations
}

const httpxPkg = corePkg + "internal/platform/httpx."

// httpTypes are the parameter types a handler's helpers are followed for.
var httpTypes = map[string]bool{"net/http.ResponseWriter": true, "*net/http.Request": true, "net/url.Values": true, "net/http.Header": true}

func (fr *hframe) info() *types.Info { return fr.fc.pkg.info }

// walk records the facts of body and follows the calls that pass an HTTP value on.
func (fr *hframe) walk(body ast.Node, f *httpFacts, depth int) {
	info := fr.info()
	written := map[ast.Expr]bool{} // cur[k] = vs: a url.Values being built, not read
	ast.Inspect(body, func(n ast.Node) bool {
		if as, ok := n.(*ast.AssignStmt); ok {
			for _, l := range as.Lhs {
				written[ast.Unparen(l)] = true
			}
		}
		if ix, ok := n.(*ast.IndexExpr); ok { // r.URL.Query()["product_id"], r.PostForm["page_ids"]: every value of a name
			if t := info.TypeOf(ix.X); !written[ix] && t != nil && types.TypeString(t, nil) == "net/url.Values" {
				if src := fr.valuesSource(ix.X, 0); src != "" {
					for _, s := range fr.consts(ix.Index, constant.String, f) {
						f.in[src+" "+s] = true
					}
				}
			}
			return true
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		fn := calleeOf(info, call)
		if inner, ok := ast.Unparen(call.Fun).(*ast.CallExpr); ok && fn == nil && depth < 8 && fr.passesHTTP(call) {
			fr.factory(inner, f, depth) // m.setDraftStatus(draftApproved)(w, r)
			return true
		}
		if fn == nil || fr.leaf(fn, call, f) || depth >= 8 || !fr.passesHTTP(call) {
			return true
		}
		// a function of the source, or every implementation of an interface method (payment.Provider.ParseWebhook
		// of each provider): a route then lists what any of them reads, as its "!" lines list what any can answer
		for _, callee := range f.ea.callees(fn) {
			if f.visiting[callee.decl] {
				continue
			}
			c := *callee
			c.subst = substFor(info, call, callee, fr.fc.subst)
			f.visiting[callee.decl] = true
			(&hframe{fc: &c, args: call.Args, caller: fr}).walk(callee.decl.Body, f, depth+1)
			delete(f.visiting, callee.decl)
		}
		return true
	})
}

// factory follows a handler made by a call: the function literals the called function returns, in its frame.
func (fr *hframe) factory(call *ast.CallExpr, f *httpFacts, depth int) {
	fn := calleeOf(fr.info(), call)
	if fn == nil || fr.fc.prog.funcs[fn.FullName()] == nil {
		return
	}
	callee := fr.fc.prog.funcs[fn.FullName()]
	if f.visiting[callee.decl] {
		return
	}
	f.visiting[callee.decl] = true
	defer delete(f.visiting, callee.decl)
	c := *callee
	c.subst = substFor(fr.info(), call, callee, fr.fc.subst)
	child := &hframe{fc: &c, args: call.Args, caller: fr}
	ast.Inspect(callee.decl.Body, func(n ast.Node) bool {
		if ret, ok := n.(*ast.ReturnStmt); ok {
			for _, r := range ret.Results {
				if lit, isLit := ast.Unparen(r).(*ast.FuncLit); isLit {
					child.walk(lit.Body, f, depth+1)
				}
			}
		}
		return true
	})
}

// passesHTTP reports whether a call hands on the handler's ResponseWriter or request, a header or parameter set, the
// request body's bytes, or a value built around the request's parts (payment.WebhookInput{Body: body, Header:
// r.Header.Clone()}, commerce.WebhookRequest).
func (fr *hframe) passesHTTP(call *ast.CallExpr) bool {
	for _, a := range call.Args {
		t := fr.info().TypeOf(a)
		if t == nil {
			continue
		}
		switch ts := types.TypeString(t, nil); {
		case ts == "*net/http.Request":
			if fr.isRequest(a) {
				return true
			}
		case httpTypes[ts]:
			return true
		case ts == "[]byte":
			if fr.bodyDerived(a, 0) {
				return true
			}
		default:
			if fr.carriesRequest(a, 0) {
				return true
			}
		}
	}
	return false
}

// literalOf is the composite literal e is (&T{…}, T{…}, or a local or parameter holding one), in the frame it is
// written in.
func (fr *hframe) literalOf(e ast.Expr, depth int) (*ast.CompositeLit, *hframe) {
	if e == nil || depth > 10 {
		return nil, nil
	}
	switch x := ast.Unparen(e).(type) {
	case *ast.UnaryExpr:
		if x.Op == token.AND {
			return fr.literalOf(x.X, depth+1)
		}
	case *ast.CompositeLit:
		return x, fr
	case *ast.Ident:
		obj := fr.info().Uses[x]
		if i, ok := fr.fc.params[obj]; ok && fr.caller != nil && i < len(fr.args) {
			return fr.caller.literalOf(fr.args[i], depth+1)
		}
		if rhs, ok := fr.fc.assignments(obj, false); ok && len(rhs) == 1 {
			return fr.literalOf(rhs[0], depth+1)
		}
	}
	return nil, nil
}

// fieldValue is what sel (in.Header, req.Query) was set to in the literal its value was built from, in that frame.
func (fr *hframe) fieldValue(sel *ast.SelectorExpr, depth int) (ast.Expr, *hframe) {
	lit, lf := fr.literalOf(sel.X, depth)
	if lit == nil {
		return nil, nil
	}
	for _, el := range lit.Elts {
		if kv, ok := el.(*ast.KeyValueExpr); ok {
			if k, isID := kv.Key.(*ast.Ident); isID && k.Name == sel.Sel.Name {
				return kv.Value, lf
			}
		}
	}
	return nil, nil
}

// unset reports whether e (or string(e)) is a field its literal leaves out: payment.WebhookInput{Query: q} has no body
// for an implementation of ParseWebhook to read.
func (fr *hframe) unset(e ast.Expr) bool {
	if c, ok := ast.Unparen(e).(*ast.CallExpr); ok && len(c.Args) == 1 {
		if tv, isConv := fr.info().Types[c.Fun]; isConv && tv.IsType() {
			e = c.Args[0]
		}
	}
	sel, ok := ast.Unparen(e).(*ast.SelectorExpr)
	if !ok {
		return false
	}
	lit, _ := fr.literalOf(sel.X, 0)
	v, _ := fr.fieldValue(sel, 0)
	return lit != nil && v == nil
}

// carriesRequest reports whether e is a literal holding a part of the served request (its header, query, form or body).
func (fr *hframe) carriesRequest(e ast.Expr, depth int) bool {
	lit, lf := fr.literalOf(e, depth)
	if lit == nil {
		return false
	}
	for _, el := range lit.Elts {
		v := el
		if kv, ok := el.(*ast.KeyValueExpr); ok {
			v = kv.Value
		}
		if lf.headerSource(v, depth+1) == "request" || lf.bodyDerived(v, depth+1) {
			return true
		}
		if vs := lf.valuesSource(v, depth+1); vs == "query" || vs == "form" {
			return true
		}
	}
	return false
}

// bodyDerived reports whether e is the served request's body (r.Body), or bytes read from it (body, err :=
// readBody(r); io.ReadAll(r.Body); string(body); in.Body of a literal built with it).
func (fr *hframe) bodyDerived(e ast.Expr, depth int) bool {
	if e == nil || depth > 12 {
		return false
	}
	info := fr.info()
	switch x := ast.Unparen(e).(type) {
	case *ast.SelectorExpr:
		if x.Sel.Name != "Body" {
			return false
		}
		if fr.isRequest(x.X) {
			return true
		}
		v, vf := fr.fieldValue(x, depth+1)
		return v != nil && vf.bodyDerived(v, depth+1)
	case *ast.CallExpr:
		if tv, ok := info.Types[x.Fun]; ok && tv.IsType() && len(x.Args) == 1 { // string(body), []byte(s)
			return fr.bodyDerived(x.Args[0], depth+1)
		}
		for _, a := range x.Args { // io.ReadAll(r.Body), readBody(r), httpx.ReadBody(w, r, limit)
			if fr.isRequest(a) || fr.bodyDerived(a, depth+1) {
				return true
			}
		}
	case *ast.Ident:
		obj := info.Uses[x]
		if i, ok := fr.fc.params[obj]; ok && fr.caller != nil && i < len(fr.args) {
			return fr.caller.bodyDerived(fr.args[i], depth+1)
		}
		if rhs, ok := fr.fc.assignments(obj, true); ok && len(rhs) == 1 {
			return fr.bodyDerived(rhs[0], depth+1)
		}
	}
	return false
}

// isRequest reports whether e is the request the route serves (not one the handler builds to call out).
func (fr *hframe) isRequest(e ast.Expr) bool {
	id, ok := ast.Unparen(e).(*ast.Ident)
	if !ok {
		return false
	}
	v, ok := fr.info().Uses[id].(*types.Var)
	if !ok || v.Kind() != types.ParamVar {
		return false
	}
	if i, isParam := fr.fc.params[v]; isParam && fr.caller != nil {
		return i < len(fr.args) && fr.caller.isRequest(fr.args[i])
	}
	return true // the handler's own parameter (or that of a function literal inside it)
}

// substFor binds the type parameters of a generic callee to the type arguments of the call. The parameters are taken
// from the callee's own declaration: a package type-checked from source and the same package imported by its caller
// have distinct type parameter objects.
func substFor(info *types.Info, call *ast.CallExpr, callee *funcCtx, parent *substEnv) *substEnv {
	tps := callee.pkg.info.Defs[callee.decl.Name].Type().(*types.Signature).TypeParams()
	if tps.Len() == 0 {
		return nil
	}
	fun := ast.Unparen(call.Fun)
	switch x := fun.(type) {
	case *ast.IndexExpr:
		fun = x.X
	case *ast.IndexListExpr:
		fun = x.X
	}
	var id *ast.Ident
	switch x := fun.(type) {
	case *ast.Ident:
		id = x
	case *ast.SelectorExpr:
		id = x.Sel
	}
	inst, ok := info.Instances[id]
	if !ok {
		return nil
	}
	env := &substEnv{m: map[*types.TypeParam]types.Type{}, parent: parent}
	for i := 0; i < tps.Len() && i < inst.TypeArgs.Len(); i++ {
		env.m[tps.At(i)] = inst.TypeArgs.At(i)
	}
	return env
}

// leaf records what a call of the HTTP layer means; true when the call is not to be followed.
func (fr *hframe) leaf(fn *types.Func, call *ast.CallExpr, f *httpFacts) bool {
	args := call.Args
	arg := func(i int) ast.Expr {
		if i < len(args) {
			return args[i]
		}
		return nil
	}
	switch fn.FullName() {
	case httpxPkg + "OK":
		f.out["200 "+fr.shape(arg(1), f)] = true
	case httpxPkg + "Created":
		f.out["201 "+fr.shape(arg(1), f)] = true
	case httpxPkg + "JSON":
		for _, s := range fr.consts(arg(1), constant.Int, f) {
			f.out[s+" "+fr.shape(arg(2), f)] = true
		}
	case httpxPkg + "NoContent":
		f.out["204"] = true
	case httpxPkg + "Problem", httpxPkg + "H":
	case httpxPkg + "Decode", httpxPkg + "DecodeBytes":
		f.in["body "+fr.shape(arg(1), f)] = true
	case httpxPkg + "QueryInt", httpxPkg + "QueryUUID", httpxPkg + "QueryBool":
		for _, s := range fr.consts(arg(1), constant.String, f) {
			f.in["query "+s] = true
		}
	case "(net/url.Values).Get", "(net/url.Values).Has":
		src := fr.valuesSource(selectorX(call), 0)
		if src == "" {
			break // a field the caller's literal leaves out: nothing is read
		}
		for _, s := range fr.consts(arg(0), constant.String, f) {
			f.in[src+" "+s] = true
		}
	case "(*net/http.Request).FormValue", "(*net/http.Request).PostFormValue":
		for _, s := range fr.consts(arg(0), constant.String, f) {
			f.in["form "+s] = true
		}
	case "(*net/http.Request).PathValue":
	case "(*net/http.Request).UserAgent", "(*net/http.Request).Referer", "(*net/http.Request).BasicAuth":
		if fr.isRequest(selectorX(call)) { // the header these accessors read, as if read with r.Header.Get
			f.in["header "+requestAccessorHeader[fn.Name()]] = true
		}
	case "(*net/http.Request).Cookie":
		if fr.isRequest(selectorX(call)) {
			for _, s := range fr.consts(arg(0), constant.String, f) {
				f.in["cookie "+s] = true
			}
		}
	case "(net/http.Header).Get", "(net/http.Header).Values":
		if fr.headerSource(selectorX(call), 0) == "request" {
			for _, s := range fr.consts(arg(0), constant.String, f) {
				f.in["header "+http.CanonicalHeaderKey(s)] = true
			}
		}
	case "(net/http.Header).Set", "(net/http.Header).Add":
		if fr.headerSource(selectorX(call), 0) == "response" {
			for _, s := range fr.consts(arg(0), constant.String, f) {
				h := http.CanonicalHeaderKey(s)
				if h == "Content-Type" {
					for _, v := range fr.consts(arg(1), constant.String, f) {
						f.out["header "+h+"="+v] = true
					}
					continue
				}
				f.out["header "+h] = true
			}
		}
	case "(net/http.ResponseWriter).WriteHeader":
		for _, s := range fr.consts(arg(0), constant.Int, f) {
			f.out[s] = true
		}
	case "(net/http.ResponseWriter).Write", "io.Copy", "io.WriteString", "fmt.Fprint", "fmt.Fprintf", "fmt.Fprintln":
		if fn.Name() == "Write" || fr.writesResponse(arg(0)) {
			f.out["body raw"] = true
		}
	case "net/http.Redirect":
		for _, s := range fr.consts(arg(3), constant.Int, f) {
			f.out[s+" redirect"] = true
		}
	case "net/http.Error":
		for _, s := range fr.consts(arg(2), constant.Int, f) {
			f.out[s+" text"] = true
		}
	case "net/http.ServeContent", "net/http.ServeFile":
		f.out["body file"] = true
	case "(*encoding/json.Encoder).Encode":
		if nc, ok := ast.Unparen(selectorX(call)).(*ast.CallExpr); ok && len(nc.Args) == 1 && fr.writesResponse(nc.Args[0]) {
			f.out["json "+fr.shape(arg(0), f)] = true
		}
	case "(*encoding/json.Decoder).Decode":
		if nc, ok := ast.Unparen(selectorX(call)).(*ast.CallExpr); ok && len(nc.Args) == 1 && fr.readsBody(nc.Args[0]) {
			f.in["body "+fr.shape(arg(0), f)] = true
		}
	case "encoding/json.Unmarshal":
		if !strings.HasPrefix(fn.Pkg().Path(), corePkg+"internal/platform") && !fr.unset(arg(0)) {
			f.in["decode "+fr.shape(arg(1), f)] = true
		}
	default:
		return false
	}
	return true
}

// requestAccessorHeader is the request header each *http.Request accessor reads (BasicAuth: client_secret_basic).
var requestAccessorHeader = map[string]string{"UserAgent": "User-Agent", "Referer": "Referer", "BasicAuth": "Authorization"}

func selectorX(call *ast.CallExpr) ast.Expr {
	if sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr); ok {
		return sel.X
	}
	return nil
}

// writesResponse reports whether e is the ResponseWriter.
func (fr *hframe) writesResponse(e ast.Expr) bool {
	if e == nil {
		return false
	}
	t := fr.info().TypeOf(e)
	return t != nil && types.TypeString(t, nil) == "net/http.ResponseWriter"
}

// readsBody reports whether e reads the served request's body (r.Body, http.MaxBytesReader(w, r.Body, n)).
func (fr *hframe) readsBody(e ast.Expr) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "Body" && fr.isRequest(sel.X) {
			found = true
		}
		return !found
	})
	return found
}

// valuesSource says where a url.Values comes from: "query" (r.URL.Query()), "form" (r.Form, r.PostForm, a form body
// parsed with url.ParseQuery), "param", or "" for a field the caller's literal leaves out (nothing to read).
func (fr *hframe) valuesSource(e ast.Expr, depth int) string {
	if e == nil || depth > 10 {
		return "param"
	}
	info := fr.info()
	switch x := ast.Unparen(e).(type) {
	case *ast.CallExpr:
		fn := calleeOf(info, x)
		switch {
		case fn != nil && fn.FullName() == "(*net/url.URL).Query":
			return "query"
		case fn != nil && fn.FullName() == "net/url.ParseQuery" && len(x.Args) == 1 && fr.bodyDerived(x.Args[0], depth+1):
			return "form" // a form-encoded body parsed by hand (the SSLCommerz IPN)
		case fn != nil && fn.FullName() == "net/url.ParseQuery" && len(x.Args) == 1 && fr.unset(x.Args[0]):
			return ""
		}
	case *ast.SelectorExpr:
		if (x.Sel.Name == "Form" || x.Sel.Name == "PostForm") && fr.isRequest(x.X) {
			return "form"
		}
		if v, vf := fr.fieldValue(x, depth+1); v != nil { // in.Query of payment.WebhookInput{Query: r.URL.Query()}
			return vf.valuesSource(v, depth+1)
		}
		if fr.unset(x) {
			return ""
		}
	case *ast.Ident:
		obj := info.Uses[x]
		if i, ok := fr.fc.params[obj]; ok && fr.caller != nil && i < len(fr.args) {
			return fr.caller.valuesSource(fr.args[i], depth+1)
		}
		if rhs, ok := fr.fc.assignments(obj, true); ok && len(rhs) == 1 { // q, err := url.ParseQuery(…) too
			return fr.valuesSource(rhs[0], depth+1)
		}
	}
	return "param"
}

// headerSource says whose header set e is: "request" (r.Header of the served request), "response" (w.Header()) or "".
func (fr *hframe) headerSource(e ast.Expr, depth int) string {
	if e == nil || depth > 10 {
		return ""
	}
	info := fr.info()
	switch x := ast.Unparen(e).(type) {
	case *ast.CallExpr:
		fn := calleeOf(info, x)
		if fn != nil && fn.FullName() == "(net/http.ResponseWriter).Header" {
			return "response"
		}
		if fn != nil && fn.FullName() == "(net/http.Header).Clone" {
			return fr.headerSource(selectorX(x), depth+1)
		}
	case *ast.SelectorExpr:
		if x.Sel.Name == "Header" && fr.isRequest(x.X) {
			return "request"
		}
		if v, vf := fr.fieldValue(x, depth+1); v != nil { // in.Header of payment.WebhookInput{Header: r.Header.Clone()}
			return vf.headerSource(v, depth+1)
		}
	case *ast.Ident:
		obj := info.Uses[x]
		if i, ok := fr.fc.params[obj]; ok && fr.caller != nil && i < len(fr.args) {
			return fr.caller.headerSource(fr.args[i], depth+1)
		}
		if rhs, ok := fr.fc.assignments(obj, false); ok && len(rhs) == 1 {
			return fr.headerSource(rhs[0], depth+1)
		}
	}
	return ""
}

// shape is the JSON shape of a value, a parameter's through the caller's argument ("?" when it cannot be resolved).
func (fr *hframe) shape(e ast.Expr, f *httpFacts) string {
	if e == nil {
		return "?"
	}
	v := fr.fc.payload(e, 0)
	switch {
	case v.ok && v.param < 0:
		return strings.Join(v.vals, " | ")
	case v.ok && fr.caller != nil && v.param < len(fr.args):
		return fr.caller.shape(fr.args[v.param], f)
	}
	f.unresolved = append(f.unresolved, posKey(e))
	return "?"
}

// consts are the constants an argument can hold, a parameter's through the caller's argument (["?"] when unresolved).
func (fr *hframe) consts(e ast.Expr, kind constant.Kind, f *httpFacts) []string {
	if e != nil {
		v := fr.fc.consts(e, 0, kind)
		switch {
		case v.ok && v.param < 0:
			var out []string
			for _, s := range v.vals {
				out = append(out, strings.TrimPrefix(s, enumMark))
			}
			return out
		case v.ok && fr.caller != nil && v.param < len(fr.args):
			return fr.caller.consts(fr.args[v.param], kind, f)
		}
		f.unresolved = append(f.unresolved, posKey(e))
	}
	return []string{"?"}
}

// posKey names where an expression is (from internal/ on).
func posKey(e ast.Expr) string {
	p := sourceFset.Position(e.Pos())
	return fmt.Sprintf("%s:%d", srcKey(p.Filename, p.Line), p.Column)
}

// shapeHandlers lists every route of app.NewHandler with the contract its handler's source gives. A shape longer than
// internAt characters is written once at the end of the file under a name taken from its content (Sxxxxxxxx), so a
// type shared by many routes is read once and a rename of a Go type changes nothing.
func shapeHandlers(t *testing.T, d *module.Deps) string {
	_, ctxs := loadProgram(t)
	idx := newHandlerIndex(ctxs)
	full, ok := app.NewHandler(d, nil).(chi.Routes)
	if !ok {
		t.Fatal("snapshot tool: app.NewHandler is no chi router")
	}
	type route struct {
		key     routeKey
		in, out []string
		errs    *errNode
	}
	ea := errorAnalysis(t)
	var routes []route
	unresolved := map[string]int{} // source position → routes
	empty := 0
	err := chi.Walk(full, func(method, path string, h http.Handler, _ ...func(http.Handler) http.Handler) error {
		pc, err := handlerPC(h, idx.wrapLine)
		if err != nil {
			t.Errorf("snapshot tool: %s %s: %v", method, path, err)
			return nil
		}
		fr, body, err := idx.entry(pc)
		if err != nil {
			t.Errorf("snapshot tool: %s %s: %v", method, path, err)
			return nil
		}
		f := &httpFacts{in: map[string]bool{}, out: map[string]bool{}, visiting: map[*ast.FuncDecl]bool{fr.fc.decl: true}, ea: ea}
		fr.walk(body, f, 0)
		for _, u := range uniqSorted(f.unresolved) {
			unresolved[u]++
		}
		if len(f.out) == 0 {
			empty++
		}
		routes = append(routes, route{routeKey{method, path}, sortedKeys(f.in), sortedKeys(f.out), ea.root(fr.fc, body)})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	roots := make([]*errNode, len(routes))
	for i, r := range routes {
		roots[i] = r.errs
	}
	ea.solve(roots)
	t.Logf("error analysis: %d functions reached, %d codes or field names computed at run time (?): %s", len(ea.nodes),
		len(ea.unbound), strings.Join(slices.Sorted(maps.Keys(ea.unbound)), " "))
	t.Logf("http analysis: %d routes, %d routes with no success answer found, %d values computed at run time (?):",
		len(routes), empty, len(unresolved))
	for _, u := range slices.Sorted(maps.Keys(unresolved)) {
		t.Logf("  %s (%d routes)", u, unresolved[u])
	}
	sort.Slice(routes, func(i, j int) bool {
		if routes[i].key.path != routes[j].key.path {
			return routes[i].key.path < routes[j].key.path
		}
		return routes[i].key.method < routes[j].key.method
	})
	interned := map[string]string{}
	var b strings.Builder
	fmt.Fprintf(&b, "# %d routes: METHOD PATH, then what the handler reads (<) and answers on success (>)\n", len(routes))
	b.WriteString("#   < query|form|param NAME (form: r.Form, r.PostForm or a form body parsed with url.ParseQuery), header NAME (also\n")
	b.WriteString("#     what r.UserAgent, r.Referer and r.BasicAuth read: User-Agent, Referer, Authorization), cookie NAME (r.Cookie),\n")
	b.WriteString("#     body SHAPE (httpx.Decode), decode SHAPE (json.Unmarshal in the handler or a function it hands request data to)\n")
	b.WriteString("#   > STATUS [SHAPE|raw|redirect|text], body raw|file, json SHAPE (an encoder on the writer), header NAME[=VALUE]\n")
	b.WriteString("#   ! a problem it can build (apishape_errors_test.go): STATUS:CODE, field:NAME:CODE (a field error of 400 validation_failed)\n")
	b.WriteString("#   ? = a value computed at run time (not resolved from the source); S<hash> = a shape written out at the end of the file\n")
	for _, r := range routes {
		fmt.Fprintf(&b, "%s %s\n", r.key.method, r.key.path)
		for _, l := range r.in {
			fmt.Fprintf(&b, "  < %s\n", internShapes(l, interned))
		}
		for _, l := range r.out {
			fmt.Fprintf(&b, "  > %s\n", internShapes(l, interned))
		}
		for _, e := range r.errs.texts() {
			fmt.Fprintf(&b, "  ! %s\n", e)
		}
	}
	names := make([]string, 0, len(interned))
	for n := range interned {
		names = append(names, n)
	}
	sort.Strings(names)
	fmt.Fprintf(&b, "# %d shapes\n", len(names))
	for _, n := range names {
		fmt.Fprintf(&b, "%s = %s\n", n, interned[n])
	}
	return b.String()
}

// internAt is the length from which a shape is written once at the end of handlers.txt.
const internAt = 100

// internShapes replaces every object shape in line that is internAt characters or longer (innermost first) with its
// name, recording the definition.
func internShapes(line string, interned map[string]string) string {
	var stack []int
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '{':
			stack = append(stack, i)
		case '}':
			if len(stack) == 0 {
				continue
			}
			start := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if obj := line[start : i+1]; len(obj) >= internAt {
				h := fnv.New32a()
				h.Write([]byte(obj))
				name := fmt.Sprintf("S%08x", h.Sum32())
				interned[name] = obj
				line = line[:start] + name + line[i+1:]
				i = start + len(name) - 1
			}
		}
	}
	return line
}

// TestAPIShapeHandlerInputs pins the tool itself: the reads a provider adapter makes of what the handler hands it (in a
// payment.WebhookInput or commerce.WebhookRequest literal, as the body's bytes, through an interface method) count as
// the route's, a field the literal leaves out is not read, and the headers and cookies *http.Request's accessors read
// (BasicAuth, UserAgent, Cookie) are recorded. A regenerated handlers.txt that loses them would still pass TestAPIShape.
func TestAPIShapeHandlerInputs(t *testing.T) {
	blocks := map[string]map[string]bool{}
	cur := ""
	for _, l := range strings.Split(shapeHandlers(t, apiShapeDeps(t)), "\n") {
		if strings.HasPrefix(l, "  ") {
			blocks[cur][strings.TrimSpace(l)] = true
		} else if !strings.HasPrefix(l, "#") {
			cur = l
			blocks[cur] = map[string]bool{}
		}
	}
	for _, c := range []struct {
		route, line string
		want        bool
	}{
		{"POST /hooks/payments/stripe", "< header Stripe-Signature", true},         // stripeProvider.ParseWebhook via payment.Provider
		{"POST /hooks/billing/stripe", "< header Stripe-Signature", true},          // through billing's service, then the interface
		{"POST /hooks/payments/sslcommerz", "< form tran_id", true},                // url.ParseQuery of the body read with readBody(r)
		{"POST /hooks/payments/sslcommerz", "< form verify_sign", true},            // sslcommerzProvider.ParseWebhook on in.Body
		{"GET /hooks/billing/bkash", "< query paymentID", true},                    // callbackHint on in.Query, five calls from r.URL.Query()
		{"POST /hooks/connect/{platform}", "< header X-Shopify-Hmac-Sha256", true}, // commerce.WebhookVerifier.VerifyWebhook
		{"POST /hooks/connect/{platform}", "< header X-Wc-Webhook-Source", true},
		{"POST /hooks/connect/{platform}", "< query account", true},
		{"POST /hooks/notify/sms/{provider}", "< form MessageSid", true}, // Twilio.ParseReceipts on io.ReadAll(r.Body)
		{"GET /hooks/billing/bkash", "< param tran_id", false},           // WebhookInput{Query: q}: no body to parse
		{"GET /hooks/billing/bkash", "< header Stripe-Signature", false}, // nor a header
		{"POST /oauth/token", "< header Authorization", true},            // r.BasicAuth in authenticateClient (client_secret_basic)
		{"POST /oauth/revoke", "< header Authorization", true},
		{"POST /public/v1/checkout/links/{token}/submit", "< header User-Agent", true},  // r.UserAgent in checkout's metaOf
		{"POST /public/v1/play/games/{token}/play", "< header User-Agent", true},        // play's metaOf
		{"POST /public/v1/try/experiences/{token}/events", "< header User-Agent", true}, // try's metaOf
		{"POST /v1/notify/feedback", "< header User-Agent", true},                       // submitFeedback's argument
		{"GET /public/v1/connect/oauth/callback", "< cookie ?", true},                   // takeBindCookie: the name hashes the state
		{"POST /public/v1/connect/oauth/callback", "< cookie ?", false},                 // the key grant carries no binding cookie
	} {
		b, ok := blocks[c.route]
		if !ok {
			t.Errorf("%s: no such route in handlers.txt", c.route)
			continue
		}
		if b[c.line] != c.want {
			t.Errorf("%s: %q listed = %v, want %v", c.route, c.line, b[c.line], c.want)
		}
	}
}
