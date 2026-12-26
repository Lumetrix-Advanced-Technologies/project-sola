package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/telemetry"
)

// MaxBodyBytes caps request bodies read by Decode (1 MiB).
const MaxBodyBytes = 1 << 20

// ContentTypeProblem is the RFC 9457 media type.
const ContentTypeProblem = "application/problem+json"

// JSON writes v as JSON with status. It returns nil so handlers can
// `return httpx.JSON(w, 200, v)`.
func JSON(w http.ResponseWriter, status int, v any) error {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if v == nil || status == http.StatusNoContent {
		return nil
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// OK writes 200 JSON.
func OK(w http.ResponseWriter, v any) error { return JSON(w, http.StatusOK, v) }

// Created writes 201 JSON.
func Created(w http.ResponseWriter, v any) error { return JSON(w, http.StatusCreated, v) }

// NoContent writes 204.
func NoContent(w http.ResponseWriter) error {
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// Decode reads a JSON body into dst: unknown fields are rejected, the body
// is capped at 1 MiB and must contain exactly one JSON value. Errors are
// apperr 400s (invalid_json / unknown_field / body_too_large, or
// validation_failed naming the field whose value its type refused).
func Decode(r *http.Request, dst any) error {
	if r.Body == nil {
		return apperr.BadRequest("invalid_json", "request body is required")
	}
	// read whole (bounded) so a refused value can be traced to its field (decodeErr)
	b, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, MaxBodyBytes))
	if err != nil {
		return decodeErr(err, nil, nil)
	}
	return DecodeBytes(b, dst)
}

// ReadBody reads a provider webhook's raw body, which its signature is checked over before anything is parsed: 400
// invalid_body when it cannot be read, body_too_large over max bytes.
func ReadBody(r *http.Request, max int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r.Body, max+1))
	if err != nil {
		return nil, apperr.BadRequest("invalid_body", "cannot read body")
	}
	if int64(len(b)) > max {
		return nil, apperr.BadRequest("body_too_large", "webhook body too large")
	}
	return b, nil
}

// DecodeBytes is Decode for an already-read body.
func DecodeBytes(b []byte, dst any) error {
	if len(b) > MaxBodyBytes {
		return apperr.BadRequest("body_too_large", fmt.Sprintf("request body exceeds %d bytes", MaxBodyBytes))
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return decodeErr(err, b, dst)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return apperr.BadRequest("invalid_json", "request body must contain a single JSON value")
	}
	return nil
}

// decodeErr turns a decoding error of body into dst into a problem.
func decodeErr(err error, body []byte, dst any) error {
	var mbe *http.MaxBytesError
	var se *json.SyntaxError
	var te *json.UnmarshalTypeError
	switch {
	case errors.As(err, &mbe):
		return apperr.BadRequest("body_too_large", fmt.Sprintf("request body exceeds %d bytes", MaxBodyBytes))
	case errors.Is(err, io.EOF):
		return apperr.BadRequest("invalid_json", "request body is required")
	case errors.Is(err, io.ErrUnexpectedEOF) && endsEarly(body):
		// cut short (in transit, a client bug): the body is incomplete, whatever the values before the cut say, so no
		// field is named for it (BUG-1040 review)
		return apperr.BadRequest("invalid_json", "request body is incomplete: it ends before its JSON value does")
	case errors.As(err, &se):
		return apperr.BadRequest("invalid_json", fmt.Sprintf("malformed JSON at offset %d", se.Offset))
	case errors.As(err, &te):
		field := indexPath(te.Field)
		if field == "" {
			field = "$"
		}
		return apperr.Invalid("invalid field type", apperr.Field(field, "invalid_type", fmt.Sprintf("expected %s", te.Type)))
	case strings.HasPrefix(err.Error(), "json: unknown field "):
		name := strings.Trim(strings.TrimPrefix(err.Error(), "json: unknown field "), `"`)
		return apperr.Invalid("unknown field", apperr.Field(name, "unknown_field", "field is not allowed"))
	}
	var ae *apperr.Error
	if errors.As(err, &ae) {
		return ae
	}
	// a type that decodes itself (uuid.UUID, time.Time, qty.Qty…) refused its value: encoding/json hands back that
	// type's own error without the field ("invalid UUID length: 0"), so find the field (BUG-1040)
	if fes := valueErrors(body, dst); len(fes) > 0 {
		return apperr.Invalid("invalid field", fes...)
	}
	if uuid.IsInvalidLengthError(err) || strings.HasPrefix(err.Error(), "invalid UUID") {
		return apperr.Invalid("invalid field", apperr.Field("$", "invalid_id", "a value that must be an id (a UUID) is not one: "+err.Error()))
	}
	return apperr.BadRequest("invalid_json", err.Error())
}

// Problem writes err as application/problem+json. 5xx causes are logged
// (with the request id) and never sent to the client.
func Problem(w http.ResponseWriter, r *http.Request, err error) {
	ae := apperr.From(err)
	p := apperr.ToProblem(ae, RedactPath(r.URL.Path))
	if ae.Status() >= 500 {
		Log(r.Context()).Error("request failed", "status", ae.Status(), "code", ae.Code, "err", err)
	}
	if ra, ok := ae.Meta["retry_after"]; ok {
		w.Header().Set("Retry-After", fmt.Sprint(ra))
	}
	w.Header().Set("Content-Type", ContentTypeProblem)
	w.WriteHeader(p.Status)
	_ = json.NewEncoder(w).Encode(p)
}

// HandlerFunc is a handler that returns an error (rendered by H).
type HandlerFunc func(w http.ResponseWriter, r *http.Request) error

// H adapts an error-returning handler: a non-nil error becomes problem+json.
func H(fn HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := fn(w, r); err != nil {
			Problem(w, r, err)
		}
	}
}

