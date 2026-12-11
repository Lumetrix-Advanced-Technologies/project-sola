package identity_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/taxpack"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// fakeTaxRegimes is books' contracts.TaxRegimes as identity sees it.
type fakeTaxRegimes struct{ bin string }

func (f fakeTaxRegimes) Workspace(_ context.Context, tid uuid.UUID) (contracts.WorkspaceTax, error) {
	return contracts.WorkspaceTax{TenantID: tid, Country: "BD", RegistrationID: f.bin}, nil
}
func (f fakeTaxRegimes) Registry(context.Context, uuid.UUID) (*taxpack.Registry, error) {
	return taxpack.Builtin(), nil
}

// One company BIN field (founders' P3-13 clean-up 3, D-1098): books keeps it; identity shows it and refuses a
// different value.
func TestCompanyBINComesFromBooks(t *testing.T) {
	env := seeded(t)
	owner := login(t, env, "owner@dhakathreads.test", pw)
	// without books: identity's own field, as before
	testkit.Status(t, env.Do(t, "PATCH", "/v1/identity/company", owner.AccessToken, map[string]any{"bin_vat_reg_no": "111111111"}), 200)
	ports.ProvideAs[contracts.TaxRegimes](env.Deps.Ports, "test", contracts.TaxRegimes(fakeTaxRegimes{bin: "000123456-0101"}))
	c := testkit.JSON[map[string]any](t, env.Do(t, "GET", "/v1/identity/company", owner.AccessToken, nil))
	if c["bin_vat_reg_no"] != "000123456-0101" || c["bin_source"] != "books" {
		t.Fatalf("company %v", c)
	}
	rec := env.Do(t, "PATCH", "/v1/identity/company", owner.AccessToken, map[string]any{"bin_vat_reg_no": "999999999"})
	if rec.Code != 422 || testkit.ProblemCode(rec) != "bin_managed_in_books" {
		t.Fatalf("a second BIN was written: %d %s", rec.Code, rec.Body)
	}
	// other fields (and the same BIN sent back) still save
	rec = env.Do(t, "PATCH", "/v1/identity/company", owner.AccessToken, map[string]any{"legal_name": "Dhaka Threads Ltd", "bin_vat_reg_no": "000123456-0101"})
	testkit.Status(t, rec, 200)
	if out := testkit.JSON[map[string]any](t, rec); out["legal_name"] != "Dhaka Threads Ltd" || out["bin_vat_reg_no"] != "000123456-0101" {
		t.Fatalf("patched %v", out)
	}
}
