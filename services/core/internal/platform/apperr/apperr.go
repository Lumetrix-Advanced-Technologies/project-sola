// Package apperr defines Owletly's application error model and its mapping to
// RFC 9457 problem details (application/problem+json) with a stable "code".
//
// Return these from services/stores; httpx.Problem / httpx.H render them.
//
//	return apperr.NotFound("order", id)
//	return apperr.Invalid("validation failed", apperr.Field("phone", "invalid_phone", "not a BD mobile number"))
//	return apperr.Conflict("sku_taken", "SKU already exists")
//	return apperr.Unprocessable("insufficient_stock", "only 2 left")
package apperr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Kind classifies errors; each maps to one HTTP status.
type Kind int

const (
	KindInternal Kind = iota
	KindNotFound
	KindInvalid
	KindConflict
	KindForbidden
	KindUnauthorized
	KindUnprocessable
	KindRateLimited
	KindUnavailable
)

var kindStatus = map[Kind]int{
	KindInternal:      http.StatusInternalServerError,
	KindNotFound:      http.StatusNotFound,
	KindInvalid:       http.StatusBadRequest,
	KindConflict:      http.StatusConflict,
	KindForbidden:     http.StatusForbidden,
	KindUnauthorized:  http.StatusUnauthorized,
	KindUnprocessable: http.StatusUnprocessableEntity,
	KindRateLimited:   http.StatusTooManyRequests,
	KindUnavailable:   http.StatusServiceUnavailable,
}

