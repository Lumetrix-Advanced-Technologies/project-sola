package shield

import (
	"context"
	"time"
)

// PurgeAlpha implements module.AlphaPurger (`owletly alpha graduate`): the shared fraud network the alpha built from
// made-up phone numbers and orders (A-09) is emptied before real merchants' outcomes start filling it. It goes
// through the network's own SECURITY DEFINER functions (net_stats to count, net_purge with an open-ended cut-off to
// delete), like retention: Go code never touches the network tables.
func (m *Module) PurgeAlpha(ctx context.Context, dryRun bool) (map[string]int64, error) {
	out := map[string]int64{}
	if dryRun {
		st, err := netStats(ctx, m.deps.DB)
		out["network_outcomes"], out["network_orders"], out["network_reports"], out["network_devices"] = st.Outcomes, st.Orders, st.Reports, st.Devices
		return out, err
	}
	end := time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)
	r, err := purgeNetwork(ctx, m.deps.DB, end, end, end)
	out["network_outcomes"], out["network_orders"], out["network_reports"], out["webhook_routes"] = r.Outcomes, r.Orders, r.Reports, r.Routes
	out["network_devices"] = r.Devices
	return out, err
}
