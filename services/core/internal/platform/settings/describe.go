package settings

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

// Describe returns the JSON Schema and the defaults of a module's settings type T (a struct), read from its fields'
// tags, so each setting is declared once: its key (the json tag), its Go type (the schema type) and, in the tags of
// the same field, its description, its limits and its default (D-1695, compaction K3):
//
//	MaxCartLines int `json:"max_cart_lines" min:"1" max:"100" default:"30" doc:"Most distinct products on one link."`
//
// A struct is an object with additionalProperties false; a slice is an array of its element's schema; a map is an
// object whose additionalProperties is its element's schema (none for map[string]any, which takes any value); a pointer
// is its element. The tags:
//
//	doc        description
//	min, max   minimum / maximum (numbers), minLength / maxLength (strings), minItems / maxItems (slices),
//	           minProperties / maxProperties (maps)
//	xmin, xmax exclusiveMinimum / exclusiveMaximum
//	pattern, format, const
//	enum       the allowed values, comma-separated (parsed as the field's type)
//	unique     "true": uniqueItems
//	keys       a map's propertyNames pattern
//	secret     "true": writeOnly with format password (ops shows the value masked)
//	global     "true": x-global-only (only the platform-wide layer may set it)
//	check      x-check: the name of a registered Check
//	required   "true": the field is in its object's required list (in field order)
//	null       "true": the type also allows null
//	elem.<tag> any of the above for a slice's items or a map's values (elem.elem.<tag> one level further down)
//	default    the default: a string as it is, a number or boolean parsed, a slice comma-separated ("" = empty) or as
//	           JSON ("[…]"), a map as k=v pairs ("" = empty) or JSON ("{…}"); a struct field without one defaults to
//	           the object of its own fields' defaults when it has any, and with default:"" to that object even when
//	           empty
//	schema     "-": the field is not a setting
//
// What tags cannot say is an Option: a node or a default the code computes or shares with other code (Node, Merge,
// Default: a pin of an integration, a limit the code also enforces, a list of known providers, a default built in
// Go), or a part of the settings another struct declares (Include).
func Describe[T any](opts ...Option) (schema, defaults map[string]any) {
	schema, defaults = object(reflect.TypeFor[T]())
	for _, o := range opts {
		o(schema, defaults)
	}
	return schema, defaults
}

// Option changes the schema or the defaults Describe derived from the tags.
type Option func(schema, defaults map[string]any)

// Node sets the schema of the setting at path (adding the property when the type has none), for what tags cannot
// express. A path names properties with dots; "[]" after a name is its items, "{}" its map values
// ("plans[].prices{}").
func Node(path string, node map[string]any) Option {
	return func(schema, _ map[string]any) {
		_, set := nodeAt(schema, path)
		set(node)
	}
}

// Merge adds keywords to the schema of the setting at path (as for Node).
func Merge(path string, keywords map[string]any) Option {
	return func(schema, _ map[string]any) {
		n, _ := nodeAt(schema, path)
		maps.Copy(n, keywords)
	}
}

// nodeAt is the schema node at path and a function replacing it.
func nodeAt(schema map[string]any, path string) (map[string]any, func(map[string]any)) {
	cur := schema
	var set func(map[string]any)
	for _, seg := range strings.Split(path, ".") {
		name := strings.TrimRight(seg, "[]{}")
		props := cur["properties"].(map[string]any)
		set = func(n map[string]any) { props[name] = n }
		cur, _ = props[name].(map[string]any)
		for rest := seg[len(name):]; rest != ""; rest = rest[2:] {
			key := "items"
			if rest[0] == '{' {
				key = "additionalProperties"
			}
			parent := cur
			set = func(n map[string]any) { parent[key] = n }
			cur, _ = parent[key].(map[string]any)
		}
	}
	return cur, set
}