// FieldError describes one invalid input field (JSON path in snake_case).
type FieldError struct {
	Field   string `json:"field"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Field builds a FieldError.
func Field(field, code, message string) FieldError {
	return FieldError{Field: field, Code: code, Message: message}
}

// Error is a classified application error.
type Error struct {
	Kind    Kind
	Code    string // stable, snake_case, machine-readable ("insufficient_stock")
	Message string // human-readable detail (safe to show to API clients)
	Fields  []FieldError
	Meta    map[string]any // extra problem members (e.g. "retry_after")
	Err     error          // wrapped cause (never shown to clients)
}

func (e *Error) Error() string {
	var b strings.Builder
	b.WriteString(e.Code)
	if e.Message != "" {
		b.WriteString(": ")
		b.WriteString(e.Message)
	}
	if e.Err != nil {
		b.WriteString(": ")
		b.WriteString(e.Err.Error())
	}
	return b.String()
}

// Unwrap returns the cause.
func (e *Error) Unwrap() error { return e.Err }

// Is matches another *Error by Code, so sentinel values work with errors.Is:
//
//	var ErrInsufficientStock = apperr.Unprocessable("insufficient_stock", "insufficient stock")
//	errors.Is(err, ErrInsufficientStock)
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	if !ok {
		return false
	}
	return t.Code == e.Code && t.Kind == e.Kind
}

// Status returns the HTTP status code.
func (e *Error) Status() int { return kindStatus[e.Kind] }

// Wrap returns a copy of e carrying cause.
func (e *Error) Wrap(cause error) *Error {
	c := *e
	c.Err = cause
	return &c
}

// WithMessage returns a copy of e with a different message (same code).
func (e *Error) WithMessage(format string, args ...any) *Error {
	c := *e
	c.Message = fmt.Sprintf(format, args...)
	return &c
}

// WithMeta returns a copy of e with an extra problem member.
func (e *Error) WithMeta(key string, v any) *Error {
	c := *e
	c.Meta = map[string]any{}
	for k, val := range e.Meta {
		c.Meta[k] = val
	}
	c.Meta[key] = v
	return &c
}

// NotFound: 404 not_found.
func NotFound(resource string, id any) *Error {
	msg := resource + " not found"
	if id != nil && fmt.Sprint(id) != "" {
		msg = fmt.Sprintf("%s %v not found", resource, id)
	}
	return &Error{Kind: KindNotFound, Code: "not_found", Message: msg}
}

// Invalid: 400 validation_failed with optional field errors.
func Invalid(message string, fields ...FieldError) *Error {
	if message == "" {
		message = "validation failed"
	}
	return &Error{Kind: KindInvalid, Code: "validation_failed", Message: message, Fields: fields}
}

// BadRequest: 400 with a custom code (malformed JSON, bad cursor...).
func BadRequest(code, message string) *Error {
	return &Error{Kind: KindInvalid, Code: code, Message: message}
}

// Conflict: 409 (duplicates, version mismatch, state races).
func Conflict(code, message string) *Error {
	return &Error{Kind: KindConflict, Code: orDefault(code, "conflict"), Message: message}
}

// Forbidden: 403 (authenticated but not allowed).
func Forbidden(code, message string) *Error {
	return &Error{Kind: KindForbidden, Code: orDefault(code, "forbidden"), Message: message}
}

// Unauthorized: 401 (missing/invalid credentials).
func Unauthorized(message string) *Error {
	return &Error{Kind: KindUnauthorized, Code: "unauthorized", Message: orDefault(message, "authentication required")}
}

// UnauthorizedCode: 401 with a specific code (two-step login: invalid_code, mfa_challenge_expired).
func UnauthorizedCode(code, message string) *Error {
	return &Error{Kind: KindUnauthorized, Code: orDefault(code, "unauthorized"), Message: orDefault(message, "authentication required")}
}

// Unprocessable: 422 business-rule violation with a specific code.
func Unprocessable(code, message string) *Error {
	return &Error{Kind: KindUnprocessable, Code: orDefault(code, "unprocessable"), Message: message}
}

// RateLimited: 429 rate_limited.
func RateLimited(message string) *Error {
	return &Error{Kind: KindRateLimited, Code: "rate_limited", Message: orDefault(message, "too many requests")}
}

// Unavailable: 503 (module killed, dependency down).
func Unavailable(code, message string) *Error {
	return &Error{Kind: KindUnavailable, Code: orDefault(code, "unavailable"), Message: message}
}

// Internal: 500; the cause is logged, never shown.
func Internal(cause error) *Error {
	return &Error{Kind: KindInternal, Code: "internal", Message: "internal error", Err: cause}
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// As extracts an *Error from err's chain.
func As(err error) (*Error, bool) {
	var e *Error
	if errors.As(err, &e) {
		return e, true
	}
	return nil, false
}

// From classifies any error: *Error passes through; pgx.ErrNoRows -> 404;
// Postgres unique/foreign-key/check violations -> 409/422; context errors;
// anything else -> 500.
func From(err error) *Error {
	if err == nil {
		return nil
	}
	if e, ok := As(err); ok {
		return e
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return &Error{Kind: KindNotFound, Code: "not_found", Message: "resource not found", Err: err}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &Error{Kind: KindUnavailable, Code: "timeout", Message: "operation timed out", Err: err}
	}
	if errors.Is(err, context.Canceled) {
		return &Error{Kind: KindUnavailable, Code: "canceled", Message: "request canceled", Err: err}
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505": // unique_violation
			return &Error{Kind: KindConflict, Code: "already_exists", Message: "resource already exists", Err: err}
		case "23503": // foreign_key_violation
			return &Error{Kind: KindUnprocessable, Code: "reference_invalid", Message: "referenced resource does not exist", Err: err}
		case "23514", "23502": // check_violation, not_null_violation
			return &Error{Kind: KindUnprocessable, Code: "constraint_violation", Message: "value violates a constraint", Err: err}
		case "40001", "40P01": // serialization_failure, deadlock_detected
			return &Error{Kind: KindConflict, Code: "retry", Message: "concurrent update, retry", Err: err}
		case "42501": // insufficient_privilege (incl. RLS WITH CHECK violations)
			return &Error{Kind: KindForbidden, Code: "forbidden", Message: "not permitted", Err: err}
		}
	}
	return Internal(err)
}

// IsNotFound reports whether err classifies as 404.
func IsNotFound(err error) bool { return err != nil && From(err).Kind == KindNotFound }

// IsConflict reports whether err classifies as 409.
func IsConflict(err error) bool { return err != nil && From(err).Kind == KindConflict }

// HasCode reports whether err classifies with the given code.
func HasCode(err error, code string) bool { return err != nil && From(err).Code == code }

// Problem is an RFC 9457 problem details document.
type Problem struct {
	Type     string         `json:"type"`
	Title    string         `json:"title"`
	Status   int            `json:"status"`
	Detail   string         `json:"detail,omitempty"`
	Code     string         `json:"code"`
	Instance string         `json:"instance,omitempty"`
	Errors   []FieldError   `json:"errors,omitempty"`
	Extra    map[string]any `json:"-"`
}

// MarshalJSON flattens Extra members into the document (RFC 9457 §3.2).
func (p Problem) MarshalJSON() ([]byte, error) {
	m := map[string]any{
		"type":   p.Type,
		"title":  p.Title,
		"status": p.Status,
		"code":   p.Code,
	}
	if p.Detail != "" {
		m["detail"] = p.Detail
	}
	if p.Instance != "" {
		m["instance"] = p.Instance
	}
	if len(p.Errors) > 0 {
		m["errors"] = p.Errors
	}
	for k, v := range p.Extra {
		if _, taken := m[k]; !taken {
			m[k] = v
		}
	}
	return json.Marshal(m)
}

// TypeURI returns the problem "type" for a code.
func TypeURI(code string) string { return "urn:owletly:problem:" + code }

// ToProblem converts any error into a Problem. Internal errors never leak
// their cause.
func ToProblem(err error, instance string) Problem {
	e := From(err)
	status := e.Status()
	p := Problem{
		Type:     TypeURI(e.Code),
		Title:    http.StatusText(status),
		Status:   status,
		Detail:   e.Message,
		Code:     e.Code,
		Instance: instance,
		Errors:   e.Fields,
		Extra:    e.Meta,
	}
	if e.Kind == KindInternal {
		p.Detail = "internal error"
	}
	return p
}
