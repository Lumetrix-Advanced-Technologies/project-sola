package ops

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

var secretSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"plain":   map[string]any{"type": "string"},
		"api_key": map[string]any{"type": "string", "writeOnly": true},
		"pw":      map[string]any{"type": "string", "format": "password"},
		"credentials": map[string]any{"type": "object", "properties": map[string]any{
			"steadfast": map[string]any{"type": "object", "properties": map[string]any{
				"secret_key": map[string]any{"type": "string", "writeOnly": true},
				"base_url":   map[string]any{"type": "string"},
			}},
		}},
		"tokens": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string", "x-secret": true}},
		"hooks":  map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{"secret": map[string]any{"type": "string", "x-sensitive": true}}}},
		"either": map[string]any{"anyOf": []any{map[string]any{"type": "string", "writeOnly": true}, map[string]any{"type": "null"}}},
	},
}

func TestSecretPaths(t *testing.T) {
	got := pathStrings(secretPaths(secretSchema))
	want := []string{"api_key", "credentials.steadfast.secret_key", "either", "hooks.[].secret", "pw", "tokens.*"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("paths = %v, want %v", got, want)
	}
	if p := secretPaths(map[string]any{"type": "object"}); len(p) != 0 {
		t.Fatalf("no secrets expected, got %v", p)
	}
}

func TestMaskValue(t *testing.T) {
	cases := []struct {
		name string
		in   any
		vis  int
		want any
	}{
		{"nil", nil, 4, nil},
		{"empty stays empty", "", 4, ""},
		{"short never reveals", "abc123", 4, maskDots},
		{"long reveals tail", "sk_live_0123456789", 4, maskDots + "6789"},
		{"visible 0", "sk_live_0123456789", 0, maskDots},
		{"visible capped at 4", "sk_live_0123456789", 9, maskDots + "6789"},
		{"placeholder passthrough", maskDots + "6789", 4, maskDots + "6789"},
		{"number hidden", 42.0, 4, maskDots},
		{"object hidden", map[string]any{"a": "b"}, 4, maskDots},
		{"unicode tail", "পাসওয়ার্ড-গোপন-১২৩৪", 2, maskDots + "৩৪"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := maskValue(c.in, c.vis); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("maskValue(%v) = %v, want %v", c.in, got, c.want)
			}
		})
	}
}

func sampleDoc() map[string]any {
	return map[string]any{
		"plain":       "visible",
		"api_key":     "AKIA-SECRET-VALUE-9999",
		"pw":          "hunter2",
		"credentials": map[string]any{"steadfast": map[string]any{"secret_key": "sf-secret-abcdefgh", "base_url": "https://x"}},
		"tokens":      map[string]any{"a": "tok-aaaaaaaaaaaaaaaa", "b": ""},
		"hooks":       []any{map[string]any{"secret": "h1-secret-xyz123456"}, map[string]any{"secret": "h2"}},
		"either":      "either-secret-0000",
	}
}

func TestMaskDocHidesEverySecret(t *testing.T) {
	doc := sampleDoc()
	masked := maskDoc(doc, secretPaths(secretSchema), 4)
	b, _ := json.Marshal(masked)
	for _, secret := range []string{"AKIA-SECRET-VALUE", "hunter2", "sf-secret-ab", "tok-aaaa", "h1-secret", "either-secret"} {
		if strings.Contains(string(b), secret) {
			t.Fatalf("masked doc leaks %q: %s", secret, b)
		}
	}
	if masked["plain"] != "visible" || masked["credentials"].(map[string]any)["steadfast"].(map[string]any)["base_url"] != "https://x" {
		t.Fatalf("non-secrets must stay: %s", b)
	}
	if masked["tokens"].(map[string]any)["b"] != "" {
		t.Fatalf("empty secret should stay empty: %s", b)
	}
	// input untouched
	if doc["api_key"] != "AKIA-SECRET-VALUE-9999" {
		t.Fatal("maskDoc modified its input")
	}
}

func TestRestorePlaceholdersRoundTrip(t *testing.T) {
	paths := secretPaths(secretSchema)
	stored := sampleDoc()
	// the console GETs the masked doc, edits a plain field and PUTs everything back
	edited := maskDoc(stored, paths, 4)
	edited["plain"] = "changed"
	restored := restorePlaceholders(edited, stored, paths)
	want := sampleDoc()
	want["plain"] = "changed"
	if !jsonEqual(toJSONMap(restored), toJSONMap(want)) {
		t.Fatalf("round trip lost secrets:\n got  %v\n want %v", restored, want)
	}
}

func TestRestorePlaceholdersNewAndMissing(t *testing.T) {
	paths := secretPaths(secretSchema)
	stored := map[string]any{"api_key": "old-secret-value-1234"}
	in := map[string]any{
		"api_key": "new-secret-value-5678", // a real new value replaces the stored one
		"pw":      maskDots,                // placeholder for a secret this layer never had: dropped
		"tokens":  map[string]any{"x": maskDots + "zzzz"},
	}
	out := restorePlaceholders(in, stored, paths)
	if out["api_key"] != "new-secret-value-5678" {
		t.Fatalf("new secret overwritten: %v", out)
	}
	if _, ok := out["pw"]; ok {
		t.Fatalf("placeholder without stored value must be removed: %v", out)
	}
	if _, ok := out["tokens"].(map[string]any)["x"]; ok {
		t.Fatalf("wildcard placeholder without stored value must be removed: %v", out)
	}
}

