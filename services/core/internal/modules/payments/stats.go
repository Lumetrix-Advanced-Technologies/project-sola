package payments

import (
	"context"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Stats is the payments overview for a period (attempts created in [From, To)).
type Stats struct {
	From         time.Time        `json:"from"`
	To           time.Time        `json:"to"`
	Attempts     int64            `json:"attempts"`
	ByStatus     map[string]int64 `json:"by_status" ts:"Partial<Record<PaymentStatus, number>>"`
	ByProvider   []ProviderStats  `json:"by_provider"`
	OpenDisputes int64            `json:"open_disputes"`
	Settlements  []SettledTotal   `json:"settlements"`
}

// ProviderStats are one provider's totals in one currency.
type ProviderStats struct {
	Provider        contracts.PaymentProviderName `json:"provider"`
	Currency        string                        `json:"currency"`
	Attempts        int64                         `json:"attempts"`
	Paid            int64                         `json:"paid"`   // attempts that captured money
	Failed          int64                         `json:"failed"` // failed, expired, cancelled, voided
	Volume          money.Amount                  `json:"volume"` // captured
	Refunded        money.Amount                  `json:"refunded"`
	DisputeLost     money.Amount                  `json:"dispute_lost"`
	Fees            money.Amount                  `json:"fees"`
	ApplicationFees money.Amount                  `json:"application_fees"`
	Net             money.Amount                  `json:"net"` // volume − refunded − lost − fees
	ConversionRate  float64                       `json:"conversion_rate"`
	RefundRate      float64                       `json:"refund_rate"` // refunded ÷ volume
}

// SettledTotal sums payouts by provider and currency in the period.
type SettledTotal struct {
	Provider string       `json:"provider" ts:"PaymentProviderName"`
	Count    int64        `json:"count"`
	Net      money.Amount `json:"net"`
	Fees     money.Amount `json:"fees"`
}

func ratio(a, b int64) float64 {
	if b <= 0 {
		return 0
	}
	return float64(int64(float64(a)/float64(b)*10000+0.5)) / 10000
}

// Stats aggregates the tenant's payments.
func (s *service) Stats(ctx context.Context, tenantID uuid.UUID, from, to time.Time) (Stats, error) {
	st := Stats{From: from, To: to, ByStatus: map[string]int64{}, ByProvider: []ProviderStats{}, Settlements: []SettledTotal{}}
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT provider, currency, status, count(*), coalesce(sum(captured_minor),0),
			coalesce(sum(refunded_minor),0), coalesce(sum(dispute_lost_minor),0), coalesce(sum(fee_minor),0),
			coalesce(sum(application_fee_minor) FILTER (WHERE captured_minor > 0),0), count(*) FILTER (WHERE captured_minor > 0)
			FROM payments.attempts WHERE created_at >= $1 AND created_at < $2 GROUP BY 1, 2, 3`, from, to)
		if err != nil {
			return err
		}
		defer rows.Close()
		byKey := map[string]*ProviderStats{}
		for rows.Next() {
			var prov, cur, status string
			var n, captured, refunded, lost, fees, appFees, paid int64
			if err := rows.Scan(&prov, &cur, &status, &n, &captured, &refunded, &lost, &fees, &appFees, &paid); err != nil {
				return err
			}
			st.Attempts += n
			st.ByStatus[status] += n
			k := prov + "|" + cur
			p, ok := byKey[k]
			if !ok {
				p = &ProviderStats{Provider: prov, Currency: cur, Volume: money.Zero(cur), Refunded: money.Zero(cur), DisputeLost: money.Zero(cur),
					Fees: money.Zero(cur), ApplicationFees: money.Zero(cur), Net: money.Zero(cur)}
				byKey[k] = p
			}
			p.Attempts += n
			p.Paid += paid
			switch status {
			case stFailed, stExpired, stCancelled, stVoided:
				p.Failed += n
			}
			p.Volume.Minor += captured
			p.Refunded.Minor += refunded
			p.DisputeLost.Minor += lost
			p.Fees.Minor += fees
			p.ApplicationFees.Minor += appFees
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, p := range byKey {
			p.Net.Minor = p.Volume.Minor - p.Refunded.Minor - p.DisputeLost.Minor - p.Fees.Minor
			p.ConversionRate = ratio(p.Paid, p.Attempts)
			p.RefundRate = ratio(p.Refunded.Minor, p.Volume.Minor)
			st.ByProvider = append(st.ByProvider, *p)
		}
		sort.Slice(st.ByProvider, func(i, j int) bool {
			if st.ByProvider[i].Provider != st.ByProvider[j].Provider {
				return st.ByProvider[i].Provider < st.ByProvider[j].Provider
			}
			return st.ByProvider[i].Currency < st.ByProvider[j].Currency
		})
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM payments.disputes WHERE status = 'open'`).Scan(&st.OpenDisputes); err != nil {
			return err
		}
		srows, err := tx.Query(ctx, `SELECT provider, currency, count(*), coalesce(sum(net_minor),0), coalesce(sum(fee_minor),0)
			FROM payments.settlements WHERE coalesce(provider_created_at, recorded_at) >= $1 AND coalesce(provider_created_at, recorded_at) < $2
			GROUP BY 1, 2 ORDER BY 1, 2`, from, to)
		if err != nil {
			return err
		}
		defer srows.Close()
		for srows.Next() {
			var prov, cur string
			var n, net, fees int64
			if err := srows.Scan(&prov, &cur, &n, &net, &fees); err != nil {
				return err
			}
			st.Settlements = append(st.Settlements, SettledTotal{Provider: prov, Count: n, Net: money.New(net, cur), Fees: money.New(fees, cur)})
		}
		return srows.Err()
	})
	return st, err
}
