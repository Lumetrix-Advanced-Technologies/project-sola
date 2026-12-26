package sales

import (
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// A counter return names products (B3): a product on two lines is taken from the first until it is empty, then the
// second; what is left after earlier returns bounds it; a product not on the order, or more than is left, is a field
// error; a line named twice is merged into one request.
func TestCounterReturnLines(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	l1, l2, l3 := Line{ID: uuid.New(), ProductID: a}, Line{ID: uuid.New(), ProductID: b}, Line{ID: uuid.New(), ProductID: a}
	lines := []Line{l1, l2, l3}
	left := map[uuid.UUID]qty.Qty{l1.ID: qty.Int(1), l2.ID: qty.Int(2), l3.ID: qty.Int(3)}

	got, err := counterReturnLines(lines, left, []contracts.CounterReturnLine{{ProductID: a, Qty: qty.Int(2)}, {ProductID: b, Qty: qty.Int(1)},
		{ProductID: a, Qty: qty.Int(1)}})
	must.NoErr(t, err)
	want := []returnLineRequest{{OrderLineID: l1.ID, Qty: qty.Int(1)}, {OrderLineID: l3.ID, Qty: qty.Int(2)}, {OrderLineID: l2.ID, Qty: qty.Int(1)}}
	if len(got) != len(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("line %d = %+v, want %+v (all %+v)", i, got[i], want[i], got)
		}
	}
	if left[l1.ID] != qty.Int(1) {
		t.Fatal("the caller's map was changed")
	}

	if got, err := counterReturnLines(lines, left, nil); err != nil || got != nil {
		t.Fatalf("no lines = %v %v, want every unit (nil)", got, err)
	}
	for name, req := range map[string][]contracts.CounterReturnLine{
		"exceeds_remaining": {{ProductID: a, Qty: qty.Int(5)}},
		"not_found":         {{ProductID: uuid.New(), Qty: qty.Int(1)}},
		"invalid":           {{ProductID: b, Qty: 0}},
	} {
		_, err := counterReturnLines(lines, left, req)
		fe := apperr.From(err).Fields
		if len(fe) != 1 || fe[0].Code != name {
			t.Errorf("%s: %v (%+v)", name, err, fe)
		}
	}
}
