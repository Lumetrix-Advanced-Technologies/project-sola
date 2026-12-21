package httpx

import (
	"bytes"
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// BUG-1040: a value whose type decodes itself (uuid.UUID, time.Time, qty.Qty, an Opt[T] wrapper…) and refuses it
// comes back from encoding/json as that type's own error, with no field: an empty warehouse_id answered
// 400 invalid_json "invalid UUID length: 0". valueErrors walks dst's type alongside the body, decodes each such value
// on its own, and names the fields that fail, as module validators do (lines[0].warehouse_id).
//
// The walk reads the body front to back, once, without copying it: only a value whose type decodes itself is decoded
// again, on its own. (Re-parsing and copying every nested value at every level cost O(size × depth): one 1 MiB body
// nested thousands of levels deep into a type that contains itself, such as stock.ProductInput's variants, took
// seconds and gigabytes.) Fields are named at most maxWalkDepth containers deep; deeper values are skipped, and when
// nothing is named decodeErr answers for the body as a whole.
//
// A body cut short is not a refused value, whatever came before the cut: decodeErr answers it invalid_json before any
// walk (endsEarly), and a walk that cannot read the value to its end names nothing.

const (
	maxValueErrors = 20 // the field errors one answer lists
	maxWalkDepth   = 32 // the containers (objects, arrays) the walk descends into
	maxKeyShown    = 64 // the bytes of a map key a path or message shows
)

var (
	jsonUnmarshalerType = reflect.TypeFor[json.Unmarshaler]()
	textUnmarshalerType = reflect.TypeFor[encoding.TextUnmarshaler]()
	uuidType            = reflect.TypeFor[uuid.UUID]()
	timeType            = reflect.TypeFor[time.Time]()
)

// valueRole is where a value sits, which decides what an empty id means.
type valueRole int

const (
	roleField    valueRole = iota // a struct field: an id typed uuid.UUID is required there (optional ids are pointers)
	roleOptional                  // behind a pointer, inside a wrapper type or tagged omitempty: leaving it out says "none"
	roleElement                   // an element of an array or a value of a map
)

// valueErrors lists the values of body that their own type refuses when dst is decoded, by JSON path, in the order
// sent. Only body's first JSON value is read, as Decode reads it. A body that ends (or breaks) before that value does
// names nothing: it is an incomplete body, not a refused value.
func valueErrors(body []byte, dst any) []apperr.FieldError {
	t := reflect.TypeOf(dst)
	if t == nil || len(body) == 0 {
		return nil
	}
	w := valueWalk{b: body}
	w.walk(t, roleField, 0)
	if w.broken {
		return nil
	}
	return w.out
}

// endsEarly reports whether body ends before its first JSON value does (an empty body: nothing came).
func endsEarly(body []byte) bool {
	w := valueWalk{b: body}
	return !w.skip()
}

type valueWalk struct {
	b      []byte
	i      int       // read offset in b
	path   []pathSeg // where the value at i sits
	out    []apperr.FieldError
	done   bool // stop reading: enough errors, or broken
	broken bool // b is not JSON where the walk looked: cut short or garbled
	fields map[reflect.Type][]jsonField
}

// pathSeg is one step of a JSON path: a struct field's name, a map key (as sent, unquoted only when an error names
// it) or an array index.
type pathSeg struct {
	name string
	key  []byte
	idx  int
}

// walk reads the value at w.i as a t, depth containers deep, and records it when its type refuses it. It leaves w.i
// after the value, or sets w.done.
func (w *valueWalk) walk(t reflect.Type, role valueRole, depth int) {
	w.space()
	if w.i >= len(w.b) {
		w.fail()
		return
	}
	start, c := w.i, w.b[w.i]
	if c == 'n' { // null: nothing to refuse
		w.skip()
		return
	}
	for t.Kind() == reflect.Pointer {
		if t = t.Elem(); role == roleField {
			role = roleOptional
		}
	}
	if (c == '{' || c == '[') && depth >= maxWalkDepth { // too deep to name: skipped
		w.skip()
		return
	}
	kind := t.Kind()
	switch {
	case decodesItself(t):
		if !w.skip() {
			return
		}
		end := w.i
		raw := w.b[start:end]
		err := json.Unmarshal(raw, reflect.New(t).Interface())
		var te *json.UnmarshalTypeError
		var se *json.SyntaxError
		if err == nil || errors.As(err, &te) || errors.As(err, &se) { // a wrong JSON type is reported by encoding/json itself
			return
		}
		if kind == reflect.Struct && c == '{' { // a struct with its own decoder: its fields may say more
			n := len(w.out)
			w.i = start
			w.object(t, depth)
			w.i = end
			if len(w.out) > n || w.done {
				return
			}
		}
		if len(w.path) > 0 { // the body as a whole: decodeErr's answer stays the body-level one
			w.add(valueError(t, raw, w.pathString(), role, err))
		}
	case kind == reflect.Struct && c == '{':
		w.object(t, depth)
	case (kind == reflect.Slice || kind == reflect.Array) && t.Elem().Kind() != reflect.Uint8 && c == '[': // not bytes
		w.array(t, depth)
	case kind == reflect.Map && c == '{':
		w.mapping(t, depth)
	default: // nothing that decodes itself, or a JSON type encoding/json reports itself
		w.skip()
	}
}

// object reads the object at w.i as struct type t, walking the members that are its fields. Like encoding/json, a
// member matches its field's name exactly or else ignoring case, and a repeated member is read each time.
func (w *valueWalk) object(t reflect.Type, depth int) {
	fs := w.fieldsOf(t)
	w.members(func(key []byte) {
		f := matchField(fs, unquote(key))
		if f == nil {
			w.skip()
			return
		}
		role := roleField
		if f.optional {
			role = roleOptional
		}
		w.path = append(w.path, pathSeg{name: f.name})
		w.walk(f.typ, role, depth+1)
		w.path = w.path[:len(w.path)-1]
	})
}

// array reads the array at w.i as slice or array type t, walking its elements (an array type only its first Len,
// the ones encoding/json keeps).
func (w *valueWalk) array(t reflect.Type, depth int) {
	n := -1
	if t.Kind() == reflect.Array {
		n = t.Len()
	}
	w.i++ // [
	w.space()
	if w.next(']') {
		return
	}
	for i := 0; ; i++ {
		if n >= 0 && i >= n {
			w.skip()
		} else {
			w.path = append(w.path, pathSeg{idx: i})
			w.walk(t.Elem(), roleElement, depth+1)
			w.path = w.path[:len(w.path)-1]
		}
		if w.done {
			return
		}
		w.space()
		if w.next(']') {
			return
		}
		if !w.next(',') {
			w.fail()
			return
		}
	}
}

// mapping reads the object at w.i as map type t: a key its type refuses is named by the map's path, and the values
// are walked.
func (w *valueWalk) mapping(t reflect.Type, depth int) {
	kt := t.Key()
	textKey := reflect.PointerTo(kt).Implements(textUnmarshalerType)
	w.members(func(key []byte) {
		if textKey {
			k := unquote(key)
			if err := reflect.New(kt).Interface().(encoding.TextUnmarshaler).UnmarshalText(k); err != nil {
				w.add(keyError(kt, string(k), w.pathString(), err))
				if !w.done {
					w.skip()
				}
				return
			}
		}
		w.path = append(w.path, pathSeg{key: key})
		w.walk(t.Elem(), roleElement, depth+1)
		w.path = w.path[:len(w.path)-1]
	})
}

// members reads the object at w.i, calling member with each member's name (quoted, as sent) and w.i at its value;
// member reads the value.
func (w *valueWalk) members(member func(key []byte)) {
	w.i++ // {
	w.space()
	if w.next('}') {
		return
	}
	for {
		start := w.i
		if !w.str() {
			w.fail()
			return
		}
		key := w.b[start:w.i]
		w.space()
		if !w.next(':') {
			w.fail()
			return
		}
		member(key)
		if w.done {
			return
		}
		w.space()
		if w.next('}') {
			return
		}
		if !w.next(',') {
			w.fail()
			return
		}
		w.space()
	}
}

// skip reads past the value at w.i without walking it, at any depth (no recursion).
func (w *valueWalk) skip() bool {
	open := 0
	for {
		w.space()
		if w.i >= len(w.b) {
			return w.fail()
		}
		switch w.b[w.i] {
		case '"':
			if !w.str() {
				return w.fail()
			}
		case '{', '[':
			open++
			w.i++
			continue
		case '}', ']':
			if open == 0 {
				return w.fail()
			}
			open--
			w.i++
		case ',', ':':
			if open == 0 {
				return w.fail()
			}
			w.i++
			continue
		default: // a number or a literal
			for w.i < len(w.b) && !strings.ContainsRune(" \t\r\n,:{}[]\"", rune(w.b[w.i])) {
				w.i++
			}
		}
		if open == 0 {
			return true
		}
	}
}

// str reads past the string at w.i.
func (w *valueWalk) str() bool {
	if w.i >= len(w.b) || w.b[w.i] != '"' {
		return false
	}
	for i := w.i + 1; i < len(w.b); i++ {
		switch w.b[i] {
		case '\\':
			i++
		case '"':
			w.i = i + 1
			return true
		}
	}
	return false
}

func (w *valueWalk) space() {
	for w.i < len(w.b) && (w.b[w.i] == ' ' || w.b[w.i] == '\t' || w.b[w.i] == '\n' || w.b[w.i] == '\r') {
		w.i++
	}
}

// next reads c when it is at w.i.
func (w *valueWalk) next(c byte) bool {
	if w.i < len(w.b) && w.b[w.i] == c {
		w.i++
		return true
	}
	return false
}

func (w *valueWalk) fail() bool {
	w.done, w.broken = true, true
	return false
}

func (w *valueWalk) add(fe apperr.FieldError) {
	w.out = append(w.out, fe)
	if len(w.out) >= maxValueErrors {
		w.done = true
	}
}

// pathString writes w.path as module validators do: lines[0].warehouse_id, or $ for the body itself.
func (w *valueWalk) pathString() string {
	var b strings.Builder
	for _, s := range w.path {
		switch {
		case s.key != nil:
			if b.Len() > 0 {
				b.WriteByte('.')
			}
			b.WriteString(shownKey(string(unquote(s.key))))
		case s.name != "":
			if b.Len() > 0 {
				b.WriteByte('.')
			}
			b.WriteString(s.name)
		default:
			b.WriteString("[" + strconv.Itoa(s.idx) + "]")
		}
	}
	if b.Len() == 0 {
		return "$"
	}
	return b.String()
}

func (w *valueWalk) fieldsOf(t reflect.Type) []jsonField {
	fs, ok := w.fields[t]
	if !ok {
		if w.fields == nil {
			w.fields = map[reflect.Type][]jsonField{}
		}
		fs = jsonFields(t, 0)
		w.fields[t] = fs
	}
	return fs
}

// unquote is the text of the JSON string q (q itself when it holds no escape).
func unquote(q []byte) []byte {
	if len(q) < 2 {
		return nil
	}
	if bytes.IndexByte(q, '\\') < 0 {
		return q[1 : len(q)-1]
	}
	var s string
	if json.Unmarshal(q, &s) != nil {
		return q[1 : len(q)-1]
	}
	return []byte(s)
}

// matchField finds the field the member name decodes into: the one named so, or else the first named so ignoring case.
func matchField(fs []jsonField, name []byte) *jsonField {
	fold := -1
	for i := range fs {
		if string(name) == fs[i].name {
			return &fs[i]
		}
		if fold < 0 && strings.EqualFold(string(name), fs[i].name) {
			fold = i
		}
	}
	if fold < 0 {
		return nil
	}
	return &fs[fold]
}

type jsonField struct {
	name     string
	typ      reflect.Type
	optional bool // tagged omitempty / omitzero: the struct says the field may be left out
}

// jsonFields lists the JSON members of struct type t as encoding/json sees them: exported fields by their tag name,
// and the fields of untagged embedded structs promoted (a field of the outer struct wins over a promoted one).
func jsonFields(t reflect.Type, depth int) []jsonField {
	var out, promoted []jsonField
	for i := range t.NumField() {
		f := t.Field(i)
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		if f.Anonymous && name == "" {
			et := f.Type
			if et.Kind() == reflect.Pointer {
				et = et.Elem()
			}
			if et.Kind() == reflect.Struct {
				if depth < 8 {
					promoted = append(promoted, jsonFields(et, depth+1)...)
				}
				continue
			}
		}
		if !f.IsExported() {
			continue
		}
		if name == "" {
			name = f.Name
		}
		optional := false
		for o := range strings.SplitSeq(opts, ",") {
			optional = optional || o == "omitempty" || o == "omitzero"
		}
		out = append(out, jsonField{name: name, typ: f.Type, optional: optional})
	}
	for _, p := range promoted {
		dup := false
		for _, f := range out {
			dup = dup || f.name == p.name
		}
		if !dup {
			out = append(out, p)
		}
	}
	return out
}

// decodesItself reports whether encoding/json hands values of t to t's own decoder.
func decodesItself(t reflect.Type) bool {
	if t.Kind() == reflect.Interface {
		return false
	}
	p := reflect.PointerTo(t)
	return t.Implements(jsonUnmarshalerType) || p.Implements(jsonUnmarshalerType) ||
		t.Implements(textUnmarshalerType) || p.Implements(textUnmarshalerType)
}

// valueError says what is wrong with the value raw at path, refused by its type t with err.
func valueError(t reflect.Type, raw []byte, path string, role valueRole, err error) apperr.FieldError {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		// an id: the error is google/uuid's for this very string (also inside a wrapper such as Opt[uuid.UUID])
		if _, perr := uuid.Parse(s); perr != nil && perr.Error() == err.Error() {
			switch {
			case s == "" && t == uuidType && role == roleField:
				return apperr.Field(path, "required", "is required")
			case s == "" && role != roleElement:
				return apperr.Field(path, "invalid_id", "is empty: send an id (a UUID), or leave the field out when there is none")
			default:
				return apperr.Field(path, "invalid_id", "is not a valid id (a UUID)")
			}
		}
		if t == timeType {
			return apperr.Field(path, "invalid_time", "RFC 3339, e.g. 2026-11-21T09:30:00+06:00")
		}
	}
	return apperr.Field(path, "invalid", err.Error())
}

