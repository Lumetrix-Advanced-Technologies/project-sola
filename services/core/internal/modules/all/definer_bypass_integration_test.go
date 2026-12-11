package all

import (
	"context"
	"testing"

	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// A SECURITY DEFINER helper that reads a table with FORCED row-level security sees nothing in production unless it
// sets app.bypass_rls: there the functions belong to the non-superuser owner, and forced RLS applies to the owner too
// (BUG-0015, security.md §3.4). Dev and the module tests run as a superuser, so they never noticed. Found on the
// alpha rehearsal of 2026-12-07: Meta's TEST consent page answered "this consent link expired" (closer
// meta_session_route), and closer's Meta health sweep and connect's landing-link routing returned nothing.
func TestDefinerFunctionsOnForcedTablesBypassRLS(t *testing.T) {
	database := testkit.NewDB(t, Modules()...)
	rows, err := database.Pool().Query(context.Background(), `
		WITH forced AS (
		  SELECT n.nspname || '.' || c.relname AS t FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		   WHERE c.relkind = 'r' AND c.relforcerowsecurity),
		f AS (
		  SELECT n.nspname || '.' || p.proname AS fn, p.prosrc, coalesce(array_to_string(p.proconfig, ','), '') AS cfg
		    FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE p.prosecdef)
		SELECT f.fn, string_agg(DISTINCT forced.t, ' ') FROM f JOIN forced ON f.prosrc ILIKE '%' || forced.t || '%'
		 WHERE f.cfg NOT LIKE '%app.bypass_rls=on%' GROUP BY f.fn ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var fn, tables string
		if err := rows.Scan(&fn, &tables); err != nil {
			t.Fatal(err)
		}
		t.Errorf("%s reads forced-RLS %s without SET app.bypass_rls = 'on': it returns nothing in production", fn, tables)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}