func TestSecretFields(t *testing.T) {
	got := secretFields(sampleDoc(), secretPaths(secretSchema))
	idx := map[string]bool{}
	for _, f := range got {
		idx[f.Path] = f.Configured
	}
	want := map[string]bool{"api_key": true, "pw": true, "credentials.steadfast.secret_key": true, "tokens.a": true, "tokens.b": false,
		"hooks.0.secret": true, "hooks.1.secret": true, "either": true}
	if !reflect.DeepEqual(idx, want) {
		t.Fatalf("fields = %v, want %v", idx, want)
	}
	empty := secretFields(map[string]any{}, secretPaths(secretSchema))
	for _, f := range empty {
		if f.Configured {
			t.Fatalf("nothing configured in an empty doc: %v", empty)
		}
	}
}

func TestChangedKeys(t *testing.T) {
	a := map[string]any{"x": 1.0, "n": map[string]any{"a": "1", "b": "2"}, "arr": []any{1.0, 2.0}, "gone": true}
	b := map[string]any{"x": 1, "n": map[string]any{"a": "1", "b": "3", "c": "new"}, "arr": []any{1.0, 2.0, 3.0}, "added": "y"}
	got := changedKeys(a, b)
	want := []string{"added", "arr", "gone", "n.b", "n.c"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("changed = %v, want %v", got, want)
	}
	if got := changedKeys(a, a); len(got) != 0 {
		t.Fatalf("identical docs changed %v", got)
	}
	if got := changedKeys(nil, map[string]any{"k": 1}); !reflect.DeepEqual(got, []string{"k"}) {
		t.Fatalf("nil base: %v", got)
	}
}

func TestRedactSensitive(t *testing.T) {
	in := json.RawMessage(`{"email":"a@b.example","password":"Sup3rSecret!","nested":{"api_key":"k-123"},"list":[{"token":"t"}],"empty_secret":""}`)
	out, _ := json.Marshal(redactSensitive(in, nil))
	s := string(out)
	for _, leak := range []string{"Sup3rSecret", "k-123", `"t"`} {
		if strings.Contains(s, leak) {
			t.Fatalf("redaction leaked %s: %s", leak, s)
		}
	}
	if !strings.Contains(s, "a@b.example") {
		t.Fatalf("non-secret dropped: %s", s)
	}
	res := map[string]any{"user_id": "u1", "temporary_password": "Tmp-Pass-123"}
	out, _ = json.Marshal(redactSensitive(res, nil))
	if strings.Contains(string(out), "Tmp-Pass") {
		t.Fatalf("result redaction leaked: %s", out)
	}
	// schema-marked secrets are masked even with innocent names
	sch := map[string]any{"type": "object", "properties": map[string]any{"value": map[string]any{"type": "string", "writeOnly": true}}}
	out, _ = json.Marshal(redactSensitive(json.RawMessage(`{"value":"opaque-thing-0000"}`), sch))
	if strings.Contains(string(out), "opaque-thing") {
		t.Fatalf("schema secret leaked: %s", out)
	}
}

// Token COUNTS are not credentials: the ops audit of billing.grant_tokens and billing.adjust_tokens keeps how many tokens
// were granted or removed, while every credential-like token stays masked (review 2026-12-11, S4: BUG: any key
// containing "token" was masked, so the audited grant did not record its amount).
func TestRedactKeepsTokenCountsAndMasksCredentials(t *testing.T) {
	in := json.RawMessage(`{"tokens":40000,"kind":"pilot","reason":"pilot shop","tokens_left":900,"tokens_granted":40000,"top_up_tokens":17250,
		"low_floor_tokens":1500,"access_token":"EAAsecret1","refresh_token":"rt-secret2","token":"tk-secret3","mfa_token":"mfa-secret4",
		"meta_verify_token":"vt-secret5","fb_exchange_token":"fx-secret6","bot_token":"123:secret7","accessToken":"camel-secret8","pin":1234}`)
	out, _ := json.Marshal(redactSensitive(in, nil))
	s := string(out)
	for _, kept := range []string{`"tokens":40000`, `"tokens_left":900`, `"tokens_granted":40000`, `"top_up_tokens":17250`, `"low_floor_tokens":1500`} {
		if !strings.Contains(s, kept) {
			t.Fatalf("a token count was masked (%s): %s", kept, s)
		}
	}
	for _, leak := range []string{"secret1", "secret2", "secret3", "secret4", "secret5", "secret6", "secret7", "secret8", "1234"} {
		if strings.Contains(s, leak) {
			t.Fatalf("a credential leaked (%s): %s", leak, s)
		}
	}
}

func toJSONMap(v any) map[string]any {
	b, _ := json.Marshal(v)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m
}
