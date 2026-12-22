package billing

import (
	"context"
	"io/fs"
	"net/url"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/migrate"
	"github.com/patihash/owletly/core/internal/platform/migrations"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Migration 0076 (ADR-0028, D-1675): Lumetrix is the sole holder. Built on a database migrated to 0075 and seeded with the
// dual-holder world: a token bucket, an invoice snapshot, a closed month and a billing settings layer that name patihash.
// After 0076 every stored holder value reads lumetrix / Lumetrix, the counts are in one audit row, the helper function is
// gone, re-running the file moves nothing and writes no audit row, and the CHECK refuses a patihash bucket.
func TestLumetrixSoleHolderMigration(t *testing.T) {
	admin := testkit.AdminURL(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	name := "owletly_t_holdermig_" + strings.ReplaceAll(uuid.NewString()[:8], "-", "")
	exec := func(sql string) {
		ctx := context.Background() // also runs in t.Cleanup, after ctx is cancelled
		conn, err := pgx.Connect(ctx, admin)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close(ctx)
		if _, err := conn.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec(`CREATE DATABASE ` + pgx.Identifier{name}.Sanitize() + ` TEMPLATE template1`)
	t.Cleanup(func() {
		if os.Getenv(testkit.EnvKeepDB) != "1" {
			exec(`DROP DATABASE IF EXISTS ` + pgx.Identifier{name}.Sanitize() + ` WITH (FORCE)`)
		}
	})
	u, err := url.Parse(admin)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	owner, err := db.Open(ctx, u.String(), db.Options{Admin: true, MaxConns: 2, AppName: "billing-holdermig"})
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()

	full := New().Migrations()
	partial := fstest.MapFS{}
	entries, err := fs.ReadDir(full, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, en := range entries {
		if en.Name() >= "0076" {
			continue
		}
		b, err := fs.ReadFile(full, "migrations/"+en.Name())
		if err != nil {
			t.Fatal(err)
		}
		partial["migrations/"+en.Name()] = &fstest.MapFile{Data: b}
	}
	run := func(billing fs.FS) {
		t.Helper()
		if _, err := migrate.New(owner.Pool(), testkit.Logger()).Up(ctx, []migrate.Source{
			{Module: migrate.PlatformModule, FS: migrations.FS}, {Module: ModuleID, FS: billing}}); err != nil {
			t.Fatalf("migrate: %v", err)
		}
	}
	run(partial)

	// the dual-holder world: a Bangladeshi workspace with a bKash-rail invoice snapshot naming patiHash, a paid pack
	// bucket under patihash, a closed month whose snapshot has a patihash holder row, and a global settings layer with
	// issuer_bd.entity patiHash; a lumetrix bucket and an international snapshot stay as they are
	tid, subID, invBD, invINT, bucketBD, bucketINT := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	err = owner.InPlatformTx(ctx, func(tx pgx.Tx) error {
		for _, q := range []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO platform.tenants (id, slug, name, country) VALUES ($1, $2, 'T', 'BD')`, []any{tid, "t-" + tid.String()[:8]}},
			{`INSERT INTO billing.subscriptions (id, tenant_id, plan_code, rail, collection, status, currency, amount_minor, "interval",
			   current_period_start, current_period_end, created_at, updated_at)
			   VALUES ($1, $2, 'closer', 'bkash', 'owletly_managed', 'active', 'BDT', 149000, 'month', now(), now() + interval '30 days', now(), now())`,
				[]any{subID, tid}},
			{`INSERT INTO billing.invoices (id, tenant_id, subscription_id, number, rail, kind, plan_code, period_start, period_end, amount_minor,
			   currency, status, issued_at, due_at, legal_issuer, provider, created_at, updated_at)
			   VALUES ($1, $2, $3, 'OWL-BD-2026-000001', 'bkash', 'subscribe', 'closer', now(), now() + interval '30 days', 149000, 'BDT', 'open',
			   now(), now(), '{"name": "Lumetrix · Owletly team", "entity": "patiHash", "country": "BD"}'::jsonb, 'bkash', now(), now())`,
				[]any{invBD, tid, subID}},
			{`INSERT INTO billing.invoices (id, tenant_id, subscription_id, number, rail, kind, plan_code, period_start, period_end, amount_minor,
			   currency, status, issued_at, due_at, legal_issuer, provider, created_at, updated_at)
			   VALUES ($1, $2, $3, 'OWL-INT-2026-000001', 'stripe', 'provider', 'closer', now(), now() + interval '30 days', 3900, 'USD', 'open',
			   now(), now(), '{"name": "Lumetrix · Owletly team", "entity": "Lumetrix", "country": "AU"}'::jsonb, 'stripe', now(), now())`,
				[]any{invINT, tid, subID}},
			{`INSERT INTO billing.token_buckets (id, tenant_id, source, pack, tokens_granted, tokens_left, value_minor, value_left_minor, currency,
			   holder, account, expires_at, created_by, created_at, updated_at)
			   VALUES ($1, $2, 'pack', 'pack_s', 1000, 1000, 9000, 9000, 'BDT', 'patihash', 'bkash', now() + interval '365 days', 'test', now(), now()),
			          ($3, $2, 'pack', 'pack_s', 1000, 1000, 500, 500, 'AUD', 'lumetrix', 'stripe', now() + interval '365 days', 'test', now(), now())`,
				[]any{bucketBD, tid, bucketINT}},
			{`INSERT INTO billing.revenue_months (month, reporting_currency, closed_at, closed_by, rates, totals)
			   VALUES ('2026-11', 'AUD', now(), 'test', '[]'::jsonb,
			   '{"currency": "AUD", "by_holder": [{"holder": "patihash", "holder_entity": "patiHash", "collected_minor": 1871},
			     {"holder": "lumetrix", "holder_entity": "Lumetrix", "collected_minor": 10}],
			     "by_account": [{"holder": "patihash", "holder_entity": "patiHash", "account": "bkash", "collected_minor": 1871}]}'::jsonb)`, nil},
			{`INSERT INTO platform.module_settings (module_id, tenant_id, data, updated_by)
			   VALUES ('billing', NULL, '{"issuer_bd": {"name": "Lumetrix · Owletly team", "entity": "patiHash", "country": "BD"},
			                             "issuer_intl": {"name": "Lumetrix · Owletly team", "entity": "Lumetrix", "country": "AU"}}'::jsonb, 'test')`, nil},
		} {
			if _, err := tx.Exec(ctx, q.sql, q.args...); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("dual-holder data: %v", err)
	}

	run(full) // applies 0076

	err = owner.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var holders []string
		rows, err := tx.Query(ctx, `SELECT coalesce(holder, '') FROM billing.token_buckets ORDER BY currency`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var h string
			if err := rows.Scan(&h); err != nil {
				rows.Close()
				return err
			}
			holders = append(holders, h)
		}
		rows.Close()
		if strings.Join(holders, ",") != "lumetrix,lumetrix" {
			t.Errorf("bucket holders after 0076: %v", holders)
		}
		var entBD, entINT, totals, layer string
		if err := tx.QueryRow(ctx, `SELECT legal_issuer ->> 'entity' FROM billing.invoices WHERE id = $1`, invBD).Scan(&entBD); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT legal_issuer ->> 'entity' FROM billing.invoices WHERE id = $1`, invINT).Scan(&entINT); err != nil {
			return err
		}
		if entBD != "Lumetrix" || entINT != "Lumetrix" {
			t.Errorf("invoice snapshot entities after 0076: BD %q INTL %q", entBD, entINT)
		}
		if err := tx.QueryRow(ctx, `SELECT totals::text FROM billing.revenue_months WHERE month = '2026-11'`).Scan(&totals); err != nil {
			return err
		}
		if strings.Contains(strings.ToLower(totals), "patihash") || strings.Count(totals, `"holder": "lumetrix"`) != 3 || !strings.Contains(totals, `"collected_minor": 1871`) {
			t.Errorf("closed month snapshot after 0076: %s", totals)
		}
		if err := tx.QueryRow(ctx, `SELECT data::text FROM platform.module_settings WHERE module_id = 'billing' AND tenant_id IS NULL`).Scan(&layer); err != nil {
			return err
		}
		if strings.Contains(strings.ToLower(layer), "patihash") || !strings.Contains(layer, `"entity": "Lumetrix"`) {
			t.Errorf("settings layer after 0076: %s", layer)
		}
		// the counts, once, in the audit log
		var n int
		var after map[string]any
		if err := tx.QueryRow(ctx, `SELECT count(*), max(after::text)::jsonb FROM platform.audit_log WHERE action = 'billing.holder.lumetrix_sole_owner'`).
			Scan(&n, &after); err != nil {
			return err
		}
		if n != 1 || after["token_buckets"] != float64(1) || after["invoices"] != float64(1) || after["revenue_months"] != float64(1) ||
			after["settings_layers"] != float64(1) || after["holder"] != "lumetrix" {
			t.Errorf("audit row: %d rows, counts %v", n, after)
		}
		// nothing callable is left behind
		var fn int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
		   WHERE n.nspname = 'billing' AND p.proname = 'adopt_sole_holder_lumetrix'`).Scan(&fn); err != nil {
			return err
		}
		if fn != 0 {
			t.Errorf("0076 left its helper function in the schema")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// re-running the file moves nothing and writes no second audit row (idempotent, forward-only)
	sql, err := fs.ReadFile(full, "migrations/0076_lumetrix_sole_holder.sql")
	if err != nil {
		t.Fatal(err)
	}
	err = owner.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, string(sql)); err != nil {
			return err
		}
		var n int
		var holders string
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.audit_log WHERE action = 'billing.holder.lumetrix_sole_owner'`).Scan(&n); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT string_agg(coalesce(holder, ''), ',' ORDER BY currency) FROM billing.token_buckets`).Scan(&holders); err != nil {
			return err
		}
		if n != 1 || holders != "lumetrix,lumetrix" {
			t.Errorf("second run: %d audit rows, holders %s", n, holders)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("second run of 0076: %v", err)
	}
	// the CHECK: patihash is no holder
	err = owner.InPlatformTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO billing.token_buckets (id, tenant_id, source, pack, tokens_granted, tokens_left, value_minor, value_left_minor,
		   currency, holder, account, expires_at, created_by, created_at, updated_at)
		   VALUES ($1, $2, 'pack', 'pack_s', 10, 10, 100, 100, 'BDT', 'patihash', 'nagad', now() + interval '365 days', 'test', now(), now())`, uuid.New(), tid)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "token_buckets_holder_check") {
		t.Fatalf("a patihash bucket was accepted after 0076: %v", err)
	}
}
