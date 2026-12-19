package stock

import (
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// BUG-1040: POST /v1/stock/moves (createOperation decodes OperationInput with httpx.Decode) answered an unset
// warehouse id with 400 invalid_json "invalid UUID length: 0", naming no field. It names the line's field now.
func TestMoveBodyNamesTheRefusedID(t *testing.T) {
	good := uuid.NewString()
	for body, want := range map[string]apperr.FieldError{
		`{"kind":"receipt","lines":[{"product_id":"` + good + `","qty":"1","warehouse_id":""}]}`:           {Field: "lines[0].warehouse_id", Code: "invalid_id"},
		`{"kind":"receipt","lines":[{"product_id":"` + good + `","qty":"1"},{"product_id":"","qty":"1"}]}`: {Field: "lines[1].product_id", Code: "required"},
		`{"kind":"transfer","lines":[{"product_id":"` + good + `","qty":"1","to_warehouse_id":"main"}]}`:   {Field: "lines[0].to_warehouse_id", Code: "invalid_id"},
	} {
		var in OperationInput
		ae, ok := apperr.As(httpx.DecodeBytes([]byte(body), &in))
		if !ok || ae.Code != "validation_failed" || len(ae.Fields) != 1 || ae.Fields[0].Field != want.Field || ae.Fields[0].Code != want.Code {
			t.Errorf("%s: %+v, want %s %s", body, ae, want.Field, want.Code)
		}
	}
}
