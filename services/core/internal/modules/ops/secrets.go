package ops

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Secret settings (contract §8: "credentials are never logged; ops shows them
// masked"). A settings property is SECRET when its JSON Schema says
// "writeOnly": true, "format": "password", "x-secret": true or
// "x-sensitive": true — the convention every module uses (closer, live, pulse,
// shield). Ops never returns, audits or publishes a secret value:
//
//   - reads replace each non-empty secret with a placeholder that starts with
//     MaskRune ("••••••••" or "••••••••1234");
//   - writes that send a placeholder back keep the stored value of the layer
//     being written (or drop the key so the lower layer shows through), so a
//     console form can round-trip the masked document without wiping secrets.

// MaskRune starts every masked placeholder.
const MaskRune = '•'

// maskDots is the fixed-length prefix of a placeholder (length never leaks).
const maskDots = "••••••••"

// minRevealLen is the shortest secret whose tail may be revealed.
const minRevealLen = 12

// anyKey matches any object key (additionalProperties / patternProperties)
// and anyIndex any array element in a secret path.
const (
	anyKey   = "*"
	anyIndex = "[]"
)

// secretPath is a schema path to a secret leaf, e.g. [credentials steadfast api_key]
// or [credentials * token].
type secretPath []string

func (p secretPath) String() string { return strings.Join(p, ".") }

// isSecretSchema reports whether one schema node marks a secret.
func isSecretSchema(node map[string]any) bool {
	if b, _ := node["writeOnly"].(bool); b {
		return true
	}
	if f, _ := node["format"].(string); f == "password" {
		return true
	}
	if b, _ := node["x-secret"].(bool); b {
		return true
	}
	if b, _ := node["x-sensitive"].(bool); b {
		return true
	}
	return false
}

// secretPaths walks a JSON Schema and returns every secret path (sorted, unique).
func secretPaths(schema map[string]any) []secretPath {
	seen := map[string]bool{}
	var out []secretPath
	var walk func(node map[string]any, path []string, depth int)
	walk = func(node map[string]any, path []string, depth int) {
		if node == nil || depth > 32 {
			return
		}
		if isSecretSchema(node) && len(path) > 0 {
			p := append(secretPath(nil), path...)
			if !seen[p.String()] {
				seen[p.String()] = true
				out = append(out, p)
			}
			return
		}
		if props, ok := node["properties"].(map[string]any); ok {
			for k, v := range props {
				if child, ok := v.(map[string]any); ok {
					walk(child, append(append([]string(nil), path...), k), depth+1)
				}
			}
		}
		if ap, ok := node["additionalProperties"].(map[string]any); ok {
			walk(ap, append(append([]string(nil), path...), anyKey), depth+1)
		}
		if pp, ok := node["patternProperties"].(map[string]any); ok {
			for _, v := range pp {
				if child, ok := v.(map[string]any); ok {
					walk(child, append(append([]string(nil), path...), anyKey), depth+1)
				}
			}
		}
		if items, ok := node["items"].(map[string]any); ok {
			walk(items, append(append([]string(nil), path...), anyIndex), depth+1)
		}
		for _, kw := range []string{"allOf", "anyOf", "oneOf"} {
			if list, ok := node[kw].([]any); ok {
				for _, v := range list {
					if child, ok := v.(map[string]any); ok {
						walk(child, path, depth+1)
					}
				}
			}
		}
		for _, kw := range []string{"then", "else"} {
			if child, ok := node[kw].(map[string]any); ok {
				walk(child, path, depth+1)
			}
		}
	}
	walk(schema, nil, 0)
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out
}

// maskValue renders one secret value as a placeholder. Empty strings stay
// empty (the console shows "not set"); nil stays nil.
func maskValue(v any, visible int) any {
	switch s := v.(type) {
	case nil:
		return nil
	case string:
		if s == "" {
			return ""
		}
		if strings.HasPrefix(s, string(MaskRune)) {
			return s // already a placeholder
		}
		if visible > 0 && utf8.RuneCountInString(s) >= minRevealLen {
			r := []rune(s)
			if visible > 4 {
				visible = 4
			}
			return maskDots + string(r[len(r)-visible:])
		}
		return maskDots
	default:
		// a secret object/number/bool: never echo its shape
		return maskDots
	}
}

// isPlaceholder reports whether v is a masked placeholder sent back by a client.
func isPlaceholder(v any) bool {
	s, ok := v.(string)
	return ok && strings.HasPrefix(s, string(MaskRune))
}

// noRevealRe matches secret names whose value is a human-chosen password,
// PIN or private key: those never reveal a tail (a 4-character tail is a
// third of a 12-character merchant password). Tokens and API keys still do,
// so operators can tell which key is configured.
var noRevealRe = regexp.MustCompile(`(?i)(password|passwd|passphrase|passcode|pin$|otp|private_?key|pem$)`)

// revealFor is the number of tail characters a secret named by names may show.
func revealFor(visible int, names ...string) int {
	for _, n := range names {
		if n != anyKey && n != anyIndex && noRevealRe.MatchString(n) {
			return 0
		}
	}
	return visible
}

// leafName is the last named segment of a secret path ("" if none).
func leafName(p secretPath) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] != anyKey && p[i] != anyIndex {
			return p[i]
		}
	}
	return ""
}

