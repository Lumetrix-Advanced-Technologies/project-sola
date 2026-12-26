package app_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/app"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"github.com/patihash/owletly/core/internal/platform/testkit/testmod"
)

// BUG-0015: owletly-core refuses to start with OWLETLY_ENV=prod while the runtime pool logs in as a superuser (or an
// owner) and relies on SET ROLE; dev and test keep that construction.
func TestProdRefusesAnUnsafeDatabaseRole(t *testing.T) {
	ctx := context.Background()
	mods := []module.Module{identity.New(), testmod.New()}
	database := testkit.NewDB(t, mods...)

	cfg := config.Default()
	cfg.Env, cfg.DatabaseURL, cfg.KBDir = config.EnvTest, testkit.URL(database), ""
	a, err := app.New(ctx, cfg, app.Options{Modules: mods, Role: app.RoleCLI, Log: testkit.Logger()})
	must.NoErr(t, err, "test env refused the dev role construction")
	a.Close()

	cfg.Env = config.EnvProd
	_, err = app.New(ctx, cfg, app.Options{Modules: mods, Role: app.RoleAPI, Log: testkit.Logger()})
	if !errors.Is(err, db.ErrUnsafeRuntimeRole) || !strings.Contains(err.Error(), "refusing to start") {
		t.Fatalf("prod started on a superuser login: %v", err)
	}
	if err := app.CheckDatabaseRole(ctx, cfg, database, testkit.Logger()); err == nil {
		t.Fatal("CheckDatabaseRole passed a superuser login in prod")
	}
}
