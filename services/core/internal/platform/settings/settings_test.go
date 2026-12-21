package settings

import (
	"context"
	"reflect"
	"testing"

	"github.com/patihash/owletly/core/internal/platform/apperr"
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
