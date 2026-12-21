package events

import (
	"testing"

	"github.com/google/uuid"
)

func TestMatchType(t *testing.T) {
	cases := []struct {
		p, t string
		want bool
	}{
		{"sales.order.confirmed", "sales.order.confirmed", true},
		{"sales.order.*", "sales.order.confirmed", true},
		{"sales.*.confirmed", "sales.order.confirmed", true},
		{"sales.>", "sales.order.confirmed", true},
		{">", "books.invoice.issued", true},
		{"sales.order.*", "sales.order", false},
		{"sales.order.*", "sales.order.line.added", false},
		{"sales.>", "books.invoice.issued", false},
		{"sales.order.confirmed", "sales.order.cancelled", false},
	}
	for _, c := range cases {
		if got := MatchType(c.p, c.t); got != c.want {
			t.Errorf("MatchType(%q, %q) = %v", c.p, c.t, got)
		}
	}
	for typ, want := range map[string]bool{"sales.order.confirmed": true, "shield.assessment.completed": true,
		"sales.order": false, "Sales.order.confirmed": false, "sales..x": false, "identity.api_key.created": true} {
		if ValidType(typ) != want {
			t.Errorf("ValidType(%q) != %v", typ, want)
		}
	}
}

func TestNewEvent(t *testing.T) {
	tid := uuid.New()
	e, err := New(tid, "sales.order.confirmed", "o1", map[string]int{"n": 1})
	if err != nil || e.Type != "sales.order.confirmed" || e.TenantID != tid || string(e.Data) != `{"n":1}` {
		t.Fatalf("%+v %v", e, err)
	}
	if e.NATSSubject() != "owletly.sales.order.confirmed" {
		t.Fatal(e.NATSSubject())
	}
	if _, err := New(tid, "bad", "", nil); err == nil {
		t.Fatal("invalid type accepted")
	}
}