// maskDoc returns a deep copy of doc with every secret leaf masked.
func maskDoc(doc map[string]any, paths []secretPath, visible int) map[string]any {
	if doc == nil {
		return nil
	}
	out, _ := deepCopy(doc).(map[string]any)
	for _, p := range paths {
		leaf := leafName(p)
		applyAt(out, p, func(parent map[string]any, key string) {
			parent[key] = maskValue(parent[key], revealFor(visible, key, leaf))
		}, func(arr []any, i int) {
			arr[i] = maskValue(arr[i], revealFor(visible, leaf))
		})
	}
	return out
}

// restorePlaceholders replaces placeholders in incoming (a document about to
// be written to one settings layer) with the values stored in that layer.
// A placeholder for a secret the layer does not hold is removed, so the lower
// layer (global / defaults) keeps applying. incoming is modified in place and
// returned. Array elements are restored by index.
func restorePlaceholders(incoming, stored map[string]any, paths []secretPath) map[string]any {
	if incoming == nil {
		return nil
	}
	for _, p := range paths {
		restoreAt(incoming, stored, p)
	}
	return incoming
}

func restoreAt(in, stored map[string]any, p secretPath) {
	if len(p) == 0 || in == nil {
		return
	}
	head, rest := p[0], p[1:]
	keys := []string{head}
	if head == anyKey {
		keys = keys[:0]
		for k := range in {
			keys = append(keys, k)
		}
	}
	for _, k := range keys {
		v, ok := in[k]
		if !ok {
			continue
		}
		var sv any
		var sok bool
		if stored != nil {
			sv, sok = stored[k]
		}
		if len(rest) == 0 {
			if isPlaceholder(v) {
				if sok && sv != nil {
					in[k] = deepCopy(sv)
				} else {
					delete(in, k)
				}
			}
			continue
		}
		if rest[0] == anyIndex {
			arr, ok := v.([]any)
			if !ok {
				continue
			}
			sarr, _ := sv.([]any)
			restoreArray(arr, sarr, rest[1:])
			continue
		}
		child, ok := v.(map[string]any)
		if !ok {
			continue
		}
		schild, _ := sv.(map[string]any)
		restoreAt(child, schild, rest)
	}
}

func restoreArray(arr, stored []any, rest secretPath) {
	for i := range arr {
		var sv any
		if i < len(stored) {
			sv = stored[i]
		}
		if len(rest) == 0 {
			if isPlaceholder(arr[i]) {
				arr[i] = deepCopy(sv) // nil when the layer had nothing at this index
			}
			continue
		}
		child, ok := arr[i].(map[string]any)
		if !ok {
			continue
		}
		schild, _ := sv.(map[string]any)
		restoreAt(child, schild, rest)
	}
}

// applyAt calls onKey/onIndex for every concrete location matching p in doc.
func applyAt(doc map[string]any, p secretPath, onKey func(parent map[string]any, key string), onIndex func(arr []any, i int)) {
	if len(p) == 0 || doc == nil {
		return
	}
	head, rest := p[0], p[1:]
	keys := []string{head}
	if head == anyKey {
		keys = keys[:0]
		for k := range doc {
			keys = append(keys, k)
		}
	}
	for _, k := range keys {
		v, ok := doc[k]
		if !ok {
			continue
		}
		if len(rest) == 0 {
			onKey(doc, k)
			continue
		}
		if rest[0] == anyIndex {
			arr, ok := v.([]any)
			if !ok {
				continue
			}
			for i := range arr {
				if len(rest) == 1 {
					onIndex(arr, i)
				} else if child, ok := arr[i].(map[string]any); ok {
					applyAt(child, rest[1:], onKey, onIndex)
				}
			}
			continue
		}
		if child, ok := v.(map[string]any); ok {
			applyAt(child, rest, onKey, onIndex)
		}
	}
}

