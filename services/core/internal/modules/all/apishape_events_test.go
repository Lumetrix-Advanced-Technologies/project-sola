package all

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/types"
	"sort"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// The event payloads and the error codes are read from the source (apishape_source_test.go): payloads are built where
// they are published, often in unexported structs, so no registry knows their shape. The analysis follows each value
// handed to events.New / events.MustNew, through every wrapper that passes the event type and the payload on, to the
// call that names the type as a constant (or, for a type built from an enum such as contracts.OrderStatus.EventType(),
// every value of the enum that a manifest declares). There the payload's static type gives its JSON shape.

// --- events ------------------------------------------------------------------------------------------------------------

// publisher describes a function that turns arguments into an event: the event type is the constant(s) in types or the
// argument at typArg; the payload is the shape(s) in shapes or the argument at dataArg.
type publisher struct {
	typArg  int
	types   []string
	dataArg int
	shapes  []string
}

func (p publisher) key() string {
	return fmt.Sprintf("%d|%s|%d|%s", p.typArg, strings.Join(p.types, ","), p.dataArg, strings.Join(p.shapes, ","))
}

// eventPayloads runs the publisher analysis to a fixed point and returns every event type with its payload shapes,
// and the call sites it could not resolve (logged, not snapshotted). A type taken from every value of an enum is kept
// only when a manifest declares it (declared).
func eventPayloads(t *testing.T, declared map[string]bool) (map[string][]string, []string) {
	_, ctxs := loadProgram(t)
	pubs := map[string]publisher{
		corePkg + "internal/platform/events.New":     {typArg: 1, dataArg: 3},
		corePkg + "internal/platform/events.MustNew": {typArg: 1, dataArg: 3},
	}
	for round := 0; ; round++ {
		if round > 20 {
			t.Fatal("snapshot tool: the publisher analysis does not converge")
		}
		found := map[string]map[string]bool{}
		var unresolved []string
		next := map[string]map[string]publisher{}
		for _, fc := range ctxs {
			ast.Inspect(fc.decl.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				fn := calleeOf(fc.pkg.info, call)
				if fn == nil {
					return true
				}
				pub, ok := pubs[fn.FullName()]
				if !ok {
					return true
				}
				self := fc.self()
				emit := func(types, shapes []string) {
					for _, ty := range types {
						if name, fromEnum := strings.CutPrefix(ty, enumMark); fromEnum {
							if !declared[name] {
								continue
							}
							ty = name
						}
						if ty == "" { // a helper's "no event" result
							continue
						}
						if found[ty] == nil {
							found[ty] = map[string]bool{}
						}
						for _, s := range shapes {
							found[ty][s] = true
						}
					}
				}
				if pub.types == nil && pub.shapes == nil && max(pub.typArg, pub.dataArg) < len(call.Args) {
					if pairs, ok := fc.paired(call.Args[pub.typArg], call.Args[pub.dataArg]); ok {
						for _, pr := range pairs {
							emit(pr[0], pr[1])
						}
						return true
					}
				}
				typ := resolved{vals: pub.types, param: -1, ok: true}
				if pub.types == nil {
					if pub.typArg >= len(call.Args) {
						return true
					}
					typ = fc.strings(call.Args[pub.typArg], 0)
				}
				data := resolved{vals: pub.shapes, param: -1, ok: true}
				if pub.shapes == nil {
					if pub.dataArg >= len(call.Args) {
						return true
					}
					data = fc.payload(call.Args[pub.dataArg], 0)
				}
				if !typ.ok || !data.ok {
					unresolved = append(unresolved, fmt.Sprintf("%s (calls %s)", self, fn.Name()))
					if !typ.ok && data.ok && data.param < 0 {
						emit([]string{moduleOf(fc.pkg.path) + ".*" + runTimeBucket}, data.vals)
					}
					return true
				}
				if typ.param < 0 && data.param < 0 {
					emit(typ.vals, data.vals)
					return true
				}
				np := publisher{typArg: typ.param, types: typ.vals, dataArg: data.param, shapes: data.vals}
				if next[self] == nil {
					next[self] = map[string]publisher{}
				}
				next[self][np.key()] = np
				return true
			})
		}
		grown := false
		for self, set := range next {
			merged, changed := mergePublishers(pubs[self], set)
			if _, had := pubs[self]; !had || changed {
				pubs[self] = merged
				grown = true
			}
		}
		if !grown {
			out := map[string][]string{}
			for ty, set := range found {
				for s := range set {
					out[ty] = append(out[ty], s)
				}
				sort.Strings(out[ty])
			}
			return out, uniqSorted(unresolved)
		}
	}
}

