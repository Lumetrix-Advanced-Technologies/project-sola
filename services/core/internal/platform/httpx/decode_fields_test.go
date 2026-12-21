package httpx

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// opt is a PATCH wrapper like play.Opt / crm.Optional: it decodes itself and hands the value on.
type opt[T any] struct {
	Set bool
	Val T
}

func (o *opt[T]) UnmarshalJSON(b []byte) error { o.Set = true; return json.Unmarshal(b, &o.Val) }

// selfDecoded decodes itself through an inner struct, like crm.ActivityInput.
type selfDecoded struct {
	UserID *uuid.UUID `json:"user_id"`
	Note   string     `json:"note"`
}

func (s *selfDecoded) UnmarshalJSON(b []byte) error {
	type plain selfDecoded
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	*s = selfDecoded(p)
	return nil
}

type audited struct {
	By uuid.UUID `json:"by_id"`
}

// moveInput mirrors stock.OperationInput (POST /v1/stock/moves): required product ids, optional warehouse ids.
type moveInput struct {
	audited
	Kind  string `json:"kind"`
	Lines []struct {
		ProductID   uuid.UUID  `json:"product_id"`
		WarehouseID *uuid.UUID `json:"warehouse_id,omitempty"`
		Qty         int        `json:"qty"`
	} `json:"lines"`
	TagIDs   []uuid.UUID          `json:"tag_ids"`
	PerStore map[uuid.UUID]int    `json:"per_store"`
	OwnerID  opt[uuid.UUID]       `json:"owner_id"`
	At       *time.Time           `json:"at"`
	Activity *selfDecoded         `json:"activity"`
	Extra    map[string]uuid.UUID `json:"extra"`
	ParentID uuid.UUID            `json:"parent_id,omitempty"`
	AltIDs   []*uuid.UUID         `json:"alt_ids"`
	Pair     [2]uuid.UUID         `json:"pair"`
}

