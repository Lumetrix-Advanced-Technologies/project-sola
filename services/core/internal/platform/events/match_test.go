package events

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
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

type recordingBus struct{ got []Event }

func (b *recordingBus) PublishTx(_ context.Context, _ pgx.Tx, e Event) error {
	b.got = append(b.got, e)
	return nil
}

func TestPublishBuildsTheEvent(t *testing.T) {
	bus := &recordingBus{}
	tid := uuid.New()
	must.NoErr(t, Publish(context.Background(), bus, nil, tid, "stock.level.changed", "p-1", map[string]int{"qty": 3}))
	if len(bus.got) != 1 {
		t.Fatalf("published %d", len(bus.got))
	}
	e := bus.got[0]
	if e.TenantID != tid || e.Type != "stock.level.changed" || e.Subject != "p-1" || e.Source != "stock" || string(e.Data) != `{"qty":3}` {
		t.Fatalf("event %+v", e)
	}
	if err := Publish(context.Background(), bus, nil, tid, "Not A Type", "", nil); err == nil || len(bus.got) != 1 {
		t.Fatalf("an invalid type was published: %v", err)
	}
}
