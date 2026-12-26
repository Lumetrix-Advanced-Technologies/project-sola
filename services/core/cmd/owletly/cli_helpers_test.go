package main

import (
	"bytes"
	"testing"

	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// devCLI points the CLI at database in a dev environment of simulators with no NATS, Redis, brain, knowledge base or
// separate migrate URL, logging errors only, plus env's further settings (name, value pairs), and returns a runner of
// its commands: what one printed, and its error.
func devCLI(t *testing.T, database *db.DB, env ...string) func(args ...string) (string, error) {
	t.Helper()
	t.Setenv("OWLETLY_DATABASE_URL", testkit.URL(database))
	for _, kv := range [][2]string{{"OWLETLY_MIGRATE_DATABASE_URL", ""}, {"OWLETLY_ENV", "dev"}, {"OWLETLY_INTEGRATIONS_MODE", "simulator"},
		{"OWLETLY_NATS_URL", ""}, {"OWLETLY_REDIS_URL", ""}, {"OWLETLY_BRAIN_URL", ""}, {"OWLETLY_KB_DIR", ""}, {"OWLETLY_LOG_LEVEL", "error"}} {
		t.Setenv(kv[0], kv[1])
	}
	for i := 0; i+1 < len(env); i += 2 {
		t.Setenv(env[i], env[i+1])
	}
	return func(args ...string) (string, error) {
		var out bytes.Buffer
		err := run(args, &out)
		return out.String(), err
	}
}
