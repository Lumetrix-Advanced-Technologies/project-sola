// Package jsonschemax wraps santhosh-tekuri/jsonschema/v6 for Owletly's needs:
// compiling manifest schemas (settings, action inputs) from Go maps and
// turning validation failures into apperr field errors.
package jsonschemax

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// Schema is a compiled JSON Schema.
type Schema struct {
	s   *jsonschema.Schema
	raw map[string]any
}

var seq atomic.Int64

// Compile compiles a JSON Schema given as a Go value (usually map[string]any).
// Draft 2020-12 is assumed unless "$schema" says otherwise. A nil/empty schema
// accepts any object.
func Compile(name string, schema map[string]any) (*Schema, error) {
	if len(schema) == 0 {
		schema = map[string]any{"type": "object"}
	}
	doc, err := normalize(schema)
	if err != nil {
		return nil, fmt.Errorf("schema %s: %w", name, err)
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	url := fmt.Sprintf("mem://owletly/%s/%d.json", strings.ReplaceAll(name, " ", "_"), seq.Add(1))
	if err := c.AddResource(url, doc); err != nil {
		return nil, fmt.Errorf("schema %s: %w", name, err)
	}
	s, err := c.Compile(url)
	if err != nil {
		return nil, fmt.Errorf("schema %s: %w", name, err)
	}
	return &Schema{s: s, raw: schema}, nil
}

// MustCompile panics on error (static manifest schemas).
func MustCompile(name string, schema map[string]any) *Schema {
	s, err := Compile(name, schema)
	if err != nil {
		panic(err)
	}
	return s
}

// Raw returns the source schema document.
func (s *Schema) Raw() map[string]any { return s.raw }

// Validate validates any JSON-compatible Go value (it is round-tripped
// through JSON first). Failures are *apperr.Error (400 validation_failed)
// with one FieldError per violated keyword.
func (s *Schema) Validate(v any) error {
	doc, err := normalize(v)
	if err != nil {
		return apperr.Invalid("value is not valid JSON: " + err.Error())
	}
	return s.validateDoc(doc)
}

// ValidateJSON validates raw JSON bytes.
func (s *Schema) ValidateJSON(b []byte) error {
	if len(bytes.TrimSpace(b)) == 0 {
		b = []byte("{}")
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		return apperr.Invalid("malformed JSON: " + err.Error())
	}
	return s.validateDoc(doc)
}

func (s *Schema) validateDoc(doc any) error {
	err := s.s.Validate(doc)
	if err == nil {
		return nil
	}
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return apperr.Invalid(err.Error())
	}
	return apperr.Invalid("validation failed", FieldErrors(ve)...)
}

// FieldErrors flattens a ValidationError into field errors.
func FieldErrors(ve *jsonschema.ValidationError) []apperr.FieldError {
	out := ve.BasicOutput()
	var fes []apperr.FieldError
	seen := map[string]bool{}
	for _, u := range out.Errors {
		if u.Error == nil {
			continue
		}
		msg := u.Error.String()
		if strings.HasPrefix(msg, "validation failed") || strings.HasPrefix(msg, "doesn't validate with") {
			continue
		}
		field := strings.TrimPrefix(u.InstanceLocation, "/")
		field = strings.ReplaceAll(field, "/", ".")
		if field == "" {
			field = "$"
		}
		kw := u.KeywordLocation
		if i := strings.LastIndex(kw, "/"); i >= 0 {
			kw = kw[i+1:]
		}
		key := field + "|" + msg
		if seen[key] {
			continue
		}
		seen[key] = true
		fes = append(fes, apperr.FieldError{Field: field, Code: "schema_" + kw, Message: msg})
	}
	if len(fes) == 0 {
		fes = append(fes, apperr.FieldError{Field: "$", Code: "schema", Message: ve.Error()})
	}
	return fes
}

// normalize round-trips v through JSON into jsonschema's value model.
func normalize(v any) (any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return jsonschema.UnmarshalJSON(bytes.NewReader(b))
}
