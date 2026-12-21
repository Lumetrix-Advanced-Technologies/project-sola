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
// order) using an OWNER connection (no SET ROLE). Idempotent.
func Migrate(ctx context.Context, cfg config.Config, mods []module.Module, log *slog.Logger) (migrate.Result, error) {
	reg, err := module.NewRegistry(mods...)
	if err != nil {
		return migrate.Result{}, err
	}
	owner, err := db.Open(ctx, cfg.DatabaseURL, db.Options{Admin: true, MaxConns: 2, AppName: "owletly-migrate", Log: log})
	if err != nil {
		return migrate.Result{}, err
	}
	defer owner.Close()
	return migrate.New(owner.Pool(), log).Up(ctx, migrate.Sources(reg.Modules()))
}

// MigrationStatus lists every migration file and whether it is applied.
func MigrationStatus(ctx context.Context, cfg config.Config, mods []module.Module, log *slog.Logger) ([]migrate.FileStatus, error) {
	reg, err := module.NewRegistry(mods...)
	if err != nil {
		return nil, err
	}
	owner, err := db.Open(ctx, cfg.DatabaseURL, db.Options{Admin: true, MaxConns: 2, AppName: "owletly-migrate", Log: log})
	if err != nil {
		return nil, err
	}
	defer owner.Close()
	return migrate.New(owner.Pool(), log).Status(ctx, migrate.Sources(reg.Modules()))
}
