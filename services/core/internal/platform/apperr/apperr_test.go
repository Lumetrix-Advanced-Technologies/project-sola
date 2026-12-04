package apperr

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestToProblem(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{NotFound("order", 42), 404, "not_found"},
		{Invalid("bad", Field("phone", "invalid_phone", "x")), 400, "validation_failed"},
		{Conflict("version_mismatch", "stale"), 409, "version_mismatch"},
		{Forbidden("module_disabled", "off"), 403, "module_disabled"},
		{Unauthorized(""), 401, "unauthorized"},
		{Unprocessable("insufficient_stock", "none left"), 422, "insufficient_stock"},
		{RateLimited(""), 429, "rate_limited"},
		{Unavailable("module_killed", "killed"), 503, "module_killed"},
		{errors.New("db exploded: password=secret"), 500, "internal"},
		{fmt.Errorf("wrap: %w", pgx.ErrNoRows), 404, "not_found"},
		{&pgconn.PgError{Code: "23505"}, 409, "already_exists"},
		{&pgconn.PgError{Code: "23503"}, 422, "reference_invalid"},
		{&pgconn.PgError{Code: "42501"}, 403, "forbidden"},
		{fmt.Errorf("ctx: %w", NotFound("x", nil)), 404, "not_found"},
	}
	for _, c := range cases {
		p := ToProblem(c.err, "/v1/x")
		if p.Status != c.status || p.Code != c.code || p.Type != "urn:owletly:problem:"+c.code || p.Title == "" {
			t.Errorf("%v -> %+v, want %d %s", c.err, p, c.status, c.code)
		}
	}
	p := ToProblem(errors.New("db exploded: password=secret"), "")
	if p.Detail != "internal error" {
		t.Fatalf("internal cause leaked: %q", p.Detail)
	}
}

func TestProblemJSON(t *testing.T) {
	err := Invalid("invalid order", Field("lines[0].qty", "out_of_range", "must be > 0")).WithMeta("retry_after", 3)
	b, _ := json.Marshal(ToProblem(err, "/v1/sales/orders"))
	var m map[string]any
	if json.Unmarshal(b, &m) != nil {
		t.Fatal("bad json")
	}
	for _, k := range []string{"type", "title", "status", "detail", "code", "errors", "instance", "retry_after"} {
		if _, ok := m[k]; !ok {
			t.Errorf("missing member %q in %s", k, b)
		}
	}
}

func TestSentinelsAndCopies(t *testing.T) {
	sentinel := Unprocessable("insufficient_stock", "insufficient stock")
	derived := sentinel.WithMessage("only %d left", 2).WithMeta("available", 2)
	if !errors.Is(derived, sentinel) || sentinel.Message != "insufficient stock" || sentinel.Meta != nil {
		t.Fatal("With* must copy, and errors.Is must match by code")
	}
	if !IsNotFound(NotFound("x", 1)) || IsConflict(NotFound("x", 1)) || !HasCode(derived, "insufficient_stock") {
		t.Fatal("predicates")
	}
	cause := errors.New("root")
	if !errors.Is(Internal(cause), cause) {
		t.Fatal("Internal must wrap its cause")
	}
}
