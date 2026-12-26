package main

import (
	"fmt"
	"go/constant"
	"go/types"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// gen renders the SDK's generated files from the spec (spec.go) and the loaded Go source.
type gen struct {
	src   *source
	files []*file
	decls map[*types.TypeName][]*decl // a Go type (a defined type or an alias) → its TS declarations, first the canonical one
	errs  []string
	// expanding holds the named structs being written out (a struct met again inside itself has to be declared)
	expanding map[*types.TypeName]bool
	hand      map[string][]string // the types the SDK modules declare by hand: name → modules (sorted)
	input     bool                // the declaration being written is a request body (spec: an "in" line)
}

// file is one generated file: packages/sdk/src/generated/<module>.generated.ts.
type file struct {
	module  string
	decls   []*decl
	imports map[string]map[string]bool // "../types" or "./<module>.generated" → the names it imports
}

// decl is one exported TS type: an interface for a Go struct, a union of string literals for a Go enum (a string type
// with constants), any other type as an alias.
type decl struct {
	name string
	obj  *types.TypeName
	file *file
	// same is the canonical declaration this one re-exports (the Go type listed under the same name by an earlier
	// module); nil for a declaration of its own.
	same *decl
	// input: a request body (a pointer field may be left out, so it is optional)
	input bool
}

// declOf is the declaration a reference to obj in f names: f's own one when f declares obj under its own name, else
// the canonical one (nil: obj is not declared, so it is written out).
func (g *gen) declOf(obj *types.TypeName, f *file) *decl {
	ds := g.decls[obj]
	for _, d := range ds {
		if d.file == f && d.same == nil {
			return d
		}
	}
	if len(ds) > 0 {
		return ds[0]
	}
	return nil
}

// The Go types the SDK writes without looking inside: the wire form of the value, or (fields) the type's own fields
// although it marshals itself (its MarshalJSON keeps or extends the shape). Every other type with a MarshalJSON or
// MarshalText must be listed here: the generator refuses to guess its shape.
var custom = map[string]struct {
	ts     string   // the TS type ("%s": the type arguments, comma separated)
	in     string   // the TS type in a request, when it reads more than it writes
	from   string   // the module ts imports from
	fields bool     // the type's own fields (the method writes the struct as it is, add appended)
	add    []string // members the method adds
	drop   []string // JSON keys the method leaves out
}{
	"time.Time":                   {ts: "Timestamp", from: "../types"},
	"platform/rbac.Role":          {ts: "Role", from: "../types"},
	"contracts.OrderStatus":       {ts: "OrderStatus", from: "../types"},
	"github.com/google/uuid.UUID": {ts: "ID", from: "../types"},
	"encoding/json.RawMessage":    {ts: "unknown"},
	"platform/httpx.Page":         {ts: "Page<%s>", from: "../types"},
	"platform/qty.Qty":            {ts: "string", in: "number | string"}, // "1.5": a decimal string (a request may send a number)
	"platform/money.Amount":       {ts: "MoneyValue", from: "../types"},  // {minor, currency}, the currency normalised
	"modules/books.Date":          {ts: "string"},                        // "2026-12-31"
	"modules/books.Rate":          {ts: "string"},                        // "1.234567": a decimal string
	"modules/crm.Optional":        {ts: "%s | null"},                     // a PATCH member: absent, null or a value
	"modules/play.Opt":            {ts: "%s | null"},
	"modules/try.opt":             {ts: "%s | null"},
	"modules/sales.Source":        {fields: true}, // its fields, and unknown keys it read kept
	"modules/identity.Member":     {fields: true, add: []string{"id: ID"}},
	"modules/shield.Assessment":   {fields: true, add: []string{"summary?: string"}},
	"modules/billing.Issuer":      {fields: true, drop: []string{"entity"}},
	"platform/apperr.Problem":     {fields: true},
}

// qualified names a type by its package path below internal/ (or its full path outside the module) and its name.
func qualified(obj *types.TypeName) string {
	if obj.Pkg() == nil {
		return obj.Name()
	}
	return strings.TrimPrefix(obj.Pkg().Path(), corePkg) + "." + obj.Name()
}

func (g *gen) errorf(format string, args ...any) {
	g.errs = append(g.errs, fmt.Sprintf(format, args...))
}

// use records that f refers to name from the module from (another generated file or ../types).
func (f *file) use(from, name string) {
	if from == "" || from == "./"+f.module+".generated" {
		return
	}
	if f.imports[from] == nil {
		f.imports[from] = map[string]bool{}
	}
	f.imports[from][name] = true
}

// typeName is the declared object of a named type or an alias (nil for any other type).
func typeName(t types.Type) *types.TypeName {
	switch n := t.(type) {
	case *types.Named:
		return n.Obj()
	case *types.Alias:
		return n.Obj()
	}
	return nil
}

func typeArgs(t types.Type) *types.TypeList {
	switch n := t.(type) {
	case *types.Named:
		return n.TypeArgs()
	case *types.Alias:
		return n.TypeArgs()
	}
	return nil
}

// ts is the TS type of a Go type as encoding/json writes it, in f.
func (g *gen) ts(t types.Type, f *file) string {
	if obj := typeName(t); obj != nil {
		args := typeArgs(t)
		argText := func() string {
			var parts []string
			for i := 0; args != nil && i < args.Len(); i++ {
				parts = append(parts, g.ts(args.At(i), f))
			}
			return strings.Join(parts, ", ")
		}
		if d := g.declOf(obj, f); d != nil {
			if d.file != f && contains(g.hand[d.name], f.module) {
				// the module declares its own type of that name by hand (a looser view): that one
				f.use("../modules/"+f.module, d.name)
				return d.name
			}
			f.use("./"+d.file.module+".generated", d.name)
			if args != nil && args.Len() > 0 {
				return d.name + "<" + argText() + ">"
			}
			return d.name
		}
		if c, ok := custom[qualified(obj)]; ok && c.in != "" && g.input {
			return c.in
		}
		if c, ok := custom[qualified(obj)]; ok && c.ts != "" {
			if c.from != "" {
				f.use(c.from, strings.SplitN(c.ts, "<", 2)[0])
			}
			if strings.Contains(c.ts, "%s") {
				return fmt.Sprintf(c.ts, argText())
			}
			return c.ts
		}
		if enum := g.enum(obj); enum != nil {
			return strings.Join(enum, " | ")
		}
		if n, ok := t.(*types.Named); ok && marshalsItself(n) {
			if _, ok := custom[qualified(obj)]; !ok {
				g.errorf("%s marshals itself: add it to custom (render.go) with its wire shape", qualified(obj))
				return "unknown"
			}
		}
		if a, ok := t.(*types.Alias); ok {
			return g.ts(types.Unalias(a), f)
		}
	}
	switch u := t.Underlying().(type) {
	case *types.Basic:
		switch {
		case u.Info()&types.IsString != 0:
			return "string"
		case u.Info()&types.IsBoolean != 0:
			return "boolean"
		case u.Info()&types.IsNumeric != 0:
			return "number"
		}
	case *types.Pointer:
		return g.ts(u.Elem(), f) + " | null"
	case *types.Slice:
		if b, ok := u.Elem().Underlying().(*types.Basic); ok && b.Kind() == types.Byte {
			return "string" // base64
		}
		return arrayOf(g.ts(u.Elem(), f))
	case *types.Array:
		return arrayOf(g.ts(u.Elem(), f))
	case *types.Map:
		return "Record<string, " + g.ts(u.Elem(), f) + ">"
	case *types.Interface:
		return "unknown"
	case *types.Struct:
		var obj *types.TypeName
		if n, ok := t.(*types.Named); ok {
			obj = n.Obj()
			if g.expanding[obj] {
				g.errorf("%s contains itself: list it in the spec so it is declared", qualified(obj))
				return "unknown"
			}
			g.expanding[obj] = true
			defer delete(g.expanding, obj)
		}
		// an embedded struct the SDK declares is written by its name: `Tax & { … }`
		var parts []string
		skip := map[types.Type]bool{}
		for i := 0; i < u.NumFields(); i++ {
			v := u.Field(i)
			if name, _, _ := strings.Cut(reflect.StructTag(u.Tag(i)).Get("json"), ","); !v.Embedded() || name != "" {
				continue
			}
			if n := typeName(types.Unalias(v.Type())); n != nil && g.declOf(n, f) != nil {
				parts = append(parts, g.ts(v.Type(), f))
				skip[v.Type()] = true
			}
		}
		members := g.members(u, f, obj, "", skip)
		if len(members) > 0 || len(parts) == 0 {
			parts = append(parts, "{ "+strings.Join(members, "; ")+" }")
		}
		if len(parts) == 1 && parts[0] == "{  }" {
			return "Record<string, never>"
		}
		return strings.Join(parts, " & ")
	case *types.TypeParam:
		return u.Obj().Name()
	}
	g.errorf("no TS type for %s", t)
	return "unknown"
}

func arrayOf(elem string) string {
	if topLevel(elem, " | ") || topLevel(elem, " & ") {
		return "(" + elem + ")[]"
	}
	return elem + "[]"
}

// topLevel reports whether sep occurs in t outside brackets and string literals.
func topLevel(t, sep string) bool {
	depth, quote := 0, byte(0)
	for i := 0; i < len(t); i++ {
		switch c := t[i]; {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '`':
			quote = c
		case c == '{' || c == '(' || c == '[' || c == '<':
			depth++
		case c == '}' || c == ')' || c == ']' || c == '>':
			depth--
		case depth == 0 && strings.HasPrefix(t[i:], sep):
			return true
		}
	}
	return false
}

// enum lists the values of a string type with constants (a defined type, or an alias such as `type Status = string`
// whose constants are declared with it), quoted; nil for any other type.
func (g *gen) enum(obj *types.TypeName) []string {
	if b, ok := obj.Type().Underlying().(*types.Basic); !ok || b.Info()&types.IsString == 0 {
		return nil
	}
	if _, isAlias := obj.Type().(*types.Alias); !isAlias {
		if _, isNamed := obj.Type().(*types.Named); !isNamed {
			return nil
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, c := range g.src.consts[obj.Pkg()] {
		if typeName(c.Type()) != obj {
			continue
		}
		v := constant.StringVal(c.Val())
		if !seen[v] {
			seen[v] = true
			out = append(out, quote(v))
		}
	}
	return out
}

func quote(s string) string {
	return "'" + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), "'", `\'`) + "'"
}

// field is one JSON member of a struct.
type field struct {
	key, typ, doc string
	opt           bool
	depth         int
}

// members are the JSON members of a struct as encoding/json writes them (embedded structs without a name promoted, a
// shallower field winning over a deeper one of the same key; skip: the embedded fields written by name instead), each
// as `key?: type`; indent > "" writes one per line with its doc comment.
func (g *gen) members(st *types.Struct, f *file, obj *types.TypeName, indent string, skip map[types.Type]bool) []string {
	var fields []field
	var walk func(st *types.Struct, depth int)
	walk = func(st *types.Struct, depth int) {
		for i := 0; i < st.NumFields(); i++ {
			v := st.Field(i)
			tag := reflect.StructTag(st.Tag(i))
			name, opts, _ := strings.Cut(tag.Get("json"), ",")
			if name == "-" && opts == "" {
				continue
			}
			if v.Embedded() && name == "" && depth == 0 && skip[v.Type()] {
				continue
			}
			if v.Embedded() && name == "" {
				ft := types.Unalias(v.Type())
				if p, ok := ft.(*types.Pointer); ok {
					ft = types.Unalias(p.Elem())
				}
				if inner, ok := ft.Underlying().(*types.Struct); ok {
					if n, isNamed := ft.(*types.Named); !isNamed || !marshalsItself(n) || custom[qualified(n.Obj())].fields {
						walk(inner, depth+1)
						continue
					}
				}
			}
			if !v.Exported() {
				continue
			}
			if name == "" {
				name = v.Name()
			}
			o := "," + opts + ","
			fd := field{key: name, depth: depth, doc: g.src.docs[v],
				opt: strings.Contains(o, ",omitempty,") || strings.Contains(o, ",omitzero,")}
			ft := v.Type()
			// a pointer an answer leaves out when nil is never null
			if p, ok := types.Unalias(ft).(*types.Pointer); ok && (fd.opt || g.input) {
				ft = p.Elem()
			}
			// a request may leave out any member (it decodes as the zero value): `ts:"!"` marks the ones the server requires
			if g.input {
				fd.opt = true
			}
			ov := parseTag(tag.Get("ts"))
			if ov.omit {
				continue
			}
			switch {
			case ov.typ != "":
				fd.typ = ov.typ
				g.useNames(ov.typ, f)
			case strings.Contains(o, ",string,"):
				fd.typ = "string"
			default:
				fd.typ = g.ts(ft, f)
			}
			if ov.null {
				fd.typ += " | null"
			}
			if ov.opt != nil {
				fd.opt = *ov.opt
			}
			fields = append(fields, fd)
		}
	}
	walk(st, 0)
	// encoding/json: of several fields with one key the shallowest wins (ties: none, both dropped)
	best := map[string]int{}
	count := map[string]int{}
	for _, fd := range fields {
		if d, ok := best[fd.key]; !ok || fd.depth < d {
			best[fd.key], count[fd.key] = fd.depth, 0
		}
		if fd.depth == best[fd.key] {
			count[fd.key]++
		}
	}
	var add, drop []string
	if obj != nil {
		add, drop = custom[qualified(obj)].add, custom[qualified(obj)].drop
	}
	var out []string
	for _, fd := range fields {
		if fd.depth != best[fd.key] || count[fd.key] > 1 || contains(drop, fd.key) {
			continue
		}
		key := fd.key
		if !isIdent(key) {
			key = strconv.Quote(key)
		}
		if fd.opt {
			key += "?"
		}
		line := key + ": " + fd.typ
		if indent != "" {
			out = append(out, jsdoc(fd.doc, indent)+indent+line)
		} else {
			out = append(out, line)
		}
	}
	for _, a := range add {
		if indent != "" {
			out = append(out, indent+a)
		} else {
			out = append(out, a)
		}
		if strings.Contains(a, "ID") {
			f.use("../types", "ID")
		}
	}
	return out
}

// tsTag is a field's `ts` tag, for what the Go type cannot say: "-" leaves the member out of the SDK (bookkeeping the
// console never reads, such as tenant_id), "?" makes the member optional, "!" required (a request
// member the server insists on), "null" adds null (a nil slice or map the server writes as null, a member a request may
// clear), and anything else is the type, written in TypeScript: `ts:"?"`, `ts:"! null"`, `ts:"'a' | 'b'"`,
// `ts:"true"`. A name in it is a generated type or one an SDK module declares by hand (a template literal type, a
// deliberately looser view).
type tsTag struct {
	omit bool
	opt  *bool
	null bool
	typ  string
}

func parseTag(v string) tsTag {
	var t tsTag
	v = strings.TrimSpace(v)
	if v == "-" {
		return tsTag{omit: true}
	}
	if v != "" && (v[0] == '?' || v[0] == '!') {
		opt := v[0] == '?'
		t.opt, v = &opt, strings.TrimSpace(v[1:])
	}
	if v == "null" {
		t.null = true
	} else {
		t.typ = v
	}
	return t
}

// tsGlobals are the names a `ts` tag may use that need no import.
var tsGlobals = map[string]bool{"Record": true, "Partial": true, "Pick": true, "Omit": true, "Array": true, "Readonly": true}

// useNames imports the types a `ts` tag names: a generated declaration from its file, any other from the SDK module
// the file belongs to (a type only TypeScript knows, such as a template literal; the module re-exports this file, and
// type-only imports may go both ways).
func (g *gen) useNames(text string, f *file) {
	for _, name := range tsName.FindAllString(stripQuoted(text), -1) {
		switch {
		case tsGlobals[name]:
		case name == "ID" || name == "Timestamp" || name == "MoneyValue" || name == "Role" || name == "OrderStatus":
			f.use("../types", name)
		default:
			// the file's own module first (generated, then by hand), then the others
			d := g.byTSName(name, f)
			mods := g.hand[name]
			switch {
			case d != nil && d.file == f:
			case contains(mods, f.module):
				f.use("../modules/"+f.module, name)
			case d != nil:
				f.use("./"+d.file.module+".generated", name)
			case len(mods) > 0:
				f.use("../modules/"+mods[0], name)
			default:
				g.errorf("%s: a ts tag names %s, which neither Go nor an SDK module declares", f.module, name)
			}
		}
	}
}

var tsName = regexp.MustCompile(`\b[A-Z][A-Za-z0-9_]*\b`)

// stripQuoted drops the string literals of a TS type ('a' | 'b').
func stripQuoted(s string) string {
	return regexp.MustCompile(`'[^']*'|"[^"]*"|`+"`[^`]*`").ReplaceAllString(s, "")
}

// byTSName is the declaration a TS name in f refers to: f's own, else the first module's that declares it.
func (g *gen) byTSName(name string, f *file) *decl {
	var first *decl
	for _, ff := range g.files {
		for _, d := range ff.decls {
			if d.name != name {
				continue
			}
			if ff == f {
				return d
			}
			if first == nil && d.same == nil {
				first = d
			}
		}
	}
	return first
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func isIdent(s string) bool {
	for i, r := range s {
		if !(r == '_' || r == '$' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return s != ""
}

// jsdoc writes a Go doc comment as a JSDoc block (nothing when there is none).
func jsdoc(doc, indent string) string {
	doc = strings.TrimSpace(strings.ReplaceAll(doc, "*/", "*\\/"))
	if doc == "" {
		return ""
	}
	lines := strings.Split(doc, "\n")
	if len(lines) == 1 {
		return indent + "/** " + lines[0] + " */\n"
	}
	var b strings.Builder
	b.WriteString(indent + "/**\n")
	for _, l := range lines {
		b.WriteString(strings.TrimRight(indent+" * "+l, " ") + "\n")
	}
	b.WriteString(indent + " */\n")
	return b.String()
}

// declText is the declaration of d.
func (g *gen) declText(d *decl) string {
	f := d.file
	g.input = d.input
	doc := jsdoc(g.src.docs[d.obj], "")
	t := d.obj.Type()
	tparams := ""
	if n, ok := t.(*types.Named); ok && n.TypeParams().Len() > 0 {
		var ps []string
		for i := 0; i < n.TypeParams().Len(); i++ {
			ps = append(ps, n.TypeParams().At(i).Obj().Name())
		}
		tparams = "<" + strings.Join(ps, ", ") + ">"
	}
	if c, ok := custom[qualified(d.obj)]; ok && !c.fields {
		g.errorf("%s is written as %q: it cannot be declared", qualified(d.obj), c.ts)
	}
	if st, ok := t.Underlying().(*types.Struct); ok {
		if _, isAlias := t.(*types.Alias); !isAlias {
			ms := g.members(st, f, d.obj, "  ", nil)
			if len(ms) == 0 {
				return doc + "export interface " + d.name + tparams + " {}\n"
			}
			return doc + "export interface " + d.name + tparams + " {\n" + strings.Join(ms, "\n") + "\n}\n"
		}
	}
	if enum := g.enum(d.obj); enum != nil {
		return doc + "export type " + d.name + " = " + strings.Join(enum, " | ") + "\n"
	}
	var body string
	if a, ok := t.(*types.Alias); ok {
		body = g.ts(a.Rhs(), f)
	} else {
		body = g.ts(t.Underlying(), f)
	}
	return doc + "export type " + d.name + tparams + " = " + body + "\n"
}

const header = `// GENERATED by services/core/cmd/gen-sdk from the Go types (do not edit): cd services/core && go run ./cmd/gen-sdk
// Checked by TestGeneratedSDKIsCurrent (go test ./cmd/gen-sdk). The module that re-exports it: ../modules/%s.ts.
`

// render returns the text of every generated file by its name.
func (g *gen) render() map[string]string {
	out := map[string]string{}
	for _, f := range g.files {
		f.imports = map[string]map[string]bool{}
		var body strings.Builder
		reexports := map[string][]string{}
		for _, d := range f.decls {
			if d.same != nil {
				from := "./" + d.same.file.module + ".generated"
				reexports[from] = append(reexports[from], d.name)
				continue
			}
			if body.Len() > 0 {
				body.WriteString("\n")
			}
			body.WriteString(g.declText(d))
		}
		var b strings.Builder
		fmt.Fprintf(&b, header, f.module)
		froms := make([]string, 0, len(f.imports))
		for from := range f.imports {
			froms = append(froms, from)
		}
		sort.Strings(froms)
		if len(froms) > 0 {
			b.WriteString("\n")
		}
		for _, from := range froms {
			names := make([]string, 0, len(f.imports[from]))
			for n := range f.imports[from] {
				names = append(names, n)
			}
			sort.Strings(names)
			fmt.Fprintf(&b, "import type { %s } from '%s'\n", strings.Join(names, ", "), from)
		}
		froms = froms[:0]
		for from := range reexports {
			froms = append(froms, from)
		}
		sort.Strings(froms)
		for _, from := range froms {
			names := reexports[from]
			sort.Strings(names)
			fmt.Fprintf(&b, "export type { %s } from '%s'\n", strings.Join(names, ", "), from)
		}
		b.WriteString("\n")
		b.WriteString(body.String())
		out[f.module+".generated.ts"] = b.String()
	}
	return out
}

// marshalsItself reports whether n writes its own JSON (MarshalJSON or MarshalText).
func marshalsItself(n *types.Named) bool {
	ms := types.NewMethodSet(types.NewPointer(n))
	for _, m := range []string{"MarshalJSON", "MarshalText"} {
		if ms.Lookup(n.Obj().Pkg(), m) != nil {
			return true
		}
	}
	return false
}
