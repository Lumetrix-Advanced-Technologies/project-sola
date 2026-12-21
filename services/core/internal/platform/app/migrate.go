package app

import (
	"context"
	"log/slog"

	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/migrate"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// Migrate applies platform migrations then every module's (topological
// order) using an OWNER connection (no SET ROLE): OWLETLY_MIGRATE_DATABASE_URL, else OWLETLY_DATABASE_URL
// (config.MigrateURL; in prod the runtime URL is a non-owner login role, BUG-0015). Idempotent. With
// cfg.MigrateStrict (OWLETLY_MIGRATE_STRICT, `owletly migrate up --strict`) an applied file that changed on disk fails
// the run before anything is applied (BUG-0094).
func Migrate(ctx context.Context, cfg config.Config, mods []module.Module, log *slog.Logger) (migrate.Result, error) {
	reg, err := module.NewRegistry(mods...)
	if err != nil {
		return migrate.Result{}, err
	}
	owner, err := db.Open(ctx, cfg.MigrateURL(), db.Options{Admin: true, MaxConns: 2, AppName: "owletly-migrate", Log: log})
	if err != nil {
		return migrate.Result{}, err
	}
	defer owner.Close()
	return migrate.New(owner.Pool(), log).Strict(cfg.MigrateStrict).Up(ctx, migrate.Sources(reg.Modules()))
}

// MigrationStatus lists every migration file and whether it is applied.
func MigrationStatus(ctx context.Context, cfg config.Config, mods []module.Module, log *slog.Logger) ([]migrate.FileStatus, error) {
	reg, err := module.NewRegistry(mods...)
	if err != nil {
		return nil, err
	}
	owner, err := db.Open(ctx, cfg.MigrateURL(), db.Options{Admin: true, MaxConns: 2, AppName: "owletly-migrate", Log: log})
	if err != nil {
		return nil, err
	}
	defer owner.Close()
	return migrate.New(owner.Pool(), log).Status(ctx, migrate.Sources(reg.Modules()))
}