// BUG-1040: an id the uuid type refuses was answered 400 invalid_json "invalid UUID length: 0", naming no field.
func TestDecodeNamesTheFieldOfARefusedValue(t *testing.T) {
	good := uuid.New().String()
	for _, tc := range []struct {
		name, body string
		want       []string // field code (message part)
	}{
		{"an empty optional id", `{"lines":[{"product_id":"` + good + `","warehouse_id":""}]}`,
			[]string{"lines[0].warehouse_id invalid_id (is empty: send an id (a UUID), or leave the field out when there is none)"}},
		{"an empty required id", `{"lines":[{"product_id":"","qty":1}]}`, []string{"lines[0].product_id required (is required)"}},
		{"not an id", `{"lines":[{"product_id":"` + good + `"},{"product_id":"abc"}]}`,
			[]string{"lines[1].product_id invalid_id (is not a valid id (a UUID))"}},
		{"every refused value, in the order sent", `{"tag_ids":["` + good + `",""],"lines":[{"product_id":"","warehouse_id":"x"}]}`,
			[]string{"tag_ids[1] invalid_id (is not a valid id", "lines[0].product_id required", "lines[0].warehouse_id invalid_id"}},
		// encoding/json reads a repeated member each time and stops at the first it refuses
		{"a repeated member, the refused one first", `{"lines":[{"product_id":"","product_id":"` + good + `"}]}`,
			[]string{"lines[0].product_id required"}},
		// Decode reads the first JSON value only: what follows does not hide the field
		{"a second JSON value after the refused one", `{"lines":[{"product_id":""}]} {"kind":"x"}`,
			[]string{"lines[0].product_id required"}},
		{"an escaped member name", `{"lines":[{"product_\u0069d":"x"}]}`, []string{"lines[0].product_id invalid_id"}},
		{"a fixed-size array keeps its first elements", `{"pair":["` + good + `","","nope"]}`, []string{"pair[1] invalid_id"}},
		{"a long map key is cut", `{"per_store":{"` + strings.Repeat("k", 200) + `":1}}`,
			[]string{`per_store invalid_id (key "` + strings.Repeat("k", maxKeyShown) + `…" is not`}},
		{"a promoted field and a member in another case", `{"BY_ID":"nope"}`, []string{"by_id invalid_id"}},
		{"a map keyed by id", `{"per_store":{"` + good + `":1,"shop-1":2}}`, []string{`per_store invalid_id (key "shop-1" is not a valid id`}},
		{"a map of ids", `{"extra":{"a":"","b":"` + good + `"}}`, []string{"extra.a invalid_id (is not a valid id"}},
		{"a wrapper", `{"owner_id":""}`, []string{"owner_id invalid_id (is empty"}},
		{"an id the struct says may be left out", `{"parent_id":""}`, []string{"parent_id invalid_id (is empty"}},
		{"an element behind a pointer", `{"alt_ids":[null,""]}`, []string{"alt_ids[1] invalid_id (is not a valid id"}},
		{"a time", `{"at":"yesterday"}`, []string{"at invalid_time (RFC 3339"}},
		{"a struct that decodes itself", `{"activity":{"note":"n","user_id":"u-1"}}`, []string{"activity.user_id invalid_id"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for via, decode := range map[string]func(*moveInput) error{
				"Decode": func(v *moveInput) error {
					return Decode(httptest.NewRequest("POST", "/", strings.NewReader(tc.body)), v)
				},
				"DecodeBytes": func(v *moveInput) error { return DecodeBytes([]byte(tc.body), v) },
			} {
				var v moveInput
				ae, ok := apperr.As(decode(&v))
				if !ok || ae.Status() != 400 || ae.Code != "validation_failed" {
					t.Fatalf("%s: %v, want 400 validation_failed", via, ae)
				}
				var got []string
				for _, f := range ae.Fields {
					got = append(got, fmt.Sprintf("%s %s (%s)", f.Field, f.Code, f.Message))
				}
				if len(got) != len(tc.want) {
					t.Fatalf("%s: fields %q, want %q", via, got, tc.want)
				}
				for i, w := range tc.want {
					if !strings.HasPrefix(got[i], w) {
						t.Errorf("%s: field %d %q, want %q", via, i, got[i], w)
					}
				}
			}
		})
	}

	// a valid body still decodes; null and absent optional ids are fine
	var v moveInput
	body := `{"kind":"receipt","lines":[{"product_id":"` + good + `","warehouse_id":null,"qty":2}],"tag_ids":["` + good + `"],` +
		`"per_store":{"` + good + `":3},"owner_id":"` + good + `","at":"2026-12-18T09:30:00+06:00","activity":{"user_id":null}}`
	if err := DecodeBytes([]byte(body), &v); err != nil || v.Lines[0].ProductID.String() != good || v.Lines[0].WarehouseID != nil ||
		!v.OwnerID.Set || len(v.PerStore) != 1 {
		t.Fatalf("valid body: %v %+v", err, v)
	}

	// one answer lists at most maxValueErrors fields
	lines := strings.TrimSuffix(strings.Repeat(`{"product_id":""},`, maxValueErrors+5), ",")
	if ae, _ := apperr.As(DecodeBytes([]byte(`{"lines":[`+lines+`]}`), &v)); ae == nil || len(ae.Fields) != maxValueErrors {
		t.Fatalf("a body with %d empty ids: %v", maxValueErrors+5, ae)
	}

	// a wrong JSON type keeps its own answer, its path written like the others
	ae, _ := apperr.As(DecodeBytes([]byte(`{"lines":[{"product_id":"`+good+`"},{"qty":"two"}]}`), &v))
	if ae == nil || ae.Code != "validation_failed" || len(ae.Fields) != 1 || ae.Fields[0].Field != "lines[1].qty" ||
		ae.Fields[0].Code != "invalid_type" {
		t.Fatalf("wrong type: %+v", ae)
	}
	// a body its type refuses as a whole, without a field to name, stays a body-level problem
	var bad badBody
	if ae, _ := apperr.As(DecodeBytes([]byte(`{"a":1}`), &bad)); ae == nil || ae.Code != "invalid_json" || len(ae.Fields) != 0 {
		t.Fatalf("a body its type refuses: %+v", ae)
	}
	// and an id refused where the walk finds no field (a type decoding ids its own way) still says it was an id
	var ids idsAsText
	if ae, _ := apperr.As(DecodeBytes([]byte(`"a,b"`), &ids)); ae == nil || ae.Code != "validation_failed" ||
		!slices.ContainsFunc(ae.Fields, func(f apperr.FieldError) bool { return f.Field == "$" && f.Code == "invalid_id" }) {
		t.Fatalf("an id refused at the root: %+v", ae)
	}
}

