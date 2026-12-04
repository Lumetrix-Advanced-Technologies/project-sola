// Package seed loads idempotent demo data (`owletly seed`): it ensures the demo
// tenant "dhaka-threads" exists (all modules enabled) and runs every module
// implementing module.Seeder for it in topological order — identity first
// (platform admin ops@owletly.local, company, demo users), then each business
// module's demo data. Running it twice changes nothing.
package seed

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/tenancy"
)

// Demo tenant.
const (
	DemoTenantSlug = "dhaka-threads"
	DemoTenantName = "Dhaka Threads Ltd."
)

// Result reports what ran.
type Result struct {
	TenantID      uuid.UUID `json:"tenant_id"`
	TenantCreated bool      `json:"tenant_created"`
	Seeded        []string  `json:"seeded"` // module ids whose Seeder ran
}

// EnsureDemoTenant returns the demo tenant, creating it when missing.
func EnsureDemoTenant(ctx context.Context, d *module.Deps) (tenancy.Tenant, bool, error) {
	t, err := d.Platform.Tenancy.TenantBySlug(ctx, DemoTenantSlug)
	if err == nil {
		return t, false, nil
	}
	if !apperr.IsNotFound(err) {
		return t, false, err
	}
	t, err = d.Platform.Tenancy.CreateTenant(ctx, tenancy.NewTenant{Slug: DemoTenantSlug, Name: DemoTenantName,
		Country: "BD", Currency: "BDT", Timezone: "Asia/Dhaka", Locale: "bn-BD", Plan: "demo"})
	if apperr.IsConflict(err) { // created concurrently
		t, err = d.Platform.Tenancy.TenantBySlug(ctx, DemoTenantSlug)
		return t, false, err
	}
	return t, err == nil, err
}

// Run seeds the demo tenant. Modules must already be initialised (Init).
func Run(ctx context.Context, d *module.Deps) (Result, error) {
	t, created, err := EnsureDemoTenant(ctx, d)
	if err != nil {
		return Result{}, fmt.Errorf("seed: demo tenant: %w", err)
	}
	res := Result{TenantID: t.ID, TenantCreated: created, Seeded: []string{}}
	for _, m := range d.Platform.Registry.Modules() {
		s, ok := m.(module.Seeder)
		if !ok {
			continue
		}
		id := m.Manifest().ID
		if err := s.Seed(ctx, d.ForModule(id), t.ID); err != nil {
			return res, fmt.Errorf("seed: module %s: %w", id, err)
		}
		res.Seeded = append(res.Seeded, id)
	}
	return res, nil
}