// keyError says what is wrong with the map key k under the map at path.
func keyError(kt reflect.Type, k, path string, err error) apperr.FieldError {
	if kt == uuidType {
		return apperr.Field(path, "invalid_id", fmt.Sprintf("key %s is not a valid id (a UUID)", strconv.Quote(shownKey(k))))
	}
	return apperr.Field(path, "invalid", fmt.Sprintf("key %s: %v", strconv.Quote(shownKey(k)), err))
}

// shownKey cuts a map key, which the body may make any length, to maxKeyShown bytes for a path or a message.
func shownKey(k string) string {
	if len(k) <= maxKeyShown {
		return k
	}
	n := maxKeyShown
	for n > 0 && !utf8.RuneStart(k[n]) {
		n--
	}
	return k[:n] + "…"
}

// indexPath writes the array indexes of an encoding/json field path ("lines.0.qty") the way module validators do
// ("lines[0].qty").
func indexPath(field string) string {
	if !strings.ContainsAny(field, "0123456789") {
		return field
	}
	var b strings.Builder
	for i, seg := range strings.Split(field, ".") {
		switch _, err := strconv.Atoi(seg); {
		case err == nil && i > 0:
			b.WriteString("[" + seg + "]")
		case i > 0:
			b.WriteString("." + seg)
		default:
			b.WriteString(seg)
		}
	}
	return b.String()
}
