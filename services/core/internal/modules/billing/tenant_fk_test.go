package billing

import (
	"testing"

	"github.com/jackc/pgx/v5"
)

// BUG-0475: every billing table with a tenant_id references platform.tenants (convention C3; migration 0074 added the
// keys 0002, 0003, 0006 and 0072 left out). A new table must declare tenant_id ... REFERENCES platform.tenants(id).
func TestTenantTablesReferenceTenants(t *testing.T) {
	h := newHarness(t)
	var missing []string
	tables := 0
	err := h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(h.ctx, `SELECT c.table_name, NOT EXISTS (
			  SELECT 1 FROM pg_constraint k
			   WHERE k.contype = 'f' AND k.convalidated AND k.confrelid = 'platform.tenants'::regclass
			     AND k.conrelid = format('%I.%I', c.table_schema, c.table_name)::regclass
			     AND k.conkey = ARRAY[(SELECT a.attnum FROM pg_attribute a WHERE a.attrelid = k.conrelid AND a.attname = 'tenant_id')])
			FROM information_schema.columns c
			JOIN information_schema.tables t ON t.table_schema = c.table_schema AND t.table_name = c.table_name AND t.table_type = 'BASE TABLE'
			WHERE c.table_schema = 'billing' AND c.column_name = 'tenant_id' ORDER BY 1`)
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
	if err != nil {
		t.Fatal(err)
	}
	if tables < 14 || len(missing) != 0 {
		t.Fatalf("billing tenant tables: %d, without a validated foreign key to platform.tenants: %v", tables, missing)
	}
}
