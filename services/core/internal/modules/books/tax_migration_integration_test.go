package books

import (
	"context"
	"io/fs"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/migrate"
	"github.com/patihash/owletly/core/internal/platform/migrations"
	"github.com/patihash/owletly/core/internal/platform/taxpack"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Migration 0005 backfills tax countries from the workspace country, aligns the company country, archives the BD VAT
// codes that were seeded into non-Bangladeshi workspaces before the lock, snapshots the regime on invoices and adds
// the database lock. Built on a database migrated to 0004 with pre-lock data.
func TestTaxCountryMigrationBackfill(t *testing.T) {
	admin := testkit.AdminURL(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	name := "owletly_t_taxmig_" + strings.ReplaceAll(uuid.NewString()[:8], "-", "")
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
	owner, err := db.Open(ctx, u.String(), db.Options{Admin: true, MaxConns: 2, AppName: "books-taxmig"})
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
		if en.Name() >= "0005" {
			continue
		}
		b, err := fs.ReadFile(full, "migrations/"+en.Name())
		if err != nil {
			t.Fatal(err)
		}
		partial["migrations/"+en.Name()] = &fstest.MapFile{Data: b}
	}
	run := func(books fs.FS) {
		t.Helper()
		if _, err := migrate.New(owner.Pool(), testkit.Logger()).Up(ctx, []migrate.Source{
			{Module: migrate.PlatformModule, FS: migrations.FS}, {Module: ModuleID, FS: books}}); err != nil {
			t.Fatalf("migrate: %v", err)
		}
	}
	run(partial)

	// pre-lock world: a BD workspace (with a legacy custom code), an AU workspace whose books company was provisioned
	// as BD with BD VAT codes, and an AU workspace with an AU company that also got BD VAT codes.
	tBD, tAU1, tAU2 := uuid.New(), uuid.New(), uuid.New()
	cBD, cAU1, cAU2 := uuid.New(), uuid.New(), uuid.New()
	taxIDs := map[string]uuid.UUID{}
	err = owner.InPlatformTx(ctx, func(tx pgx.Tx) error {
		for _, x := range []struct {
			tid, cid            uuid.UUID
			tenantCC, companyCC string
		}{{tBD, cBD, "BD", "BD"}, {tAU1, cAU1, "AU", "BD"}, {tAU2, cAU2, "AU", "AU"}} {
			if _, err := tx.Exec(ctx, `INSERT INTO platform.tenants (id, slug, name, country) VALUES ($1, $2, 'T', $3)`,
				x.tid, "t-"+x.tid.String()[:8], x.tenantCC); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO books.companies (id, tenant_id, name, country, is_default, created_at, updated_at)
				VALUES ($1, $2, 'Co', $3, true, now(), now())`, x.cid, x.tid, x.companyCC); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO books.accounts (id, tenant_id, company_id, code, name, type, created_at, updated_at)
				VALUES ($1, $2, $3, '2210', 'VAT output', 'liability', now(), now()), ($4, $2, $3, '4100', 'Sales', 'income', now(), now())`,
				uuid.New(), x.tid, x.cid, uuid.New()); err != nil {
				return err
			}
			codes := []string{"VAT15", "VATEX"}
			if x.tid == tBD {
				codes = append(codes, "VAT10")
			}
			for _, code := range codes {
				id := uuid.New()
				taxIDs[x.tid.String()+code] = id
				rate := 0
				if code != "VATEX" {
					rate = 1500
				}
				if _, err := tx.Exec(ctx, `INSERT INTO books.taxes (id, tenant_id, company_id, code, name, rate_bps, scope, account_id, created_at, updated_at)
					VALUES ($1, $2, $3, $4, $4, $5, 'sales', CASE WHEN $5 > 0 THEN (SELECT id FROM books.accounts WHERE company_id = $3 AND code = '2210') END, now(), now())`,
					id, x.tid, x.cid, code, rate); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(ctx, `INSERT INTO books.invoices (id, tenant_id, company_id, kind, issue_date, due_date, currency, created_at, updated_at)
				VALUES ($1, $2, $3, 'out_invoice', current_date, current_date, 'BDT', now(), now())`, uuid.New(), x.tid, x.cid); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("pre-lock data: %v", err)
	}

	run(full) // applies 0005

	err = owner.InPlatformTx(ctx, func(tx pgx.Tx) error {
		companyCC := func(id uuid.UUID) string {
			var cc string
			if err := tx.QueryRow(ctx, `SELECT country FROM books.companies WHERE id = $1`, id).Scan(&cc); err != nil {
				t.Fatal(err)
			}
			return cc
		}
		if companyCC(cAU1) != "AU" || companyCC(cBD) != "BD" || companyCC(cAU2) != "AU" {
			t.Error("company country must follow the workspace country")
		}
		check := func(tid uuid.UUID, code, wantCC string, wantArchived bool) {
			var cc string
			var archived bool
			if err := tx.QueryRow(ctx, `SELECT country, archived_at IS NOT NULL FROM books.taxes WHERE id = $1`,
				taxIDs[tid.String()+code]).Scan(&cc, &archived); err != nil {
				t.Fatal(err)
			}
			if cc != wantCC || archived != wantArchived {
				t.Errorf("%s %s: country %s archived %v; want %s %v", tid, code, cc, archived, wantCC, wantArchived)
			}
		}
		check(tBD, "VAT15", "BD", false)
		check(tBD, "VATEX", "BD", false)
		check(tBD, "VAT10", "BD", false) // a legacy custom code takes the workspace country
		check(tAU1, "VAT15", "BD", true) // BD VAT in an Australian workspace: locked and archived
		check(tAU1, "VATEX", "BD", true)
		check(tAU2, "VAT15", "BD", true)
		// invoices keep the regime they were issued under (the AU1 company was still BD when it issued its invoice)
		for tid, want := range map[uuid.UUID]string{tBD: "BD_VAT", tAU1: "BD_VAT", tAU2: "AU_GST"} {
			var regime string
			if err := tx.QueryRow(ctx, `SELECT tax_regime FROM books.invoices WHERE tenant_id = $1`, tid).Scan(&regime); err != nil {
				t.Fatal(err)
			}
			if regime != want {
				t.Errorf("invoice snapshot of %s: %s, want %s", tid, regime, want)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// the database lock: a line of the AU workspace cannot reference its archived BD code (BK006)
	err = owner.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var inv, acc uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT i.id, a.id FROM books.invoices i JOIN books.accounts a ON a.company_id = i.company_id AND a.code = '4100'
			WHERE i.company_id = $1`, cAU2).Scan(&inv, &acc); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO books.invoice_lines (id, tenant_id, invoice_id, line_no, qty, unit_price_minor, tax_id, tax_rate_bps,
			account_id, net_minor, tax_minor, total_minor, created_at) VALUES ($1, $2, $3, 1, 1, 100, $4, 1500, $5, 100, 15, 115, now())`,
			uuid.New(), tAU2, inv, taxIDs[tAU2.String()+"VAT15"], acc)
		return mapPgErr(err)
	})
	wantCode(t, err, "tax_country_locked")
	// ... nor can the archived foreign code be restored
	err = owner.InPlatformTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE books.taxes SET archived_at = NULL WHERE id = $1`, taxIDs[tAU2.String()+"VAT15"])
		return mapPgErr(err)
	})
	wantCode(t, err, "tax_country_locked")
}

// The regime code lists the migration hard-codes (backfill + CHECK taxes_regime_code_country) must be taxpack's.
func TestMigrationCodeListsMatchTaxpack(t *testing.T) {
	b, err := fs.ReadFile(New().Migrations(), "migrations/0005_tax_country_lock.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(b)
	for _, cc := range taxpack.Builtin().Countries() {
		codes := taxpack.For(cc).Codes()
		quoted := make([]string, len(codes))
		for i, c := range codes {
			quoted[i] = "'" + c + "'"
		}
		list := "(" + strings.Join(quoted, ",") + ")"
		re := regexp.MustCompile(regexp.QuoteMeta(list) + `\s+(THEN '` + cc + `'|OR country = '` + cc + `')`)
		if n := len(re.FindAllString(sql, -1)); n != 2 {
			t.Errorf("%s: the code list %s appears %d times next to its country (want backfill + CHECK); got codes %v", cc, list, n, slices.Clone(codes))
		}
	}
	if !strings.Contains(sql, "SET LOCAL app.bypass_rls = 'on'") {
		t.Error("the backfill must bypass RLS")
	}
}