// Include adds the settings another struct X declares (a part of the module's settings another file reads) to the
// type's own.
func Include[X any]() Option {
	return func(schema, defaults map[string]any) {
		s, d := object(reflect.TypeFor[X]())
		maps.Copy(schema["properties"].(map[string]any), s["properties"].(map[string]any))
		maps.Copy(defaults, d)
	}
}

// Default sets the default of the setting at a dotted path (creating the objects on the way).
func Default(path string, value any) Option {
	return func(_, defaults map[string]any) {
		parts := strings.Split(path, ".")
		obj := defaults
		for _, p := range parts[:len(parts)-1] {
			next, ok := obj[p].(map[string]any)
			if !ok {
				next = map[string]any{}
				obj[p] = next
			}
			obj = next
		}
		obj[parts[len(parts)-1]] = value
	}
}

// DefaultsOf is T with the defaults Describe derives from its tags (a module's fallback when its settings cannot be
// read).
func DefaultsOf[T any](opts ...Option) T {
	_, defaults := Describe[T](opts...)
	var out T
	b, err := json.Marshal(defaults)
	if err == nil {
		err = json.Unmarshal(b, &out)
	}
	if err != nil {
		panic(fmt.Sprintf("settings: defaults of %T: %v", out, err))
	}
	return out
}

// Read decodes the effective settings of moduleID for a tenant (defaults ⊕ global ⊕ tenant; uuid.Nil = the global
// layer) into a T.
func Read[T any](ctx context.Context, s *Store, tenantID uuid.UUID, moduleID string) (T, error) {
	var cfg T
	if err := s.Decode(ctx, tenantID, moduleID, &cfg); err != nil {
		var zero T
		return zero, err
	}
	return cfg, nil
}

// object is the schema and the defaults of a struct type.
func object(t reflect.Type) (map[string]any, map[string]any) {
	props, defaults := map[string]any{}, map[string]any{}
	var required []any
	for i := range t.NumField() {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || name == "-" || f.Tag.Get("schema") == "-" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		props[name] = node(f.Type, f.Tag, "")
		if f.Tag.Get("required") == "true" {
			required = append(required, name)
		}
		if v, ok := defaultOf(f.Type, f.Tag); ok {
			defaults[name] = v
		}
	}
	out := map[string]any{"type": "object", "additionalProperties": false, "properties": props}
	if required != nil {
		out["required"] = required
	}
	return out, defaults
}

// node is the schema of a value of type t under the tags of prefix ("" for the field itself, "elem." for its items).
func node(t reflect.Type, tag reflect.StructTag, prefix string) map[string]any {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	get := func(k string) (string, bool) { return tag.Lookup(prefix + k) }
	var n map[string]any
	minKey, maxKey := "minimum", "maximum"
	switch t.Kind() {
	case reflect.Struct:
		n, _ = object(t)
	case reflect.Slice:
		n = map[string]any{"type": "array", "items": node(t.Elem(), tag, prefix+"elem.")}
		minKey, maxKey = "minItems", "maxItems"
	case reflect.Map:
		n = map[string]any{"type": "object"}
		if t.Elem().Kind() != reflect.Interface { // map[string]any takes any value
			n["additionalProperties"] = node(t.Elem(), tag, prefix+"elem.")
		}
		minKey, maxKey = "minProperties", "maxProperties"
		if v, ok := get("keys"); ok {
			n["propertyNames"] = map[string]any{"pattern": v}
		}
	case reflect.String:
		n = map[string]any{"type": "string"}
		minKey, maxKey = "minLength", "maxLength"
	case reflect.Bool:
		n = map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16,
		reflect.Uint32, reflect.Uint64:
		n = map[string]any{"type": "integer"}
	case reflect.Float32, reflect.Float64:
		n = map[string]any{"type": "number"}
	default:
		panic(fmt.Sprintf("settings: no schema for a %s", t))
	}
	if v, ok := get("null"); ok && v == "true" {
		n["type"] = []any{n["type"], "null"}
	}
	limitType := reflect.TypeFor[int]() // a length, a count, or an integer's bounds
	if t.Kind() == reflect.Float32 || t.Kind() == reflect.Float64 {
		limitType = t
	}
	for _, k := range []struct{ tag, key string }{{"min", minKey}, {"max", maxKey}, {"xmin", "exclusiveMinimum"},
		{"xmax", "exclusiveMaximum"}} {
		if v, ok := get(k.tag); ok {
			n[k.key] = scalar(limitType, v)
		}
	}
	for _, k := range []struct{ tag, key string }{{"doc", "description"}, {"pattern", "pattern"}, {"format", "format"},
		{"check", "x-check"}} {
		if v, ok := get(k.tag); ok {
			n[k.key] = v
		}
	}
	if v, ok := get("enum"); ok {
		var vals []any
		for _, e := range strings.Split(v, ",") {
			vals = append(vals, scalar(t, e))
		}
		n["enum"] = vals
	}
	if v, ok := get("const"); ok {
		n["const"] = scalar(t, v)
	}
	if v, _ := get("unique"); v == "true" {
		n["uniqueItems"] = true
	}
	if v, _ := get("secret"); v == "true" {
		n["writeOnly"], n["format"] = true, "password"
	}
	if v, _ := get("global"); v == "true" {
		n["x-global-only"] = true
	}
	return n
}

