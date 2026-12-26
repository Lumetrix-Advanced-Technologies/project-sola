package contracts

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/ports"
)

type brandLinks struct {
	Links
	m   PublicMerchant
	err error
}

func (b brandLinks) PublicMerchant(context.Context, uuid.UUID) (PublicMerchant, error) {
	return b.m, b.err
}

type namedWorkspace struct {
	Workspace
	name string
}

func (w namedWorkspace) Profile(context.Context, uuid.UUID) (WorkspaceProfile, error) {
	return WorkspaceProfile{Name: w.name}, nil
}

func TestMerchantOf(t *testing.T) {
	ctx, tid := context.Background(), uuid.New()
	var warned []error
	warn := func(err error) { warned = append(warned, err) }
	reg := ports.NewRegistry()
	if got := MerchantOf(ctx, reg, tid, warn); got != FallbackMerchant("") || len(warned) != 0 {
		t.Fatalf("neither checkout nor identity: %+v %v", got, warned)
	}
	ports.Provide[Workspace](reg, namedWorkspace{name: "Dhaka Threads"})
	brand := PublicMerchant{Name: "Dhaka Threads Ltd.", Initials: "DT"}
	ports.Provide[Links](reg, brandLinks{m: brand})
	if got := MerchantOf(ctx, reg, tid, warn); got != brand || len(warned) != 0 {
		t.Fatalf("checkout's header: %+v %v", got, warned)
	}
	boom := errors.New("boom")
	ports.Replace[Links](reg, brandLinks{err: boom})
	if got := MerchantOf(ctx, reg, tid, warn); got != FallbackMerchant("Dhaka Threads") || len(warned) != 1 || warned[0] != boom {
		t.Fatalf("checkout failing: %+v %v", got, warned)
	}
}
