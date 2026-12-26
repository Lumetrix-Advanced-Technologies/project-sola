package httpx

import (
	"context"
	"net/http"

	"github.com/google/uuid"
)

// The shapes the modules' handlers repeat (compaction K2, D-1695; kb/architecture/compaction.md). A handler stays a
// named method of its module and its body calls one of these:
//
//	func (m *Module) getContact(w http.ResponseWriter, r *http.Request) error {
//		return httpx.CallID(w, r, m.svc.GetContact)
//	}
//
// Each reads, in this order, the caller's tenant (all but Decoded), the {id} path parameter (the …ID forms), the JSON
// body (Apply, ApplyID, Decoded) or the page parameters (ListPage), then calls fn and answers its result. That is the
// order the hand-written handlers read them in, so a request that is wrong in two ways meets the same first problem.
// Whatever a module checks between reading and calling (a required field, a filter) goes in fn, which is then a
// function literal. The API-shape snapshot follows a handler into these and binds their type parameters to the call's
// (kb/architecture/compaction.md §3.1), so the routes' shapes still read from the module's own types.

// Reply answers 200 with v, or returns err: the tail of a handler, `v, err := m.svc.X(…); return httpx.Reply(w, v, err)`.
func Reply[T any](w http.ResponseWriter, v T, err error) error {
	if err != nil {
		return err
	}
	return OK(w, v)
}

// ReplyStatus answers status (201 Created, 202 Accepted …) with v, or returns err.
func ReplyStatus[T any](w http.ResponseWriter, status int, v T, err error) error {
	if err != nil {
		return err
	}
	return JSON(w, status, v)
}

// Done answers 204, or returns err: `return httpx.Done(w, m.svc.Delete(…))`.
func Done(w http.ResponseWriter, err error) error {
	if err != nil {
		return err
	}
	return NoContent(w)
}

// TenantAndID reads the caller's tenant (403 tenant_required), then the {id} path parameter (400 invalid_id).
func TenantAndID(r *http.Request) (tid, id uuid.UUID, err error) { return TenantAndParam(r, "id") }

// TenantAndParam is TenantAndID for a path parameter of another name ({order_id}, {link_id} …).
func TenantAndParam(r *http.Request, name string) (tid, id uuid.UUID, err error) {
	if tid, err = TenantID(r.Context()); err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	id, err = URLParamUUID(r, name)
	return tid, id, err
}

// DecodeOptional is Decode for a body that may be left out: a request with no body (Content-Length 0) leaves dst as
// it is. A body of unknown length is decoded, so an empty one is 400 invalid_json as with Decode.
func DecodeOptional(r *http.Request, dst any) error {
	if r.Body == nil || r.ContentLength == 0 {
		return nil
	}
	return Decode(r, dst)
}

// TenantPage reads the caller's tenant (403 tenant_required), then ?limit= and ?cursor= (PageParams): the head of a
// list that reads its filter between the page parameters and the cursor (After).
func TenantPage(r *http.Request) (tid uuid.UUID, limit int, cursor string, err error) {
	if tid, err = TenantID(r.Context()); err != nil {
		return uuid.Nil, 0, "", err
	}
	limit, cursor, err = PageParams(r)
	return tid, limit, cursor, err
}

// TenantAndBody reads the caller's tenant, then decodes the JSON body into dst (Decode): the head of a handler that
// checks or completes its input before calling the service.
func TenantAndBody(r *http.Request, dst any) (uuid.UUID, error) {
	tid, err := TenantID(r.Context())
	if err != nil {
		return uuid.Nil, err
	}
	return tid, Decode(r, dst)
}

// TenantIDAndBody is TenantAndBody with the {id} path parameter read between them (TenantAndID).
func TenantIDAndBody(r *http.Request, dst any) (tid, id uuid.UUID, err error) {
	if tid, id, err = TenantAndID(r); err != nil {
		return tid, id, err
	}
	return tid, id, Decode(r, dst)
}

