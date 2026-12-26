package all

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/billing"
	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// BUG-0475: every billing and payments table with a tenant_id references platform.tenants (convention C3; billing's
// migration 0074 added the keys its 0002, 0003, 0006 and 0072 left out, payments' 0007 those its 0002 left out). A new
// table must declare tenant_id ... REFERENCES platform.tenants(id). (One table test since compaction R1, in place of
// each module's own copy.)
func TestTenantTablesReferenceTenants(t *testing.T) {
	for _, tc := range []struct {
		mod       module.Module
		minTables int
	}{{billing.New(), 14}, {payments.New(), 7}} {
		schema := tc.mod.Manifest().ID
		t.Run(schema, func(t *testing.T) {
			env := testkit.New(t, tc.mod)
			ctx := context.Background()
			var missing []string
			tables := 0
			err := env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
				rows, err := tx.Query(ctx, `SELECT c.table_name, NOT EXISTS (
					  SELECT 1 FROM pg_constraint k
					   WHERE k.contype = 'f' AND k.convalidated AND k.confrelid = 'platform.tenants'::regclass
					     AND k.conrelid = format('%I.%I', c.table_schema, c.table_name)::regclass
					     AND k.conkey = ARRAY[(SELECT a.attnum FROM pg_attribute a WHERE a.attrelid = k.conrelid AND a.attname = 'tenant_id')])
					FROM information_schema.columns c
					JOIN information_schema.tables t ON t.table_schema = c.table_schema AND t.table_name = c.table_name AND t.table_type = 'BASE TABLE'
					WHERE c.table_schema = $1 AND c.column_name = 'tenant_id' ORDER BY 1`, schema)
				if err != nil {
					return err
				}
				defer rows.Close()
				for rows.Next() {
					var name string
					var lacks bool
					if err := rows.Scan(&name, &lacks); err != nil {
						return err
					}
					tables++
					if lacks {
						missing = append(missing, name)
					}
				}
				return rows.Err()
			})
			must.NoErr(t, err)
			if tables < tc.minTables || len(missing) != 0 {
				t.Fatalf("%s tenant tables: %d, without a validated foreign key to platform.tenants: %v", schema, tables, missing)
			}
		})
	}
}