// eofCode refuses every value with io.ErrUnexpectedEOF, as a parser of its own text might.
type eofCode struct{}

func (*eofCode) UnmarshalText([]byte) error { return io.ErrUnexpectedEOF }

// BUG-1040 (review): json.Decoder answers a body cut short with io.ErrUnexpectedEOF, which fell through to the walk,
// and the walk named the refused values it passed before the cut: `{"lines":[{"product_id":""` was answered
// lines[0].product_id required instead of invalid_json. An incomplete body is answered as one.
func TestDecodeAnswersACutBodyAsIncomplete(t *testing.T) {
	refused := strings.Repeat(`{"product_id":""},`, maxValueErrors+5) // more than one answer lists: the walk stops before the cut
	for _, body := range []string{
		`{"lines":[{"product_id":""`,
		`{"lines":[{"product_id":"x"}],"kind":`,
		`{"lines":[{"product_id":"","warehouse_id":"x"},`,
		`{"owner_id":"","at":"yesterday"`,
		`{"lines":[` + refused,
	} {
		for via, decode := range map[string]func(*moveInput) error{
			"Decode": func(v *moveInput) error {
				return Decode(httptest.NewRequest("POST", "/", strings.NewReader(body)), v)
			},
			"DecodeBytes": func(v *moveInput) error { return DecodeBytes([]byte(body), v) },
		} {
			var v moveInput
			ae, _ := apperr.As(decode(&v))
			if ae == nil || ae.Status() != 400 || ae.Code != "invalid_json" || len(ae.Fields) != 0 ||
				!strings.Contains(ae.Message, "incomplete") {
				t.Fatalf("%s %.60q: %+v, want 400 invalid_json (incomplete)", via, body, ae)
			}
		}
	}

	// a body cut short in transit (fewer bytes than its Content-Length) is incomplete too, even when what came is JSON
	r := httptest.NewRequest("POST", "/", io.MultiReader(strings.NewReader(`{"lines":[{"product_id":""}]}`),
		iotest.ErrReader(io.ErrUnexpectedEOF)))
	var v moveInput
	if ae, _ := apperr.As(Decode(r, &v)); ae == nil || ae.Code != "invalid_json" || !strings.Contains(ae.Message, "incomplete") {
		t.Fatalf("a body cut in transit: %+v", ae)
	}

	// a complete body whose type refuses a value with io.ErrUnexpectedEOF is not cut: the field is named
	var c struct {
		Code eofCode `json:"code"`
	}
	ae, _ := apperr.As(DecodeBytes([]byte(`{"code":"ab"}`), &c))
	if ae == nil || ae.Code != "validation_failed" || len(ae.Fields) != 1 || ae.Fields[0].Field != "code" ||
		ae.Fields[0].Code != "invalid" {
		t.Fatalf("a complete body refused with io.ErrUnexpectedEOF: %+v", ae)
	}
}

// badBody refuses every body.
type badBody struct{}

func (*badBody) UnmarshalJSON([]byte) error { return fmt.Errorf("no") }

// idsAsText is a comma-separated list of ids.
type idsAsText []uuid.UUID

func (l *idsAsText) UnmarshalText(b []byte) error {
	for s := range strings.SplitSeq(string(b), ",") {
		id, err := uuid.Parse(s)
		if err != nil {
			return err
		}
		*l = append(*l, id)
	}
	return nil
}

func TestIndexPath(t *testing.T) {
	for in, want := range map[string]string{"": "", "name": "name", "lines.0.qty": "lines[0].qty", "a.12.b.3": "a[12].b[3]",
		"0": "0", "v2.name": "v2.name"} {
		if got := indexPath(in); got != want {
			t.Errorf("indexPath(%q) = %q, want %q", in, got, want)
		}
	}
}

// productTree mirrors stock.ProductInput (POST /v1/stock/products, addVariant): a type that contains itself.
type productTree struct {
	Name       string        `json:"name"`
	CategoryID *uuid.UUID    `json:"category_id,omitempty"`
	Variants   []productTree `json:"variants,omitempty"`
}

// deepProducts nests a product levels variants deep, the innermost with a name of size bytes and a refused id.
func deepProducts(levels, size int) []byte {
	inner := `{"name":"` + strings.Repeat("n", size) + `","category_id":"x"}`
	return []byte(strings.Repeat(`{"variants":[`, levels) + inner + strings.Repeat(`]}`, levels))
}