// TenantIDAndOptionalBody is TenantIDAndBody for a body that may be left out (DecodeOptional).
func TenantIDAndOptionalBody(r *http.Request, dst any) (tid, id uuid.UUID, err error) {
	if tid, id, err = TenantAndID(r); err != nil {
		return tid, id, err
	}
	return tid, id, DecodeOptional(r, dst)
}

// TenantAndQueryUUID reads the caller's tenant, then the optional uuid query parameter name (QueryUUID).
func TenantAndQueryUUID(r *http.Request, name string) (tid uuid.UUID, v *uuid.UUID, err error) {
	if tid, err = TenantID(r.Context()); err == nil {
		v, err = QueryUUID(r, name)
	}
	return tid, v, err
}

// TenantAndQueryBool reads the caller's tenant, then the boolean query parameter name (QueryBool).
func TenantAndQueryBool(r *http.Request, name string, def bool) (tid uuid.UUID, v bool, err error) {
	if tid, err = TenantID(r.Context()); err == nil {
		v, err = QueryBool(r, name, def)
	}
	return tid, v, err
}

// TenantAndQueryInt reads the caller's tenant, then the integer query parameter name (QueryInt).
func TenantAndQueryInt(r *http.Request, name string, def int) (tid uuid.UUID, v int, err error) {
	if tid, err = TenantID(r.Context()); err == nil {
		v, err = QueryInt(r, name, def)
	}
	return tid, v, err
}

// TenantAnd reads the caller's tenant, then read(ctx, tenant) (its settings, a view): the head of a handler that
// builds its answer from them.
func TenantAnd[T any](r *http.Request, read func(ctx context.Context, tid uuid.UUID) (T, error)) (uuid.UUID, T, error) {
	tid, err := TenantID(r.Context())
	if err != nil {
		var zero T
		return tid, zero, err
	}
	v, err := read(r.Context(), tid)
	return tid, v, err
}

// Call answers 200 with fn(ctx, tenant).
func Call[T any](w http.ResponseWriter, r *http.Request, fn func(ctx context.Context, tid uuid.UUID) (T, error)) error {
	tid, err := TenantID(r.Context())
	if err != nil {
		return err
	}
	v, err := fn(r.Context(), tid)
	return Reply(w, v, err)
}

// CallID answers 200 with fn(ctx, tenant, id): a get by id (404 from fn when there is none), or an action on it.
func CallID[T any](w http.ResponseWriter, r *http.Request, fn func(ctx context.Context, tid, id uuid.UUID) (T, error)) error {
	tid, id, err := TenantAndID(r)
	if err != nil {
		return err
	}
	v, err := fn(r.Context(), tid, id)
	return Reply(w, v, err)
}

// DoID answers 204 once fn(ctx, tenant, id) succeeds: a delete, or an action that answers nothing.
func DoID(w http.ResponseWriter, r *http.Request, fn func(ctx context.Context, tid, id uuid.UUID) error) error {
	tid, id, err := TenantAndID(r)
	if err != nil {
		return err
	}
	return Done(w, fn(r.Context(), tid, id))
}

// Decoded decodes the JSON body into an In and answers status with fn(ctx, in): a handler that takes no tenant (a
// public form, or a service that reads the caller from ctx itself).
func Decoded[In, T any](w http.ResponseWriter, r *http.Request, status int, fn func(ctx context.Context, in In) (T, error)) error {
	var in In
	if err := Decode(r, &in); err != nil {
		return err
	}
	v, err := fn(r.Context(), in)
	return ReplyStatus(w, status, v, err)
}

// Apply decodes the JSON body into an In and answers status with fn(ctx, tenant, in).
func Apply[In, T any](w http.ResponseWriter, r *http.Request, status int, fn func(ctx context.Context, tid uuid.UUID, in In) (T, error)) error {
	tid, err := TenantID(r.Context())
	if err != nil {
		return err
	}
	var in In
	if err := Decode(r, &in); err != nil {
		return err
	}
	v, err := fn(r.Context(), tid, in)
	return ReplyStatus(w, status, v, err)
}

