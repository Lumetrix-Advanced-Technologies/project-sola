package shield

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// PurgeAlpha implements module.AlphaPurger (`owletly alpha graduate`): the shared fraud network the alpha built from
// made-up phone numbers and orders (A-09) is emptied before real merchants' outcomes start filling it. It goes
// through the network's own SECURITY DEFINER functions (net_stats to count, net_purge with an open-ended cut-off to
// delete), like retention: Go code never touches the network tables.
func (m *Module) PurgeAlpha(ctx context.Context, dryRun bool) (map[string]int64, error) {
	out := map[string]int64{}
	if dryRun {
		var outcomes, orders, reports, contributors int64
		err := m.deps.DB.InTenantReadTx(ctx, routingScope, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT outcomes, orders, reports, contributors FROM shield.net_stats()`).
				Scan(&outcomes, &orders, &reports, &contributors)
		})
		out["network_outcomes"], out["network_orders"], out["network_reports"] = outcomes, orders, reports
		return out, err
	}
	end := time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)
	r, err := purgeNetwork(ctx, m.deps.DB, end, end)
	out["network_outcomes"], out["network_orders"], out["network_reports"], out["webhook_routes"] = r.Outcomes, r.Orders, r.Reports, r.Routes
	return out, err
}
