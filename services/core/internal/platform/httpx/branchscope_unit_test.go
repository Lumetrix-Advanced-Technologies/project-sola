package httpx

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

func forbidden(t *testing.T, err error, meta string) {
	t.Helper()
	e := apperr.From(err)
	if e == nil || e.Status() != 403 || e.Code != "branch_forbidden" {
		t.Fatalf("err = %v, want 403 branch_forbidden", err)
	}
	if meta != "" {
		if _, ok := e.Meta[meta]; !ok {
			t.Fatalf("problem meta lacks %s: %v", meta, e.Meta)
		}
	}
}

// Public beta, track B2: the one helper every branch-aware surface applies. Unscoped callers (no principal, nil
// ids) see everything; scoped callers see their branches, get 403 branch_forbidden elsewhere, and single-branch
// figures pick the lone branch or ask for one.
func TestBranchScope(t *testing.T) {
	a, b, c := uuid.New(), uuid.New(), uuid.New()

	// unscoped: the zero value, a nil slice, a context without a principal, an owner's principal
	for name, s := range map[string]BranchScope{"zero": {}, "nil": ScopeBranches(nil), "no principal": BranchScopeFrom(context.Background()),
		"owner": Principal{Roles: []string{"owner"}}.BranchScope()} {
		if !s.Unscoped() || !s.Allows(c) || s.Check(c) != nil || s.IDs() != nil || s.RequireUnscoped("x") != nil {
			t.Errorf("%s: not unscoped", name)
		}
		if ids, err := s.Narrow(nil); ids != nil || err != nil {
			t.Errorf("%s: Narrow(nil) = %v, %v", name, ids, err)
		}
		if ids, err := s.Narrow(&c); err != nil || len(ids) != 1 || ids[0] != c {
			t.Errorf("%s: Narrow(c) = %v, %v", name, ids, err)
		}
		if one, err := s.One(nil); one != nil || err != nil {
			t.Errorf("%s: One(nil) = %v, %v", name, one, err)
		}
	}

	// scoped to a and b, through the principal in the context
	ctx := WithPrincipal(context.Background(), Principal{BranchIDs: []uuid.UUID{a, b}})
	s := BranchScopeFrom(ctx)
	if s.Unscoped() || !s.Allows(a) || !s.Allows(b) || s.Allows(c) || len(s.IDs()) != 2 {
		t.Fatalf("scope = %+v", s)
	}
	must.NoErr(t, s.Check(a))
	forbidden(t, s.Check(c), "branch_id")
	if ids, err := s.Narrow(nil); err != nil || len(ids) != 2 {
		t.Fatalf("Narrow(nil) = %v, %v", ids, err)
	}
	if ids, err := s.Narrow(&b); err != nil || len(ids) != 1 || ids[0] != b {
		t.Fatalf("Narrow(b) = %v, %v", ids, err)
	}
	_, err := s.Narrow(&c)
	forbidden(t, err, "branch_id")
	_, err = s.One(nil)
	forbidden(t, err, "branch_ids") // several branches: name one
	if one, err := s.One(&a); err != nil || one == nil || *one != a {
		t.Fatalf("One(a) = %v, %v", one, err)
	}
	_, err = s.One(&c)
	forbidden(t, err, "branch_id")
	forbidden(t, s.RequireUnscoped("the balance sheet"), "")

	// scoped to one branch: single-branch figures pick it
	one := ScopeBranches([]uuid.UUID{a})
	if got, err := one.One(nil); err != nil || got == nil || *got != a {
		t.Fatalf("One(nil) of a single branch = %v, %v", got, err)
	}

	// scoped to nothing (a key whose creator lost every branch): nothing is allowed, lists are refused
	none := ScopeBranches([]uuid.UUID{})
	if none.Unscoped() || none.Allows(a) {
		t.Fatal("an empty scope allows a branch")
	}
	_, err = none.Narrow(nil)
	forbidden(t, err, "")
	_, err = none.One(nil)
	forbidden(t, err, "")

	// the scope is a copy: the caller's slice cannot change it afterwards
	src := []uuid.UUID{a}
	s2 := ScopeBranches(src)
	src[0] = c
	if !s2.Allows(a) || s2.Allows(c) {
		t.Fatal("ScopeBranches shares the caller's slice")
	}
}