// paired resolves an event type and a payload read from the same struct value (for _, e := range pending {
// publish(e.typ, e.data) }): each literal of the struct pairs its own type with its own payload.
func (fc *funcCtx) paired(typArg, dataArg ast.Expr) ([][2][]string, bool) {
	tk, tsel := fc.fieldOf(typArg)
	dk, dsel := fc.fieldOf(dataArg)
	if tk == "" || dk == "" {
		return nil, false
	}
	tx, ok1 := ast.Unparen(tsel.X).(*ast.Ident)
	dx, ok2 := ast.Unparen(dsel.X).(*ast.Ident)
	if !ok1 || !ok2 || fc.pkg.info.Uses[tx] == nil || fc.pkg.info.Uses[tx] != fc.pkg.info.Uses[dx] {
		return nil, false
	}
	payloadOf := map[*ast.CompositeLit]fieldSite{}
	for _, site := range fc.sites(dk, dsel) {
		if site.lit == nil {
			return nil, false
		}
		payloadOf[site.lit] = site
	}
	var pairs [][2][]string
	for _, site := range fc.sites(tk, tsel) {
		if site.lit == nil {
			return nil, false
		}
		typ := site.fc.strings(site.expr, 1)
		data := resolved{vals: []string{"{}"}, param: -1, ok: true} // the payload left out: nil, which events.New writes as {}
		if ds, ok := payloadOf[site.lit]; ok {
			data = ds.fc.payload(ds.expr, 1)
		}
		if !typ.ok || typ.param >= 0 || !data.ok || data.param >= 0 {
			return nil, false
		}
		pairs = append(pairs, [2][]string{typ.vals, data.vals})
	}
	return pairs, len(pairs) > 0
}

// runTimeBucket ends the pseudo type under which a module's payloads with an unresolved event type are pinned.
const runTimeBucket = " (a type named at run time)"

// moduleOf names the module (or the package outside internal/modules) of an import path.
func moduleOf(path string) string {
	rel := strings.TrimPrefix(path, corePkg)
	if m, ok := strings.CutPrefix(rel, "internal/modules/"); ok {
		id, _, _ := strings.Cut(m, "/")
		return id
	}
	return rel
}

// mergePublishers folds the ways one function hands events on into one descriptor: a function passing its parameter
// on in one place and a constant in another is recorded with both (the parameter wins for the resolution of callers;
// the constants are already emitted where they are named).
func mergePublishers(old publisher, set map[string]publisher) (publisher, bool) {
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	m := set[keys[0]]
	for _, k := range keys[1:] {
		p := set[k]
		if m.typArg < 0 && p.typArg >= 0 {
			m.typArg, m.types = p.typArg, nil
		} else if m.typArg < 0 && p.typArg < 0 {
			m.types = uniqSorted(append(m.types, p.types...))
		}
		if m.dataArg < 0 && p.dataArg >= 0 {
			m.dataArg, m.shapes = p.dataArg, nil
		} else if m.dataArg < 0 && p.dataArg < 0 {
			m.shapes = uniqSorted(append(m.shapes, p.shapes...))
		}
	}
	return m, m.key() != old.key()
}

// shapeEvents lists every event type a manifest publishes or the analysis found, with its NATS subject, the modules
// that declare it, the durable consumers whose patterns match it and the payload shapes of every place that emits it.
func shapeEvents(t *testing.T, d *module.Deps) string {
	declared := map[string][]string{}
	var consumers []struct {
		name  string
		types []string
	}
	for _, m := range d.Platform.Registry.Modules() {
		man := m.Manifest()
		for _, ty := range man.Publishes {
			declared[ty] = append(declared[ty], man.ID)
		}
		if s, ok := m.(module.Subscriber); ok {
			for _, sub := range s.Subscriptions() {
				consumers = append(consumers, struct {
					name  string
					types []string
				}{man.ID + "__" + sub.Name, sub.Types})
			}
		}
	}
	all := map[string]bool{}
	for ty := range declared {
		all[ty] = true
	}
	payloads, unresolved := eventPayloads(t, all)
	for _, u := range unresolved {
		t.Logf("event analysis: unresolved call in %s", u)
	}
	for ty := range payloads {
		all[ty] = true
	}
	types := make([]string, 0, len(all))
	for ty := range all {
		types = append(types, ty)
	}
	sort.Strings(types)
	buckets, found := 0, 0
	for _, ty := range types {
		switch {
		case strings.HasSuffix(ty, runTimeBucket):
			buckets++
		case len(payloads[ty]) > 0:
			found++
		}
	}
	var b strings.Builder
	noun := "buckets"
	if buckets == 1 {
		noun = "bucket"
	}
	fmt.Fprintf(&b, "# %d event types (%d with a payload found in the source) and %d %s of payloads whose type is named at run time\n",
		len(types)-buckets, found, buckets, noun)
	b.WriteString("# TYPE subject publishes=<manifests> consumers=<durable consumers>\n")
	b.WriteString("#   payload <JSON shape>: one line per distinct shape the source emits (key? = omitempty, ?type = may be null)\n")
	for _, ty := range types {
		var cons []string
		for _, c := range consumers {
			for _, p := range c.types {
				if events.MatchType(p, ty) {
					cons = append(cons, c.name)
					break
				}
			}
		}
		pub := strings.Join(uniqSorted(declared[ty]), ",")
		if pub == "" {
			pub = "-"
		}
		fmt.Fprintf(&b, "%s subject=%s%s publishes=%s consumers=%s\n", ty, events.SubjectPrefix, ty, pub, strings.Join(uniqSorted(cons), ","))
		for _, s := range payloads[ty] {
			fmt.Fprintf(&b, "  payload %s\n", s)
		}
		if len(payloads[ty]) == 0 {
			b.WriteString("  payload (not found in the source)\n")
		}
	}
	return b.String()
}

