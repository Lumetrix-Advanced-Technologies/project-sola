package ports_test

import (
	"testing"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

type greeter interface{ Greet() string }

type plain struct{}

func (plain) Greet() string { return "hi" }

type loud struct{ inner greeter }

func (l loud) Greet() string { return l.inner.Greet() + "!" }

// Regression (UI review 2026-12-01): ops wrapped identity's authenticator with
// Replace, so GET /ops/v1/system listed the provider as "replace".
func TestDecorateKeepsProviderAndRecordsDecorator(t *testing.T) {
	r := ports.NewRegistry()
	if err := ports.Decorate(r, "ops", func(g greeter) greeter { return loud{g} }); !apperr.HasCode(err, "port_unavailable") {
		t.Fatalf("decorate before provide: %v", err)
	}
	ports.ProvideAs[greeter](r, "identity", plain{})
	must.NoErr(t, ports.Decorate(r, "ops", func(g greeter) greeter { return loud{g} }))
	g, err := ports.Get[greeter](r)
	if err != nil || g.Greet() != "hi!" {
		t.Fatalf("decorated impl: %v %v", g, err)
	}
	list := r.List()
	if len(list) != 1 || list[0].Provider != "identity" || len(list[0].DecoratedBy) != 1 || list[0].DecoratedBy[0] != "ops" {
		t.Fatalf("list = %+v", list)
	}
}