// defaultOf is a field's default (ok false when it has none).
func defaultOf(t reflect.Type, tag reflect.StructTag) (any, bool) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	v, ok := tag.Lookup("default")
	switch t.Kind() {
	case reflect.Struct:
		if ok && strings.HasPrefix(v, "{") {
			return jsonValue(v), true
		}
		_, d := object(t)
		return d, ok || len(d) > 0
	case reflect.Slice:
		if !ok {
			return nil, false
		}
		if strings.HasPrefix(v, "[") {
			return jsonValue(v), true
		}
		out := []any{}
		if v != "" {
			for _, e := range strings.Split(v, ",") {
				out = append(out, scalar(t.Elem(), e))
			}
		}
		return out, true
	case reflect.Map:
		if !ok {
			return nil, false
		}
		if strings.HasPrefix(v, "{") {
			return jsonValue(v), true
		}
		out := map[string]any{}
		if v != "" {
			for _, kv := range strings.Split(v, ",") {
				k, e, _ := strings.Cut(kv, "=")
				out[k] = scalar(t.Elem(), e)
			}
		}
		return out, true
	}
	if !ok {
		return nil, false
	}
	return scalar(t, v), true
}

// scalar parses a tag value as a value of type t: an integer as an int, a float as a float64, a boolean parsed,
// anything else the text itself.
func scalar(t reflect.Type, v string) any {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	var (
		out any
		err error
	)
	switch t.Kind() {
	case reflect.Bool:
		out, err = strconv.ParseBool(v)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16,
		reflect.Uint32, reflect.Uint64:
		out, err = strconv.Atoi(v) // an int, as the hand-written maps' untyped constants were
	case reflect.Float32, reflect.Float64:
		out, err = strconv.ParseFloat(v, 64)
	default:
		return v
	}
	if err != nil {
		panic(fmt.Sprintf("settings: %q is not a %s", v, t))
	}
	return out
}

// jsonValue is a default written as JSON, its integral numbers as ints (as for scalar).
func jsonValue(v string) any {
	var out any
	if err := json.Unmarshal([]byte(v), &out); err != nil {
		panic(fmt.Sprintf("settings: default %s: %v", v, err))
	}
	return ints(out)
}

func ints(v any) any {
	switch x := v.(type) {
	case float64:
		if x == float64(int(x)) {
			return int(x)
		}
	case []any:
		for i := range x {
			x[i] = ints(x[i])
		}
	case map[string]any:
		for k := range x {
			x[k] = ints(x[k])
		}
	}
	return v
}