// SecretField describes one concrete secret location in a document.
type SecretField struct {
	Path       string `json:"path"`
	Configured bool   `json:"configured"`
}

// secretFields lists the concrete secret locations of doc (for the console:
// which credentials are set), sorted by path. Schema paths with no value in
// doc are listed (configured=false) when they are concrete.
func secretFields(doc map[string]any, paths []secretPath) []SecretField {
	seen := map[string]bool{}
	var out []SecretField
	var walk func(node any, prefix []string, p secretPath)
	walk = func(node any, prefix []string, p secretPath) {
		if len(p) == 0 {
			key := strings.Join(prefix, ".")
			if !seen[key] {
				seen[key] = true
				out = append(out, SecretField{Path: key, Configured: configured(node)})
			}
			return
		}
		head, rest := p[0], p[1:]
		switch head {
		case anyIndex:
			arr, _ := node.([]any)
			for i, v := range arr {
				walk(v, append(append([]string(nil), prefix...), strconv.Itoa(i)), rest)
			}
		case anyKey:
			m, _ := node.(map[string]any)
			for k, v := range m {
				walk(v, append(append([]string(nil), prefix...), k), rest)
			}
		default:
			m, _ := node.(map[string]any)
			var v any
			if m != nil {
				v = m[head]
			}
			walk(v, append(append([]string(nil), prefix...), head), rest)
		}
	}
	for _, p := range paths {
		walk(doc, nil, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func configured(v any) bool {
	switch s := v.(type) {
	case nil:
		return false
	case string:
		return s != ""
	case map[string]any:
		return len(s) > 0
	case []any:
		return len(s) > 0
	}
	return true
}

// deepCopy copies JSON-shaped values (maps, slices, scalars).
func deepCopy(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			out[k] = deepCopy(x)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = deepCopy(x)
		}
		return out
	default:
		return v
	}
}

// changedKeys returns the dotted leaf paths whose values differ between a and
// b (objects are compared recursively, arrays and scalars as values). Used for
// ops.setting.updated, which carries key names but never values (D-063).
func changedKeys(a, b map[string]any) []string {
	set := map[string]bool{}
	var diff func(prefix string, x, y any)
	diff = func(prefix string, x, y any) {
		xm, xok := x.(map[string]any)
		ym, yok := y.(map[string]any)
		if xok && yok {
			for k, xv := range xm {
				diff(join(prefix, k), xv, ym[k])
			}
			for k, yv := range ym {
				if _, ok := xm[k]; !ok {
					diff(join(prefix, k), nil, yv)
				}
			}
			return
		}
		if !jsonEqual(x, y) {
			if prefix == "" {
				prefix = "$"
			}
			set[prefix] = true
		}
	}
	diff("", a, b)
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func join(prefix, k string) string {
	if prefix == "" {
		return k
	}
	return prefix + "." + k
}

// jsonEqual compares JSON-shaped values; numbers compare numerically across
// int/float representations.
func jsonEqual(x, y any) bool {
	if xf, ok := num(x); ok {
		yf, ok := num(y)
		return ok && xf == yf
	}
	switch xt := x.(type) {
	case nil:
		return y == nil
	case string:
		ys, ok := y.(string)
		return ok && xt == ys
	case bool:
		yb, ok := y.(bool)
		return ok && xt == yb
	case []any:
		ya, ok := y.([]any)
		if !ok || len(xt) != len(ya) {
			return false
		}
		for i := range xt {
			if !jsonEqual(xt[i], ya[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		ym, ok := y.(map[string]any)
		if !ok || len(xt) != len(ym) {
			return false
		}
		for k, v := range xt {
			yv, ok := ym[k]
			if !ok || !jsonEqual(v, yv) {
				return false
			}
		}
		return true
	}
	return false
}

func num(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	}
	return 0, false
}