// BUG-1040 (review): finding the field re-parsed and copied every nested value at every level, O(size × depth): a
// 1 MiB body nested 600 variants deep took 1.4 s and 1.2 GiB, and the JSON nesting limit (10000) allowed ~10 GiB from
// one request. The walk reads the body once and names fields at most maxWalkDepth containers deep.
func TestDecodeFieldWalkReadsTheBodyOnce(t *testing.T) {
	// within the bound the field is named (each level is an object and an array)
	levels := maxWalkDepth/2 - 1
	var v productTree
	ae, _ := apperr.As(DecodeBytes(deepProducts(levels, 8), &v))
	want := strings.Repeat("variants[0].", levels) + "category_id"
	if ae == nil || ae.Code != "validation_failed" || len(ae.Fields) != 1 || ae.Fields[0].Field != want ||
		ae.Fields[0].Code != "invalid_id" {
		t.Fatalf("%d levels: %+v, want %s invalid_id", levels, ae, want)
	}

	// deeper, up to the 1 MiB cap and the JSON nesting limit: no field is named, nothing is copied, the time is the
	// time to read the body once, and the request gets the $-level answer
	for _, levels := range []int{maxWalkDepth, 600, 4900} {
		body := deepProducts(levels, MaxBodyBytes-levels*15-64)
		if len(body) > MaxBodyBytes {
			t.Fatalf("%d levels: body of %d bytes", levels, len(body))
		}
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		start := time.Now()
		fes := valueErrors(body, &v)
		took := time.Since(start)
		runtime.ReadMemStats(&after)
		if len(fes) != 0 {
			t.Fatalf("%d levels: named %+v beyond the walk's depth", levels, fes)
		}
		alloc := after.TotalAlloc - before.TotalAlloc
		if alloc > 256<<10 || took > 2*time.Second {
			t.Fatalf("%d levels: the walk allocated %d bytes in %v, want a single pass", levels, alloc, took)
		}
		t.Logf("%d levels, %d bytes: the walk allocated %d bytes in %v", levels, len(body), alloc, took)
		ae, _ := apperr.As(DecodeBytes(body, &v))
		if ae == nil || ae.Code != "validation_failed" || len(ae.Fields) != 1 || ae.Fields[0].Field != "$" ||
			ae.Fields[0].Code != "invalid_id" {
			t.Fatalf("%d levels: %+v, want $ invalid_id", levels, ae)
		}
	}

	// a wide body is read once too: the refused id after 20000 good ones is found
	ids := strings.TrimSuffix(strings.Repeat(`"`+uuid.NewString()+`",`, 20000), ",")
	var m moveInput
	ae, _ = apperr.As(DecodeBytes([]byte(`{"tag_ids":[`+ids+`,"x"]}`), &m))
	if ae == nil || len(ae.Fields) != 1 || ae.Fields[0].Field != "tag_ids[20000]" {
		t.Fatalf("a wide body: %+v", ae)
	}
}

// The walk reads only what encoding/json has already parsed, but it must stop, never panic, on any bytes, and it names
// nothing in a body that ends before its value does (BUG-1040 review).
func TestValueErrorsOnBrokenBodies(t *testing.T) {
	good := uuid.NewString()
	body := `{"BY_ID":"","lines":[{"product_id":"x","warehouse_id":"","qty":1}],"tag_ids":["` + good + `","\"\\"],` +
		`"per_store":{"k\u00e9y":1},"owner_id":"","activity":{"user_id":"u"},"extra":{"a":null},"pair":["",""]}`
	var whole moveInput
	if n := len(valueErrors([]byte(body), &whole)); n < 8 {
		t.Fatalf("the whole body: %d errors, want its 8 or more refused values", n)
	}
	for i := range len(body) + 1 {
		for _, b := range []string{body[:i], body[:i] + "}", body[i:], strings.Repeat("[", i) + `"x"`} {
			var v moveInput
			if fes := valueErrors([]byte(b), &v); len(fes) > maxValueErrors {
				t.Fatalf("%q: %d errors", b, len(fes))
			}
		}
		if i < len(body) {
			var v moveInput
			if fes := valueErrors([]byte(body[:i]), &v); len(fes) != 0 || !endsEarly([]byte(body[:i])) {
				t.Fatalf("%q, cut short: named %+v", body[:i], fes)
			}
		}
	}
}
