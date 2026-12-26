package checkout

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// ---------------------------------------------------------------------------------------------------
// Stats
// ---------------------------------------------------------------------------------------------------

// Stats is the checkout funnel for a window of the workspace's days (its own zone, BUG-1043).
type Stats struct {
	From        string          `json:"from"`            // date in Timezone, inclusive
	To          string          `json:"to"`              // date in Timezone, inclusive
	Timezone    string          `json:"timezone" ts:"?"` // IANA zone the days are counted in: the workspace's (Asia/Dhaka in Bangladesh)
	Days        int             `json:"days"`
	Funnel      Funnel          `json:"funnel"`
	Rates       Rates           `json:"rates"`
	ByPurpose   []funnelRow     `json:"by_purpose"`
	ByChannel   []funnelRow     `json:"by_channel"`
	Daily       []funnelRow     `json:"daily"`
	Submissions submissionStats `json:"submissions"`
	// MedianMinutesToSubmit is the median time from link creation to submission (checkout links; null when none).
	MedianMinutesToSubmit *float64 `json:"median_minutes_to_submit"`
	ActiveLinks           int64    `json:"active_links"`
	// OnlinePayments counts the pay-first orders created in the window by state (awaiting_payment, paid, failed,
	// cod_fallback, needs_review, cancelled).
	OnlinePayments map[string]int64 `json:"online_payments"`
}

// Funnel counts the checkout (cart) links created in the window.
type Funnel struct {
	Issued    int64 `json:"issued"`
	Opened    int64 `json:"opened"`
	Submitted int64 `json:"submitted"`
	Expired   int64 `json:"expired"`
	Revoked   int64 `json:"revoked"`
}

// Rates are ratios in [0,1] (null when the denominator is zero).
type Rates struct {
	Open       *float64 `json:"open_rate"`       // opened / issued
	Submit     *float64 `json:"submit_rate"`     // submitted / opened
	Conversion *float64 `json:"conversion_rate"` // submitted / issued
}

func ratio(n, d int64) *float64 {
	if d <= 0 {
		return nil
	}
	v := float64(n) / float64(d)
	return &v
}

// Stats is the link funnel of the last `days` days of the workspace's zone (today included; D-024, BUG-1043).
// Sandbox (test) links count only with includeSandbox.
func (s *service) Stats(ctx context.Context, tenantID uuid.UUID, days int, includeSandbox bool) (Stats, error) {
	if days <= 0 {
		days = 30
	}
	if days > 366 {
		days = 366
	}
	zone, loc, zerr := contracts.WorkspaceZone(ctx, s.d.Ports, tenantID)
	if zerr != nil && ports.Has[contracts.Workspace](s.d.Ports) { // still answered, in Dhaka days, and Timezone says so
		s.d.Log.Warn("checkout: workspace time zone unavailable; stats in Dhaka days", "tenant_id", tenantID, "err", zerr)
	}
	now := s.now()
	today := clock.StartOfDayIn(now, loc)
	from := today.AddDate(0, 0, -(days - 1))
	to := today.AddDate(0, 0, 1)
	funnelPurposes := []string{PurposeCheckout, PurposeLiveCheckout}
	out := Stats{From: clock.DateIn(from, loc), To: clock.DateIn(today, loc), Timezone: zone, Days: days}
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if out.ByPurpose, err = s.st.funnelBy(ctx, tx, "purpose", from, to, now, nil, includeSandbox); err != nil {
			return err
		}
		if out.ByChannel, err = s.st.funnelBy(ctx, tx, "channel", from, to, now, funnelPurposes, includeSandbox); err != nil {
			return err
		}
		daily, err := s.st.funnelBy(ctx, tx, "(created_at AT TIME ZONE $6::text)::date::text", from, to, now, funnelPurposes, includeSandbox, zone)
		if err != nil {
			return err
		}
		out.Daily = fillDays(daily, from, days)
		if out.Submissions, err = s.st.submissionStats(ctx, tx, from, to, includeSandbox); err != nil {
			return err
		}
		if out.MedianMinutesToSubmit, err = s.st.medianMinutesToSubmit(ctx, tx, from, to, includeSandbox); err != nil {
			return err
		}
		if out.OnlinePayments, err = s.st.onlineStateCounts(ctx, tx, from, to); err != nil {
			return err
		}
		out.ActiveLinks, _, err = s.st.liveCounts(ctx, tx, now)
		return err
	})
	if err != nil {
		return Stats{}, err
	}
	for _, r := range out.ByChannel { // channel rows are already restricted to checkout purposes
		out.Funnel.Issued += r.Issued
		out.Funnel.Opened += r.Opened
		out.Funnel.Submitted += r.Submitted
		out.Funnel.Expired += r.Expired
		out.Funnel.Revoked += r.Revoked
	}
	out.Rates = Rates{Open: ratio(out.Funnel.Opened, out.Funnel.Issued), Submit: ratio(out.Funnel.Submitted, out.Funnel.Opened),
		Conversion: ratio(out.Funnel.Submitted, out.Funnel.Issued)}
	return out, nil
}

// fillDays returns one row per day of the window (from is a midnight of the workspace's zone), zero rows included, so
// charts need no gap logic.
func fillDays(rows []funnelRow, from time.Time, days int) []funnelRow {
	by := make(map[string]funnelRow, len(rows))
	for _, r := range rows {
		by[r.Key] = r
	}
	out := make([]funnelRow, 0, days)
	for i := 0; i < days; i++ {
		k := from.AddDate(0, 0, i).Format("2006-01-02") // AddDate keeps local midnight across daylight saving
		r, ok := by[k]
		if !ok {
			r = funnelRow{Key: k}
		}
		out = append(out, r)
	}
	return out
}
