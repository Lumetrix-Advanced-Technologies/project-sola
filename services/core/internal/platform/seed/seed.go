// Package seed loads idempotent demo data (`owletly seed`): it ensures the demo
// tenant "dhaka-threads" exists (all modules enabled) and runs every module
// implementing module.Seeder for it in topological order — identity first
// (platform admin ops@owletly.local, company, demo users), then each business
// module's demo data. Running it twice changes nothing.
package seed

import (
	"context"
	"errors"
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
	return runSeeders(ctx, d, t, created, nil)
}

func runSeeders(ctx context.Context, d *module.Deps, t tenancy.Tenant, created bool, skip map[string]bool) (Result, error) {
	res := Result{TenantID: t.ID, TenantCreated: created, Seeded: []string{}}
	for _, m := range d.Platform.Registry.Modules() {
		s, ok := m.(module.Seeder)
		if !ok {
			continue
		}
		id := m.Manifest().ID
		if skip[id] {
			continue
		}
		if err := s.Seed(ctx, d.ForModule(id), t.ID); err != nil {
			return res, fmt.Errorf("seed: module %s: %w", id, err)
		}
		res.Seeded = append(res.Seeded, id)
	}
	return res, nil
}

// Seeding modes, read by seeders through ModeFrom.
type Mode string

const (
	// ModeDev is `owletly seed`: the dev demo with the published OWLETLY_SEED_PASSWORD and the platform admin
	// ops@owletly.local. Refused with OWLETLY_ENV=prod.
	ModeDev Mode = ""
	// ModeAlphaDemo is `owletly alpha demo-shop`: the shared "Dhaka Threads" demo shop of the internal alpha (A-27) on
	// the production system in simulator mode. No platform admin is created, the demo staff accounts get random
	// passwords nobody knows (an operator resets one if a tester needs it), no ops demo incidents are written and
	// the shop is on the alpha plan; testers join it with ops.add_workspace_member.
	ModeAlphaDemo Mode = "alpha_demo"
)

type modeKey struct{}

// WithMode returns ctx carrying the seeding mode.
func WithMode(ctx context.Context, m Mode) context.Context {
	return context.WithValue(ctx, modeKey{}, m)
}

// ModeFrom returns the seeding mode of ctx (ModeDev by default).
func ModeFrom(ctx context.Context) Mode {
	m, _ := ctx.Value(modeKey{}).(Mode)
	return m
}

// ErrNotSimulated refuses the alpha demo shop outside simulator mode.
var ErrNotSimulated = errors.New("alpha demo-shop: the demo shop loads only in simulator mode (OWLETLY_INTEGRATIONS_MODE=simulator)")

// alphaSkip are seeders whose data is platform-wide demo content or a paid plan (ops: demo incidents; billing: a
// growth subscription with invoices): the alpha's demo shop leaves them out.
var alphaSkip = map[string]bool{"ops": true, "billing": true}

// RunAlphaDemo loads the alpha's demo shop (ModeAlphaDemo). It refuses outside simulator mode. The tenant is flagged
// metadata.alpha / demo and put on the alpha plan, so `owletly alpha graduate` purges it.
func RunAlphaDemo(ctx context.Context, d *module.Deps) (Result, error) {
	if !d.Config.Simulated() {
		return Result{}, ErrNotSimulated
	}
	ctx = WithMode(ctx, ModeAlphaDemo)
	t, err := d.Platform.Tenancy.TenantBySlug(ctx, DemoTenantSlug)
	created := false
	switch {
	case err == nil:
	case apperr.IsNotFound(err):
		t, err = d.Platform.Tenancy.CreateTenant(ctx, tenancy.NewTenant{Slug: DemoTenantSlug, Name: DemoTenantName,
			Country: "BD", Currency: "BDT", Timezone: "Asia/Dhaka", Locale: "bn-BD", Plan: "alpha"})
		if err != nil {
			return Result{}, fmt.Errorf("alpha demo-shop: %w", err)
		}
		created = true
	default:
		return Result{}, err
	}
	plan := "alpha"
	if _, t, err = d.Platform.Tenancy.UpdateTenant(ctx, t.ID, tenancy.TenantPatch{Plan: &plan,
		Metadata: map[string]any{"alpha": true, "demo": true}}); err != nil {
		return Result{}, fmt.Errorf("alpha demo-shop: flag the tenant: %w", err)
	}
	return runSeeders(ctx, d, t, created, alphaSkip)
}
