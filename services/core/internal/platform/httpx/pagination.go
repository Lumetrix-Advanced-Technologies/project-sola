package httpx

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// Pagination limits (contract §10).
const (
	DefaultLimit = 50
	MaxLimit     = 200
)

// Page is the list response envelope: {"data": [...], "next_cursor": "..." | null}.
type Page[T any] struct {
	Data       []T    `json:"data"`
	NextCursor string `json:"next_cursor"`
}

// MarshalJSON renders an empty Data as [] and an empty NextCursor as null.
func (p Page[T]) MarshalJSON() ([]byte, error) {
	data := p.Data
	if data == nil {
		data = []T{}
	}
	var next *string
	if p.NextCursor != "" {
		next = &p.NextCursor
	}
	return json.Marshal(struct {
		Data       []T     `json:"data"`
		NextCursor *string `json:"next_cursor"`
	}{data, next})
}

// PageParams reads ?limit= (default 50, max 200) and ?cursor= (opaque).
func PageParams(r *http.Request) (limit int, cursor string, err error) {
	limit, err = QueryInt(r, "limit", DefaultLimit)
	if err != nil {
		return 0, "", err
	}
	if limit < 1 || limit > MaxLimit {
		return 0, "", apperr.Invalid("invalid limit", apperr.Field("limit", "out_of_range", "limit must be between 1 and 200"))
	}
	return limit, strings.TrimSpace(r.URL.Query().Get("cursor")), nil
}

// EncodeCursor turns a keyset position (any JSON value, e.g. a struct with the
// last row's created_at and id) into an opaque cursor string.
func EncodeCursor(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// DecodeCursor reverses EncodeCursor into dst. An empty cursor leaves dst
// untouched and returns false. A malformed one is 400 invalid_cursor.
func DecodeCursor(s string, dst any) (bool, error) {
	if s == "" {
		return false, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || json.Unmarshal(b, dst) != nil {
		return false, apperr.BadRequest("invalid_cursor", "cursor is malformed")
	}
	return true, nil
}

// NewPage builds a page from items fetched with LIMIT limit+1: when more than
// limit items came back, the extra one is dropped and NextCursor is encoded
// from the last kept item via cursorOf.
//
//	rows := store.List(ctx, tid, after, limit+1)
//	return httpx.OK(w, httpx.NewPage(rows, limit, func(o Order) any { return cur{o.CreatedAt, o.ID} }))
func NewPage[T any](items []T, limit int, cursorOf func(T) any) Page[T] {
	if len(items) <= limit {
		return Page[T]{Data: items}
	}
	items = items[:limit]
	return Page[T]{Data: items, NextCursor: EncodeCursor(cursorOf(items[len(items)-1]))}
}
