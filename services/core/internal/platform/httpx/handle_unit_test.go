package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

var handleTenant = uuid.MustParse("0190d3a4-0000-7000-8000-000000000001")

// handleReq builds a request with a principal (tenant uuid.Nil: none; caller false: no principal at all) and the {id}
// path parameter.
func handleReq(method, target, body string, tenant uuid.UUID, caller bool, id string) *http.Request {
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, target, nil)
	} else {
		r = httptest.NewRequest(method, target, strings.NewReader(body))
	}
	ctx := r.Context()
	if caller {
		ctx = WithPrincipal(ctx, Principal{UserID: uuid.New(), TenantID: tenant})
	}
	rc := chi.NewRouteContext()
	if id != "" {
		rc.URLParams.Add("id", id)
	}
	return r.WithContext(context.WithValue(ctx, chi.RouteCtxKey, rc))
}

// serve runs a handler body the way httpx.H does and returns the answer.
func serve(r *http.Request, fn HandlerFunc) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	H(fn)(w, r)
	return w
}

func wantProblem(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	var p struct {
		Code   string `json:"code"`
		Errors []struct {
			Field string `json:"field"`
			Code  string `json:"code"`
		} `json:"errors"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &p)
	got := p.Code
	if len(p.Errors) > 0 {
		got += "/" + p.Errors[0].Field + ":" + p.Errors[0].Code
	}
	if w.Code != status || got != code {
		t.Fatalf("answer %d %s, want %d %s (%s)", w.Code, got, status, code, w.Body.String())
	}
}

func wantJSON(t *testing.T, w *httptest.ResponseRecorder, status int, body string) {
	t.Helper()
	if w.Code != status || strings.TrimSpace(w.Body.String()) != body {
		t.Fatalf("answer %d %s, want %d %s", w.Code, strings.TrimSpace(w.Body.String()), status, body)
	}
}

type thing struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

func TestCallReadsTheTenant(t *testing.T) {
	got := func(_ context.Context, tid uuid.UUID) (thing, error) { return thing{ID: tid, Name: "x"}, nil }
	for _, tc := range []struct {
		name   string
		caller bool
		tenant uuid.UUID
		status int
		want   string
	}{
		{"no caller", false, uuid.Nil, 401, "unauthorized"},
		{"no workspace", true, uuid.Nil, 403, "tenant_required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := serve(handleReq("GET", "/x", "", tc.tenant, tc.caller, ""), func(w http.ResponseWriter, r *http.Request) error {
				return Call(w, r, got)
			})
			wantProblem(t, w, tc.status, tc.want)
		})
	}
	w := serve(handleReq("GET", "/x", "", handleTenant, true, ""), func(w http.ResponseWriter, r *http.Request) error {
		return Call(w, r, got)
	})
	wantJSON(t, w, 200, `{"id":"`+handleTenant.String()+`","name":"x"}`)
	w = serve(handleReq("GET", "/x", "", handleTenant, true, ""), func(w http.ResponseWriter, r *http.Request) error {
		return Call(w, r, func(context.Context, uuid.UUID) (thing, error) { return thing{}, apperr.Conflict("taken", "taken") })
	})
	wantProblem(t, w, 409, "taken")
}

func TestCallIDReadsTenantThenID(t *testing.T) {
	id := uuid.New()
	echo := func(_ context.Context, tid, id uuid.UUID) (thing, error) {
		return thing{ID: id, Name: tid.String()}, nil
	}
	h := func(w http.ResponseWriter, r *http.Request) error { return CallID(w, r, echo) }
	// a request wrong in both ways meets the tenant first, as the hand-written handlers did
	wantProblem(t, serve(handleReq("GET", "/x", "", uuid.Nil, true, "nope"), h), 403, "tenant_required")
	wantProblem(t, serve(handleReq("GET", "/x", "", handleTenant, true, "nope"), h), 400, "validation_failed/id:invalid_id")
	wantJSON(t, serve(handleReq("GET", "/x", "", handleTenant, true, id.String()), h), 200,
		`{"id":"`+id.String()+`","name":"`+handleTenant.String()+`"}`)
	notFound := func(w http.ResponseWriter, r *http.Request) error {
		return CallID(w, r, func(context.Context, uuid.UUID, uuid.UUID) (thing, error) {
			return thing{}, apperr.NotFound("thing", id)
		})
	}
	wantProblem(t, serve(handleReq("GET", "/x", "", handleTenant, true, id.String()), notFound), 404, "not_found")
}

func TestDoID(t *testing.T) {
	id := uuid.New()
	var seen uuid.UUID
	h := func(w http.ResponseWriter, r *http.Request) error {
		return DoID(w, r, func(_ context.Context, _, id uuid.UUID) error { seen = id; return nil })
	}
	w := serve(handleReq("DELETE", "/x", "", handleTenant, true, id.String()), h)
	if w.Code != 204 || w.Body.Len() != 0 || seen != id {
		t.Fatalf("answer %d %q, id %s", w.Code, w.Body.String(), seen)
	}
	wantProblem(t, serve(handleReq("DELETE", "/x", "", handleTenant, true, ""), h), 400, "validation_failed/id:invalid_id")
	failing := func(w http.ResponseWriter, r *http.Request) error {
		return DoID(w, r, func(context.Context, uuid.UUID, uuid.UUID) error { return apperr.Conflict("in_use", "in use") })
	}
	wantProblem(t, serve(handleReq("DELETE", "/x", "", handleTenant, true, id.String()), failing), 409, "in_use")
}

type nameIn struct {
	Name string `json:"name"`
}

func TestApplyDecodesThenAnswersStatus(t *testing.T) {
	create := func(_ context.Context, tid uuid.UUID, in nameIn) (thing, error) {
		if in.Name == "" {
			return thing{}, apperr.Invalid("invalid", apperr.Field("name", "required", "name is required"))
		}
		return thing{ID: tid, Name: in.Name}, nil
	}
	h := func(w http.ResponseWriter, r *http.Request) error { return Apply(w, r, http.StatusCreated, create) }
	wantProblem(t, serve(handleReq("POST", "/x", `{"bad":1}`, uuid.Nil, true, ""), h), 403, "tenant_required")
	wantProblem(t, serve(handleReq("POST", "/x", `{"bad":1}`, handleTenant, true, ""), h), 400, "validation_failed/bad:unknown_field")
	wantProblem(t, serve(handleReq("POST", "/x", "", handleTenant, true, ""), h), 400, "invalid_json")
	wantProblem(t, serve(handleReq("POST", "/x", `{}`, handleTenant, true, ""), h), 400, "validation_failed/name:required")
	wantJSON(t, serve(handleReq("POST", "/x", `{"name":"a"}`, handleTenant, true, ""), h), 201,
		`{"id":"`+handleTenant.String()+`","name":"a"}`)
	accepted := func(w http.ResponseWriter, r *http.Request) error { return Apply(w, r, http.StatusAccepted, create) }
	wantJSON(t, serve(handleReq("POST", "/x", `{"name":"a"}`, handleTenant, true, ""), accepted), 202,
		`{"id":"`+handleTenant.String()+`","name":"a"}`)
}

func TestDecodedTakesNoTenant(t *testing.T) {
	echo := func(_ context.Context, in nameIn) (nameIn, error) { return in, nil }
	h := func(w http.ResponseWriter, r *http.Request) error { return Decoded(w, r, http.StatusAccepted, echo) }
	wantJSON(t, serve(handleReq("POST", "/x", `{"name":"a"}`, uuid.Nil, false, ""), h), 202, `{"name":"a"}`)
	wantProblem(t, serve(handleReq("POST", "/x", `{"name":1}`, uuid.Nil, false, ""), h), 400, "validation_failed/name:invalid_type")
}

func TestApplyIDReadsTenantIDThenBody(t *testing.T) {
	id := uuid.New()
	update := func(_ context.Context, _, id uuid.UUID, in nameIn) (thing, error) {
		return thing{ID: id, Name: in.Name}, nil
	}
	h := func(w http.ResponseWriter, r *http.Request) error { return ApplyID(w, r, http.StatusOK, update) }
	wantProblem(t, serve(handleReq("PATCH", "/x", `{"bad":1}`, uuid.Nil, true, "nope"), h), 403, "tenant_required")
	wantProblem(t, serve(handleReq("PATCH", "/x", `{"bad":1}`, handleTenant, true, "nope"), h), 400, "validation_failed/id:invalid_id")
	wantProblem(t, serve(handleReq("PATCH", "/x", `{"bad":1}`, handleTenant, true, id.String()), h), 400, "validation_failed/bad:unknown_field")
	wantJSON(t, serve(handleReq("PATCH", "/x", `{"name":"b"}`, handleTenant, true, id.String()), h), 200,
		`{"id":"`+id.String()+`","name":"b"}`)
}

func TestCallListAndListOf(t *testing.T) {
	list := func(rows []thing) HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) error {
			return CallList(w, r, func(context.Context, uuid.UUID) ([]thing, error) { return rows, nil })
		}
	}
	// a nil slice answers null, as the map literals {"data": rows} it replaces did; an empty one []
	wantJSON(t, serve(handleReq("GET", "/x", "", handleTenant, true, ""), list(nil)), 200, `{"data":null}`)
	wantJSON(t, serve(handleReq("GET", "/x", "", handleTenant, true, ""), list([]thing{})), 200, `{"data":[]}`)
	b, _ := json.Marshal(ListOf([]string{"a"}))
	m, _ := json.Marshal(map[string]any{"data": []string{"a"}})
	if string(b) != string(m) {
		t.Fatalf("ListOf %s, map %s", b, m)
	}
	wantProblem(t, serve(handleReq("GET", "/x", "", uuid.Nil, true, ""), list(nil)), 403, "tenant_required")
}

type posCursor struct {
	N int `json:"n"`
}

func TestListPage(t *testing.T) {
	rows := []int{1, 2, 3, 4, 5}
	var gotAfter *posCursor
	var gotN int
	h := func(w http.ResponseWriter, r *http.Request) error {
		return ListPage(w, r, func(_ context.Context, _ uuid.UUID, after *posCursor, n int) ([]int, error) {
			gotAfter, gotN = after, n
			start := 0
			if after != nil {
				start = after.N
			}
			return rows[start:min(len(rows), start+n)], nil
		}, func(i int) posCursor { return posCursor{N: i} })
	}
	w := serve(handleReq("GET", "/x?limit=2", "", handleTenant, true, ""), h)
	next := EncodeCursor(posCursor{N: 2})
	wantJSON(t, w, 200, `{"data":[1,2],"next_cursor":"`+next+`"}`)
	if gotAfter != nil || gotN != 3 {
		t.Fatalf("first page: after %v, n %d (want nil, limit+1)", gotAfter, gotN)
	}
	w = serve(handleReq("GET", "/x?limit=3&cursor="+next, "", handleTenant, true, ""), h)
	wantJSON(t, w, 200, `{"data":[3,4,5],"next_cursor":null}`)
	if gotAfter == nil || gotAfter.N != 2 {
		t.Fatalf("second page: after %v", gotAfter)
	}
	wantProblem(t, serve(handleReq("GET", "/x?limit=0", "", handleTenant, true, ""), h), 400, "validation_failed/limit:out_of_range")
	wantProblem(t, serve(handleReq("GET", "/x?cursor=!!", "", handleTenant, true, ""), h), 400, "invalid_cursor")
	wantProblem(t, serve(handleReq("GET", "/x?limit=0", "", uuid.Nil, true, ""), h), 403, "tenant_required")
}

func TestPageAfter(t *testing.T) {
	limit, after, err := PageAfter[posCursor](httptest.NewRequest("GET", "/x", nil))
	if err != nil || limit != DefaultLimit || after != nil {
		t.Fatalf("first page: %d %v %v", limit, after, err)
	}
	limit, after, err = PageAfter[posCursor](httptest.NewRequest("GET", "/x?limit=7&cursor="+EncodeCursor(posCursor{N: 9}), nil))
	if err != nil || limit != 7 || after == nil || after.N != 9 {
		t.Fatalf("next page: %d %v %v", limit, after, err)
	}
}

func TestDecodeOptional(t *testing.T) {
	in := nameIn{Name: "kept"}
	if err := DecodeOptional(httptest.NewRequest("POST", "/x", nil), &in); err != nil || in.Name != "kept" {
		t.Fatalf("no body: %v %+v", err, in)
	}
	if err := DecodeOptional(httptest.NewRequest("POST", "/x", strings.NewReader(`{"name":"new"}`)), &in); err != nil || in.Name != "new" {
		t.Fatalf("body: %v %+v", err, in)
	}
	r := httptest.NewRequest("POST", "/x", strings.NewReader(""))
	r.ContentLength = -1 // a body of unknown length is decoded: empty, it is refused as Decode refuses it
	if err := DecodeOptional(r, &in); !apperr.HasCode(err, "invalid_json") {
		t.Fatalf("unknown length: %v", err)
	}
}

func TestReplyAndDone(t *testing.T) {
	boom := errors.New("boom")
	w := httptest.NewRecorder()
	if err := Reply(w, thing{Name: "a"}, boom); err != boom || w.Body.Len() != 0 {
		t.Fatalf("Reply with an error wrote %q (%v)", w.Body.String(), err)
	}
	if err := ReplyStatus(w, http.StatusCreated, 1, boom); err != boom {
		t.Fatalf("ReplyStatus: %v", err)
	}
	if err := Done(w, boom); err != boom || w.Code != 200 {
		t.Fatalf("Done: %v %d", err, w.Code)
	}
	w = httptest.NewRecorder()
	_ = ReplyStatus(w, http.StatusAccepted, map[string]int{"n": 1}, nil)
	wantJSON(t, w, 202, `{"n":1}`)
	w = httptest.NewRecorder()
	_ = Done(w, nil)
	if w.Code != 204 {
		t.Fatalf("Done: %d", w.Code)
	}
}

func TestAfter(t *testing.T) {
	if c, err := After[posCursor](""); err != nil || c != nil {
		t.Fatalf("no cursor: %v %v", c, err)
	}
	if c, err := After[posCursor](EncodeCursor(posCursor{N: 4})); err != nil || c == nil || c.N != 4 {
		t.Fatalf("cursor: %v %v", c, err)
	}
	if _, err := After[posCursor]("!!"); !apperr.HasCode(err, "invalid_cursor") {
		t.Fatalf("malformed: %v", err)
	}
}

func TestReplyPage(t *testing.T) {
	key := func(i int) posCursor { return posCursor{N: i} }
	w := httptest.NewRecorder()
	_ = ReplyPage(w, []int{1, 2, 3}, 2, nil, key)
	wantJSON(t, w, 200, `{"data":[1,2],"next_cursor":"`+EncodeCursor(posCursor{N: 2})+`"}`)
	w = httptest.NewRecorder()
	_ = ReplyPage(w, []int(nil), 2, nil, key)
	wantJSON(t, w, 200, `{"data":[],"next_cursor":null}`)
	boom := errors.New("boom")
	w = httptest.NewRecorder()
	if err := ReplyPage(w, []int{1}, 2, boom, key); err != boom || w.Body.Len() != 0 {
		t.Fatalf("ReplyPage with an error wrote %q (%v)", w.Body.String(), err)
	}
}

func TestCreatedUnless(t *testing.T) {
	if CreatedUnless(false) != http.StatusCreated || CreatedUnless(true) != http.StatusOK {
		t.Fatalf("CreatedUnless: %d %d", CreatedUnless(false), CreatedUnless(true))
	}
}

func TestApplyIDOptionalTakesNoBody(t *testing.T) {
	id := uuid.New()
	revoke := func(_ context.Context, _, id uuid.UUID, in Reason) (thing, error) {
		return thing{ID: id, Name: in.Reason}, nil
	}
	h := func(w http.ResponseWriter, r *http.Request) error {
		return ApplyIDOptional(w, r, http.StatusAccepted, revoke)
	}
	wantProblem(t, serve(handleReq("POST", "/x", `{"bad":1}`, uuid.Nil, true, "nope"), h), 403, "tenant_required")
	wantProblem(t, serve(handleReq("POST", "/x", `{"bad":1}`, handleTenant, true, "nope"), h), 400, "validation_failed/id:invalid_id")
	wantProblem(t, serve(handleReq("POST", "/x", `{"bad":1}`, handleTenant, true, id.String()), h), 400, "validation_failed/bad:unknown_field")
	wantJSON(t, serve(handleReq("POST", "/x", "", handleTenant, true, id.String()), h), 202, `{"id":"`+id.String()+`","name":""}`)
	wantJSON(t, serve(handleReq("POST", "/x", `{"reason":"dup"}`, handleTenant, true, id.String()), h), 202,
		`{"id":"`+id.String()+`","name":"dup"}`)
}

func TestTenantPage(t *testing.T) {
	r := handleReq("GET", "/x?limit=0", "", uuid.Nil, true, "")
	if _, _, _, err := TenantPage(r); !apperr.HasCode(err, "tenant_required") { // the tenant before the page
		t.Fatalf("no tenant: %v", err)
	}
	if _, _, _, err := TenantPage(handleReq("GET", "/x?limit=0", "", handleTenant, true, "")); err == nil {
		t.Fatal("limit 0 accepted")
	}
	tid, limit, cursor, err := TenantPage(handleReq("GET", "/x?limit=7&cursor=abc", "", handleTenant, true, ""))
	if err != nil || tid != handleTenant || limit != 7 || cursor != "abc" {
		t.Fatalf("page: %v %d %q %v", tid, limit, cursor, err)
	}
}

func TestTenantAndParam(t *testing.T) {
	oid := uuid.New()
	r := handleReq("GET", "/x", "", handleTenant, true, "")
	chi.RouteContext(r.Context()).URLParams.Add("order_id", oid.String())
	tid, got, err := TenantAndParam(r, "order_id")
	if err != nil || tid != handleTenant || got != oid {
		t.Fatalf("read: %v %v %v", tid, got, err)
	}
	if _, _, err := TenantAndParam(r, "id"); !apperr.HasCode(err, "validation_failed") { // no {id} in this route
		t.Fatalf("missing parameter: %v", err)
	}
	r = handleReq("GET", "/x", "", uuid.Nil, true, "")
	if _, _, err := TenantAndParam(r, "order_id"); !apperr.HasCode(err, "tenant_required") {
		t.Fatalf("no tenant: %v", err)
	}
}

func TestTenantAndQuery(t *testing.T) {
	pid := uuid.New()
	r := handleReq("GET", "/x?product_id="+pid.String()+"&archived=true&limit=7", "", handleTenant, true, "")
	if tid, v, err := TenantAndQueryUUID(r, "product_id"); err != nil || tid != handleTenant || v == nil || *v != pid {
		t.Fatalf("uuid: %v %v %v", tid, v, err)
	}
	if tid, v, err := TenantAndQueryBool(r, "archived", false); err != nil || tid != handleTenant || !v {
		t.Fatalf("bool: %v %v %v", tid, v, err)
	}
	if tid, v, err := TenantAndQueryInt(r, "limit", 50); err != nil || tid != handleTenant || v != 7 {
		t.Fatalf("int: %v %v %v", tid, v, err)
	}
	bad := handleReq("GET", "/x?product_id=nope&archived=maybe&limit=x", "", uuid.Nil, true, "")
	for _, err := range []error{ // the tenant is read first: a request wrong in both ways is refused for the tenant
		func() error { _, _, err := TenantAndQueryUUID(bad, "product_id"); return err }(),
		func() error { _, _, err := TenantAndQueryBool(bad, "archived", false); return err }(),
		func() error { _, _, err := TenantAndQueryInt(bad, "limit", 50); return err }(),
	} {
		if !apperr.HasCode(err, "tenant_required") {
			t.Fatalf("no tenant: %v", err)
		}
	}
	bad = handleReq("GET", "/x?product_id=nope&archived=maybe&limit=x", "", handleTenant, true, "")
	if _, _, err := TenantAndQueryUUID(bad, "product_id"); err == nil {
		t.Fatal("a malformed uuid was read")
	}
	if _, _, err := TenantAndQueryBool(bad, "archived", false); err == nil {
		t.Fatal("a malformed bool was read")
	}
	if _, _, err := TenantAndQueryInt(bad, "limit", 50); err == nil {
		t.Fatal("a malformed int was read")
	}
}

func TestTenantAndBody(t *testing.T) {
	var in nameIn
	if _, err := TenantAndBody(handleReq("POST", "/x", `{"bad":1}`, uuid.Nil, true, ""), &in); !apperr.HasCode(err, "tenant_required") {
		t.Fatalf("no tenant: %v", err) // the tenant before the body
	}
	if _, err := TenantAndBody(handleReq("POST", "/x", `{"bad":1}`, handleTenant, true, ""), &in); !apperr.HasCode(err, "validation_failed") {
		t.Fatalf("unknown field: %v", err)
	}
	tid, err := TenantAndBody(handleReq("POST", "/x", `{"name":"a"}`, handleTenant, true, ""), &in)
	if err != nil || tid != handleTenant || in.Name != "a" {
		t.Fatalf("read: %v %+v %v", tid, in, err)
	}
	id := uuid.New()
	if _, _, err := TenantIDAndBody(handleReq("POST", "/x", `{"bad":1}`, handleTenant, true, "nope"), &in); !apperr.HasCode(err, "validation_failed") {
		t.Fatalf("bad id first: %v", err)
	}
	tid, got, err := TenantIDAndBody(handleReq("POST", "/x", `{"name":"b"}`, handleTenant, true, id.String()), &in)
	if err != nil || tid != handleTenant || got != id || in.Name != "b" {
		t.Fatalf("read with id: %v %v %+v %v", tid, got, in, err)
	}
}

func TestTenantIDAndOptionalBody(t *testing.T) {
	id := uuid.New()
	in := nameIn{Name: "kept"}
	tid, got, err := TenantIDAndOptionalBody(handleReq("POST", "/x", "", handleTenant, true, id.String()), &in)
	if err != nil || tid != handleTenant || got != id || in.Name != "kept" {
		t.Fatalf("no body: %v %v %+v %v", tid, got, in, err)
	}
	if _, _, err := TenantIDAndOptionalBody(handleReq("POST", "/x", `{"name":"new"}`, handleTenant, true, id.String()), &in); err != nil || in.Name != "new" {
		t.Fatalf("body: %+v %v", in, err)
	}
	if _, _, err := TenantIDAndOptionalBody(handleReq("POST", "/x", `{"bad":1}`, uuid.Nil, true, id.String()), &in); !apperr.HasCode(err, "tenant_required") {
		t.Fatalf("no tenant: %v", err)
	}
}

func TestTenantAndReadsTheTenantFirst(t *testing.T) {
	read := func(_ context.Context, tid uuid.UUID) (string, error) { return "settings of " + tid.String(), nil }
	tid, v, err := TenantAnd(handleReq("GET", "/x", "", handleTenant, true, ""), read)
	if err != nil || tid != handleTenant || v != "settings of "+handleTenant.String() {
		t.Fatalf("%v %q %v", tid, v, err)
	}
	called := false
	if _, _, err := TenantAnd(handleReq("GET", "/x", "", uuid.Nil, true, ""), func(context.Context, uuid.UUID) (string, error) {
		called = true
		return "", nil
	}); !apperr.HasCode(err, "tenant_required") || called {
		t.Fatalf("no tenant: %v (read called %v)", err, called)
	}
	failed := errors.New("settings unreadable")
	if _, _, err := TenantAnd(handleReq("GET", "/x", "", handleTenant, true, ""), func(context.Context, uuid.UUID) (int, error) { return 0, failed }); err != failed {
		t.Fatalf("read error: %v", err)
	}
}