// MemWriter is an in-memory http.ResponseWriter for a route called in-process (connect's MCP tools, the autopilot's
// actions): the headers, the first status written (200 when the body comes first) and the body.
type MemWriter struct {
	H      http.Header
	Status int
	Body   bytes.Buffer
}

// NewMemWriter is an empty MemWriter.
func NewMemWriter() *MemWriter { return &MemWriter{H: http.Header{}} }

// Header implements http.ResponseWriter.
func (w *MemWriter) Header() http.Header { return w.H }

// WriteHeader implements http.ResponseWriter.
func (w *MemWriter) WriteHeader(s int) {
	if w.Status == 0 {
		w.Status = s
	}
}

// Write implements http.ResponseWriter.
func (w *MemWriter) Write(b []byte) (int, error) {
	if w.Status == 0 {
		w.Status = http.StatusOK
	}
	return w.Body.Write(b)
}

// URLParamUUID parses a chi URL parameter as a UUID (400 invalid_id).
func URLParamUUID(r *http.Request, name string) (uuid.UUID, error) {
	v := chi.URLParam(r, name)
	id, err := uuid.Parse(v)
	if err != nil {
		return uuid.Nil, apperr.Invalid("invalid id", apperr.Field(name, "invalid_id", fmt.Sprintf("%q is not a valid id", v)))
	}
	return id, nil
}

// QueryUUID parses an optional UUID query parameter (nil when absent).
func QueryUUID(r *http.Request, name string) (*uuid.UUID, error) {
	v := strings.TrimSpace(r.URL.Query().Get(name))
	if v == "" {
		return nil, nil
	}
	id, err := uuid.Parse(v)
	if err != nil {
		return nil, apperr.Invalid("invalid id", apperr.Field(name, "invalid_id", fmt.Sprintf("%q is not a valid id", v)))
	}
	return &id, nil
}

// QueryInt parses an optional integer query parameter.
func QueryInt(r *http.Request, name string, def int) (int, error) {
	v := strings.TrimSpace(r.URL.Query().Get(name))
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, apperr.Invalid("invalid number", apperr.Field(name, "invalid_number", "must be an integer"))
	}
	return n, nil
}

// QueryBool parses an optional boolean query parameter.
func QueryBool(r *http.Request, name string, def bool) (bool, error) {
	v := strings.TrimSpace(r.URL.Query().Get(name))
	if v == "" {
		return def, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, apperr.Invalid("invalid boolean", apperr.Field(name, "invalid_bool", "must be true or false"))
	}
	return b, nil
}

// --- request-scoped values ---------------------------------------------------

type ctxKey int

const (
	reqIDKey ctxKey = iota
	ipKey
	logKey
	moduleKey
	metricsKey
)

// RequestID returns the request id (X-Request-ID).
func RequestID(ctx context.Context) string { s, _ := ctx.Value(reqIDKey).(string); return s }

// ClientIP returns the client IP resolved by the RealIP middleware.
func ClientIP(ctx context.Context) string { s, _ := ctx.Value(ipKey).(string); return s }

// Module returns the module id the request was routed to ("" for root routes).
func Module(ctx context.Context) string { s, _ := ctx.Value(moduleKey).(string); return s }

// Log returns the request-scoped logger (request id, module, tenant attached).
func Log(ctx context.Context) *slog.Logger {
	if l, ok := ctx.Value(logKey).(*slog.Logger); ok {
		return l
	}
	return slog.Default()
}

// WithLog stores a logger in ctx.
func WithLog(ctx context.Context, l *slog.Logger) context.Context {
	return context.WithValue(ctx, logKey, l)
}

// Metrics returns the router's metrics registry (Observe stores it), nil when the request did not pass Observe or
// the router runs without metrics. Middleware mounted by a module outside the router's own wiring (the OAuth
// endpoints' RateLimitByIP) reaches the registry this way instead of a package global.
func Metrics(ctx context.Context) *telemetry.Metrics {
	m, _ := ctx.Value(metricsKey).(*telemetry.Metrics)
	return m
}

// withMetrics stores the metrics registry in ctx (nil stores nothing).
func withMetrics(ctx context.Context, m *telemetry.Metrics) context.Context {
	if m == nil {
		return ctx
	}
	return context.WithValue(ctx, metricsKey, m)
}

// RedactPath replaces bearer-token path segments (signed checkout / advance / try / play links) with
// "{token}" and card-like numbers with "{card}" so secrets and card data never reach the access log,
// problem+json "instance" or platform.idempotency_keys (security §8; ADR-0021 Confirmation, BUG-0443). A token
// segment is ≥ 32 characters of the URL-safe token alphabet that is not a UUID; a card-like number is 13–19
// Luhn-valid digits, unbroken or in groups (cardsafe.go). Other ids, numbers, slugs and codes are kept.
func RedactPath(p string) string {
	if len(p) < 32 && countDigits(p) < cardDigitsMin {
		return p
	}
	segs := strings.Split(p, "/")
	changed := false
	for i, s := range segs {
		switch {
		case looksLikeToken(s): // first: a token keeps no part of itself
			segs[i], changed = "{token}", true
		case !isUUID(s): // a UUID is an id, kept whole
			if m := maskCards(s); m != s {
				segs[i], changed = m, true
			}
		}
	}
	if !changed {
		return p
	}
	return strings.Join(segs, "/")
}

// isUUID reports a canonical 36-character UUID (an id: never a token, and its digit groups are no card number).
func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	_, err := uuid.Parse(s)
	return err == nil
}

func looksLikeToken(s string) bool {
	if len(s) < 32 || isUUID(s) {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.', r == '~':
		default:
			return false
		}
	}
	return true
}
