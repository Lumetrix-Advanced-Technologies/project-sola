package settings

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
)

var schema = map[string]any{
	"type": "object", "additionalProperties": false,
	"properties": map[string]any{
		"vat_bp":  map[string]any{"type": "integer", "minimum": 0, "maximum": 10000},
		"courier": map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}, "cod": map[string]any{"type": "boolean"}}},
		"enabled": map[string]any{"type": "boolean"},
	},
}

func TestDeepMerge(t *testing.T) {
	base := map[string]any{"vat_bp": 1500, "courier": map[string]any{"name": "steadfast", "cod": true}, "enabled": true}
	over := map[string]any{"courier": map[string]any{"name": "pathao"}, "enabled": false}
	got := DeepMerge(base, over)
	want := map[string]any{"vat_bp": 1500, "courier": map[string]any{"name": "pathao", "cod": true}, "enabled": false}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
	if base["courier"].(map[string]any)["name"] != "steadfast" {
		t.Fatal("DeepMerge mutated its input")
	}
	if !reflect.DeepEqual(DeepMerge(nil, over), over) || !reflect.DeepEqual(DeepMerge(base, nil), base) {
		t.Fatal("nil layers")
	}
}

func TestRegisterAndValidate(t *testing.T) {
	s := NewStore(nil, nil, 0)
	if err := s.Register("books", schema, map[string]any{"vat_bp": -1}); err == nil {
		t.Fatal("defaults violating the schema were accepted")
	}
	if err := s.Register("books", schema, map[string]any{"vat_bp": 1500, "enabled": true}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := s.Validate(ctx, nil, "books", map[string]any{"vat_bp": 750}); err != nil {
		t.Fatalf("valid global write rejected: %v", err)
	}
	err := s.Validate(ctx, nil, "books", map[string]any{"vat_bp": 20000, "bogus": 1})
	ae, ok := apperr.As(err)
	if !ok || ae.Code != "validation_failed" || len(ae.Fields) == 0 {
		t.Fatalf("invalid write err = %v", err)
	}
	if err := s.Validate(ctx, nil, "nope", map[string]any{}); err == nil {
		t.Fatal("unknown module accepted")
	}
	sp, ok := s.Spec("books")
	if !ok || sp.Defaults["vat_bp"] == nil {
		t.Fatal("Spec")
	}
}

// "x-global-only": true settings are refused on a workspace layer (any depth); the global layer may set them.
func TestGlobalOnlySettings(t *testing.T) {
	s := NewStore(nil, nil, 0)
	sch := map[string]any{"type": "object", "properties": map[string]any{
		"limit": map[string]any{"type": "integer", "x-global-only": true},
		"open":  map[string]any{"type": "object", "properties": map[string]any{"ip_rate": map[string]any{"type": "integer", "x-global-only": true}, "per_key": map[string]any{"type": "integer"}}},
	}}
	if err := s.Register("m", sch, map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if sp, _ := s.Spec("m"); !reflect.DeepEqual(sp.GlobalOnly, []string{"limit", "open.ip_rate"}) {
		t.Fatalf("global-only paths %v", sp.GlobalOnly)
	}
	ctx := context.Background()
	if err := s.Validate(ctx, nil, "m", map[string]any{"limit": 5, "open": map[string]any{"ip_rate": 9}}); err != nil {
		t.Fatalf("global layer refused: %v", err)
	}
	tid := uuid.New()
	err := s.Validate(ctx, &tid, "m", map[string]any{"open": map[string]any{"ip_rate": 9, "per_key": 3}})
	ae, ok := apperr.As(err)
	if !ok || len(ae.Fields) != 1 || ae.Fields[0].Field != "open.ip_rate" || ae.Fields[0].Code != "global_only" {
		t.Fatalf("workspace value accepted: %v", err)
	}
	if v, ok := valueAt(map[string]any{"a": map[string]any{"b": nil}}, "a.b"); !ok || v != nil {
		t.Fatal("valueAt")
	}
	// a null clears a workspace value stored before the path became platform-wide: it is dropped, never stored (a
	// stored null would also hide the platform-wide value from the workspace's effective settings)
	layer := map[string]any{"limit": nil, "open": map[string]any{"ip_rate": nil, "per_key": 3}}
	dropGlobalOnlyNulls(layer, []string{"limit", "open.ip_rate"})
	if !reflect.DeepEqual(layer, map[string]any{"open": map[string]any{"per_key": 3}}) {
		t.Fatalf("nulls of platform-wide paths kept: %v", layer)
	}
}

// "x-check" (2026-12-05): a registered Check runs on the values a write sets or changes at its scope — not on a value
// already stored there, nor on defaults or another layer — so a value that becomes invalid later (a Meta version
// Meta retires) never blocks an unrelated edit; ops health reports it instead.
func TestXCheckRunsOnChangedValuesOnly(t *testing.T) {
	clk := clock.NewFixed(time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC))
	s := NewStore(nil, clk, time.Hour)
	var seenNow time.Time
	RegisterCheck("test:no_old", func(v any, now time.Time) string {
		seenNow = now
		if str, _ := v.(string); str == "old" {
			return "old is retired"
		}
		return ""
	})
	sch := map[string]any{"type": "object", "properties": map[string]any{
		"ver":    map[string]any{"type": "string", "x-check": "test:no_old"},
		"nested": map[string]any{"type": "object", "properties": map[string]any{"ver": map[string]any{"type": "string", "x-check": "test:no_old"}}},
		"other":  map[string]any{"type": "integer"},
		"broken": map[string]any{"type": "string", "x-check": "test:not_registered"},
	}}
	if err := s.Register("xc", sch, map[string]any{"ver": "old"}); err != nil { // a default is never checked
		t.Fatal(err)
	}
	if sp, _ := s.Spec("xc"); !reflect.DeepEqual(sp.checks, map[string]string{"ver": "test:no_old", "nested.ver": "test:no_old", "broken": "test:not_registered"}) {
		t.Fatalf("checks %v", sp.checks)
	}
	ctx := context.Background()
	tid := uuid.New()
	// the stored layers (served from the cache: no database in a unit test)
	s.cache[cacheKey{"xc", uuid.Nil}] = cacheEntry{layer: map[string]any{"ver": "old"}, exp: clk.Now().Add(time.Hour)}
	s.cache[cacheKey{"xc", tid}] = cacheEntry{layer: map[string]any{"nested": map[string]any{"ver": "old"}}, exp: clk.Now().Add(time.Hour)}

	// unchanged at its scope: an unrelated edit goes through
	if err := s.Validate(ctx, nil, "xc", map[string]any{"ver": "old", "other": 3}); err != nil {
		t.Fatalf("an unchanged stored value blocked an edit: %v", err)
	}
	if err := s.Validate(ctx, &tid, "xc", map[string]any{"nested": map[string]any{"ver": "old"}, "other": 1}); err != nil {
		t.Fatalf("an unchanged workspace value blocked an edit: %v", err)
	}
	// set or changed: checked, with the store's clock
	err := s.Validate(ctx, &tid, "xc", map[string]any{"ver": "old"})
	ae, ok := apperr.As(err)
	if !ok || len(ae.Fields) != 1 || ae.Fields[0].Field != "ver" || ae.Fields[0].Message != "old is retired" || !seenNow.Equal(clk.Now()) {
		t.Fatalf("a newly set value was not checked: %v", err)
	}
	if err := s.Validate(ctx, nil, "xc", map[string]any{"nested": map[string]any{"ver": "old"}}); err == nil {
		t.Fatal("a nested value set on another layer was not checked")
	}
	if err := s.Validate(ctx, nil, "xc", map[string]any{"ver": "new"}); err != nil {
		t.Fatalf("a valid change refused: %v", err)
	}
	// null (clearing) is never checked; a check that is not registered refuses rather than accepting blindly
	if err := s.Validate(ctx, nil, "xc", map[string]any{"ver": nil}); err != nil {
		t.Fatalf("clearing refused: %v", err)
	}
	err = s.Validate(ctx, nil, "xc", map[string]any{"broken": "x"})
	if ae, ok := apperr.As(err); !ok || ae.Fields[0].Code != "check_unavailable" {
		t.Fatalf("unregistered check: %v", err)
	}
}
