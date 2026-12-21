package audit_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// BUG-0132: platform.audit_log refused every DELETE, so the 7-year retention (security.md §6.3) could never be
// enforced: ops' job only counted rows. platform.prune_audit_log(cutoff) is the one way to delete, it never deletes
// rows younger than 7 years, and the log stays append-only for everyone else (UPDATE, TRUNCATE, a plain DELETE, even
// with the prune GUC set by hand).
func TestPruneAuditLogKeepsSevenYears(t *testing.T) {
	ctx := context.Background()
	database := testkit.NewDB(t)
	owner, err := db.Open(ctx, testkit.URL(database), db.Options{Admin: true, MaxConns: 1, Log: testkit.Logger()})
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	oldID, recentID, edgeID := ids.New(), ids.New(), ids.New()
	if _, err := owner.Pool().Exec(ctx, `INSERT INTO platform.audit_log (id, actor_type, action, at) VALUES
		($1, 'system', 'test.old', now() - interval '8 years'),
		($2, 'system', 'test.recent', now() - interval '1 year'),
		($3, 'system', 'test.edge', now() - interval '7 years' + interval '1 day')`, oldID, recentID, edgeID); err != nil {
		t.Fatal(err)
	}
	count := func() int {
		var n int
		if err := owner.Pool().QueryRow(ctx, `SELECT count(*) FROM platform.audit_log WHERE action LIKE 'test.%'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	asApp := func(sql string, args ...any) error {
		return database.InPlatformTx(ctx, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, sql, args...)
			return err
		})
	}
	refused := func(what string, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s was allowed", what)
		}
	}

	// the runtime role: no DELETE, UPDATE or TRUNCATE, also with the prune GUC set by hand
	refused("owletly_app DELETE", asApp(`DELETE FROM platform.audit_log WHERE id = $1`, oldID))
	refused("owletly_app DELETE with owletly.audit_prune=on", asApp(`SET LOCAL owletly.audit_prune = 'on'; DELETE FROM platform.audit_log`,
		pgx.QueryExecModeSimpleProtocol))
	refused("owletly_app UPDATE", asApp(`UPDATE platform.audit_log SET action = 'x' WHERE id = $1`, oldID))
	refused("owletly_app TRUNCATE", asApp(`TRUNCATE platform.audit_log`))
	// the owner: the triggers refuse a plain DELETE, UPDATE and TRUNCATE, and a row younger than 7 years even with the GUC
	ownerExec := func(sql string, args ...any) error {
		tx, err := owner.Pool().Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	for what, err := range map[string]error{
		"owner DELETE":   ownerExec(`DELETE FROM platform.audit_log WHERE id = $1`, oldID),
		"owner UPDATE":   ownerExec(`UPDATE platform.audit_log SET action = 'x' WHERE id = $1`, oldID),
		"owner TRUNCATE": ownerExec(`TRUNCATE platform.audit_log`),
		"owner DELETE of a 1-year-old row with owletly.audit_prune=on": ownerExec(`SELECT set_config('owletly.audit_prune', 'on', true);
			DELETE FROM platform.audit_log WHERE id = '`+recentID.String()+`'`, pgx.QueryExecModeSimpleProtocol),
	} {
		if err == nil || !strings.Contains(err.Error(), "append-only") {
			t.Fatalf("%s: %v", what, err)
		}
	}
	if n := count(); n != 3 {
		t.Fatalf("%d audit rows left, want 3", n)
	}

	// only the runtime role may call the function (not PUBLIC)
	var public bool
	if err := owner.Pool().QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_proc p, aclexplode(p.proacl) a
		WHERE p.oid = 'platform.prune_audit_log(timestamptz)'::regprocedure AND a.grantee = 0)`).Scan(&public); err != nil || public {
		t.Fatalf("PUBLIC may execute platform.prune_audit_log (err %v)", err)
	}
	// BUG-0132 review: a `SET owletly.audit_prune = 'on'` clause made the production migrator (the non-superuser
	// owletly_owner, no SET ON PARAMETER grant for it) fail with "permission denied to set parameter"; the function
	// turns the setting on with set_config in its body. TestMigrationsApplyAsNonSuperuserOwner (modules/all) migrates
	// everything as such an owner.
	var cfg []string
	if err := owner.Pool().QueryRow(ctx, `SELECT coalesce(proconfig, '{}') FROM pg_proc
		WHERE oid = 'platform.prune_audit_log(timestamptz)'::regprocedure`).Scan(&cfg); err != nil {
		t.Fatal(err)
	}
	for _, c := range cfg {
		if strings.HasPrefix(c, "owletly.") {
			t.Fatalf("platform.prune_audit_log has the SET clause %q: a non-superuser owner cannot create it", c)
		}
	}
	prune := func(cutoff string) int64 {
		t.Helper()
		var n int64
		if err := database.InPlatformTx(ctx, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT platform.prune_audit_log(`+cutoff+`)`).Scan(&n)
		}); err != nil {
			t.Fatalf("prune_audit_log(%s): %v", cutoff, err)
		}
		return n
	}
	// an earlier cutoff is honoured; a cutoff of now deletes only what is older than 7 years
	if n := prune(`now() - interval '10 years'`); n != 0 {
		t.Fatalf("a 10-year cutoff deleted %d rows", n)
	}
	if n := prune(`now()`); n != 1 {
		t.Fatalf("prune deleted %d, want 1", n)
	}
	var left []string
	rows, err := owner.Pool().Query(ctx, `SELECT action FROM platform.audit_log WHERE action LIKE 'test.%' ORDER BY action`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			t.Fatal(err)
		}
		left = append(left, a)
	}
	rows.Close()
	if strings.Join(left, ",") != "test.edge,test.recent" {
		t.Fatalf("rows left after prune: %v", left)
	}
	// the prune GUC does not outlive the call: the same transaction cannot delete an old row afterwards
	refused("owner DELETE after prune_audit_log in the same transaction", ownerExec(`INSERT INTO platform.audit_log (id, actor_type, action, at)
		VALUES ('`+oldID.String()+`', 'system', 'test.old', now() - interval '9 years');
		SELECT platform.prune_audit_log(now() - interval '10 years');
		DELETE FROM platform.audit_log WHERE id = '`+oldID.String()+`'`, pgx.QueryExecModeSimpleProtocol))
	// and the log is still append-only for writes
	refused("owletly_app UPDATE after prune", asApp(`UPDATE platform.audit_log SET action = 'x' WHERE id = $1`, recentID))
}