// ApplyID decodes the JSON body into an In and answers status with fn(ctx, tenant, id, in).
func ApplyID[In, T any](w http.ResponseWriter, r *http.Request, status int, fn func(ctx context.Context, tid, id uuid.UUID, in In) (T, error)) error {
	tid, id, err := TenantAndID(r)
	if err != nil {
		return err
	}
	var in In
	if err := Decode(r, &in); err != nil {
		return err
	}
	v, err := fn(r.Context(), tid, id, in)
	return ReplyStatus(w, status, v, err)
}

// ApplyIDOptional is ApplyID for a body that may be left out (DecodeOptional): fn gets the zero In without one.
func ApplyIDOptional[In, T any](w http.ResponseWriter, r *http.Request, status int, fn func(ctx context.Context, tid, id uuid.UUID, in In) (T, error)) error {
	tid, id, err := TenantAndID(r)
	if err != nil {
		return err
	}
	var in In
	if err := DecodeOptional(r, &in); err != nil {
		return err
	}
	v, err := fn(r.Context(), tid, id, in)
	return ReplyStatus(w, status, v, err)
}

// Reason is the optional body of an action that may say why it was taken (a revoke, a cancel, a void):
// {"reason": "…"}.
type Reason struct {
	Reason string `json:"reason"`
}

// List is the answer of a list that is not paged: {"data": [...]} (null for a nil slice, as the map literals it
// replaces answered).
type List[T any] struct {
	Data []T `json:"data"`
}

// ListOf is v as a List: `rows, err := m.svc.X(…); return httpx.Reply(w, httpx.ListOf(rows), err)`.
func ListOf[T any](v []T) List[T] { return List[T]{Data: v} }

// CallList answers 200 {"data": fn(ctx, tenant)}.
func CallList[T any](w http.ResponseWriter, r *http.Request, fn func(ctx context.Context, tid uuid.UUID) ([]T, error)) error {
	tid, err := TenantID(r.Context())
	if err != nil {
		return err
	}
	v, err := fn(r.Context(), tid)
	return Reply(w, ListOf(v), err)
}

// PageAfter reads ?limit= (default 50, 1 to 200) and ?cursor=, decoded into a C: nil on the first page.
func PageAfter[C any](r *http.Request) (limit int, after *C, err error) {
	limit, cursor, err := PageParams(r)
	if err != nil {
		return 0, nil, err
	}
	after, err = After[C](cursor)
	return limit, after, err
}

// After decodes a ?cursor= that PageParams read into a C: nil when there is none (the first page), 400
// invalid_cursor when it is malformed. It is for a list that reads its filter between the page parameters and the
// cursor, the order its handler had before the kit: `if f.After, err = httpx.After[pageKey](cursor); err != nil`.
func After[C any](cursor string) (*C, error) {
	var c C
	has, err := DecodeCursor(cursor, &c)
	if err != nil || !has {
		return nil, err
	}
	return &c, nil
}

// ReplyPage answers one keyset page of rows fetched with LIMIT limit+1 (NewPage: next_cursor is cursorOf the last
// row kept), or returns err.
func ReplyPage[T, C any](w http.ResponseWriter, rows []T, limit int, err error, cursorOf func(T) C) error {
	if err != nil {
		return err
	}
	return OK(w, NewPage(rows, limit, func(t T) any { return cursorOf(t) }))
}

// CreatedUnless is the status of a create that an idempotency key may replay: 200 when replayed (the record an
// earlier request with the same key made), 201 Created otherwise.
func CreatedUnless(replayed bool) int {
	if replayed {
		return http.StatusOK
	}
	return http.StatusCreated
}

// ListPage answers one keyset page: fn fetches up to n = limit+1 items after the cursor's position (the extra one
// says there is a next page), and next_cursor is cursorOf the last item kept.
func ListPage[C, T any](w http.ResponseWriter, r *http.Request, fn func(ctx context.Context, tid uuid.UUID, after *C, n int) ([]T, error), cursorOf func(T) C) error {
	tid, err := TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, after, err := PageAfter[C](r)
	if err != nil {
		return err
	}
	rows, err := fn(r.Context(), tid, after, limit+1)
	return ReplyPage(w, rows, limit, err, cursorOf)
}
