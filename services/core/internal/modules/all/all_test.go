package all

import (
	"testing"

	"github.com/patihash/owletly/core/internal/platform/migrate"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// TestRegistryIsValid guards the shared registration file: every module's
// manifest validates, dependencies resolve without cycles, and each module
// ships at least 0001_*.sql creating its own schema.
func TestRegistryIsValid(t *testing.T) {
	reg, err := module.NewRegistry(Modules()...)
	must.NoErr(t, err)
	if len(reg.IDs()) != 20 || reg.IDs()[0] != "identity" {
		t.Fatalf("modules = %v", reg.IDs())
	}
	tiers := map[string]string{"identity": "platform", "ops": "platform", "books": "core", "stock": "core", "crm": "core",
		"sales": "core", "closer": "suite", "checkout": "suite", "shield": "suite", "live": "suite", "pulse": "suite",
		"try": "extension", "play": "extension", "payments": "core", "billing": "platform", // payments + billing: ADR-0021
		"edu":     "suite",    // owlEDU academy: ADR-0023
		"connect": "suite",    // owletly connect: ADR-0025
		"notify":  "platform", // Owletly's own email, SMS and feedback (P2-12, 2026-12-07)
		"pos":     "suite",    // owlERP POS (public beta, track B3; ADR-0029)
		"pilot":   "suite"}    // owlKEEPER autopilot (public beta, track C; ADR-0030)
	for _, m := range reg.Modules() {
		man := m.Manifest()
		if tiers[man.ID] != man.Tier {
			t.Errorf("%s tier = %s, want %s", man.ID, man.Tier, tiers[man.ID])
		}
		if m.Migrations() == nil {
			t.Errorf("%s has no migrations", man.ID)
			continue
		}
		files, err := migrate.Load(migrate.Source{Module: man.ID, FS: m.Migrations()})
		if err != nil || len(files) == 0 || files[0].Version != 1 {
			t.Errorf("%s migrations: %v %d", man.ID, err, len(files))
		}
	}
}