// --- error codes -------------------------------------------------------------------------------------------------------

// errorCtors maps an apperr constructor to the index of its code argument and the status it answers ("field" for a
// field error's code inside a 400 validation_failed).
var errorCtors = map[string]struct {
	arg    int
	status string
}{
	"BadRequest": {0, "400"}, "Conflict": {0, "409"}, "Forbidden": {0, "403"}, "UnauthorizedCode": {0, "401"},
	"Unprocessable": {0, "422"}, "Unavailable": {0, "503"}, "Field": {1, "field"},
}

// shapeErrors lists every problem code the Go source can answer with: the fixed codes of the apperr constructors, and
// every constant code handed to one (or set in an apperr.Error literal) anywhere outside the tests, by status. A code
// computed at run time is not listed (the count of such calls is logged).
func shapeErrors(t *testing.T, _ *module.Deps) string {
	codes := map[string]bool{}
	for _, e := range []*apperr.Error{apperr.NotFound("x", nil), apperr.Invalid(""), apperr.Unauthorized(""),
		apperr.RateLimited(""), apperr.Internal(nil), apperr.Conflict("", ""), apperr.Forbidden("", ""),
		apperr.Unprocessable("", ""), apperr.Unavailable("", "")} {
		codes[fmt.Sprintf("%d %s", e.Status(), e.Code)] = true
	}
	dynamic := 0
	for _, p := range loadSource(t) {
		for _, f := range p.files {
			ast.Inspect(f, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.CallExpr:
					fn := calleeOf(p.info, x)
					if fn == nil || fn.Pkg() == nil || fn.Pkg().Path() != corePkg+"internal/platform/apperr" {
						return true
					}
					c, ok := errorCtors[fn.Name()]
					if !ok || c.arg >= len(x.Args) {
						return true
					}
					tv := p.info.Types[x.Args[c.arg]]
					if tv.Value == nil || tv.Value.Kind() != constant.String {
						dynamic++
						return true
					}
					if code := constant.StringVal(tv.Value); code != "" {
						codes[c.status+" "+code] = true
					}
				case *ast.CompositeLit:
					named, ok := types.Unalias(p.info.TypeOf(x)).(*types.Named)
					if !ok || named.Obj().Pkg() == nil || named.Obj().Pkg().Path() != corePkg+"internal/platform/apperr" ||
						named.Obj().Name() != "Error" {
						return true
					}
					var kind, code constant.Value
					for _, el := range x.Elts {
						kv, ok := el.(*ast.KeyValueExpr)
						if !ok {
							continue
						}
						switch k, _ := kv.Key.(*ast.Ident); {
						case k == nil:
						case k.Name == "Kind":
							kind = p.info.Types[kv.Value].Value
						case k.Name == "Code":
							code = p.info.Types[kv.Value].Value
						}
					}
					if kind == nil || code == nil || code.Kind() != constant.String {
						dynamic++
						return true
					}
					k, _ := constant.Int64Val(kind)
					codes[fmt.Sprintf("%d %s", (&apperr.Error{Kind: apperr.Kind(k)}).Status(), constant.StringVal(code))] = true
				}
				return true
			})
		}
	}
	t.Logf("error codes: %d calls with a code computed at run time", dynamic)
	lines := make([]string, 0, len(codes))
	for c := range codes {
		lines = append(lines, c)
	}
	sort.Strings(lines)
	var b strings.Builder
	fmt.Fprintf(&b, "# %d problem codes (status code; \"field\" = a field error's code)\n", len(lines))
	for _, l := range lines {
		b.WriteString(l + "\n")
	}
	return b.String()
}
