package shield

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Stats is the shield dashboard (GET /v1/shield/stats).
type Stats struct {
	From     time.Time      `json:"from"`
	To       time.Time      `json:"to"`
	Currency string         `json:"currency"` // the workspace currency: the money figures below are in it (BUG-1048)
	Assessed int            `json:"assessed"` // orders assessed in the window (latest assessment per order)
	Decision map[string]int `json:"decisions" ts:"Record<Decision, number>"`
	Basis    map[string]int `json:"decision_basis" ts:"Partial<Record<DecisionBasis, number>>"`
	AvgScore float64        `json:"avg_score"`
	// outcomes of orders finished in the window (merchant-local ledger)
	Delivered   int     `json:"delivered"`
	Refused     int     `json:"refused"`
	Returned    int     `json:"returned"`
	RefusalRate float64 `json:"refusal_rate"` // (refused + returned) / finished
	// refusal rate per decision band (calibration at a glance)
	Bands []BandStat `json:"bands"`
	// verification funnel
	Verification map[string]int `json:"verification_states" ts:"Partial<Record<VerificationState, number>>"`
	Calls        map[string]int `json:"voice_calls" ts:"Partial<Record<CallStatus, number>>"`
	Advance      AdvanceStats   `json:"advance_fees"`
	Shipments    map[string]int `json:"shipments" ts:"Partial<Record<ShipmentStatus, number>>"`
	// savings estimate = prevented RTO × average return cost
	PreventedRTO          float64 `json:"prevented_rto"`          // Σ p over orders shield stopped before dispatch
	ReturnCostMinor       int64   `json:"return_cost_minor"`      // setting savings_return_cost_minor (or measured)
	SavingsEstimateMinor  int64   `json:"savings_estimate_minor"` // prevented_rto × return_cost
	ReturnFeesMinor       int64   `json:"return_fees_minor"`      // what refusals actually cost in the window
	NetworkSignalsEnabled bool    `json:"network_participation"`  // give-to-get
}

// BandStat is the outcome mix of one decision.
type BandStat struct {
	Decision    string  `json:"decision" ts:"Decision"`
	Finished    int     `json:"finished"`
	Refused     int     `json:"refused"`
	RefusalRate float64 `json:"refusal_rate"`
	AvgP        float64 `json:"avg_probability"`
}

// AdvanceStats summarises advance fees.
type AdvanceStats struct {
	Requested        int   `json:"requested"`
	Paid             int   `json:"paid"`
	Expired          int   `json:"expired"`
	Refunded         int   `json:"refunded"`
	Unallocated      int   `json:"unallocated"`
	CollectedMinor   int64 `json:"collected_minor"`
	ConversionPermil int   `json:"conversion_permil"` // paid / requested × 1000
}

func (s *service) stats(ctx context.Context, tenantID uuid.UUID, from, to time.Time) (Stats, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Stats{}, err
	}
	// the workspace's currency, which savings_return_cost_minor (and so the savings estimate) is in: not the last
	// assessed order's, and never BDT for a workspace that runs in another currency (BUG-1048)
	st := Stats{From: from, To: to, Currency: s.currencyOf(ctx, tenantID), Decision: map[string]int{}, Basis: map[string]int{}, Bands: []BandStat{},
		Verification: map[string]int{}, Calls: map[string]int{}, Shipments: map[string]int{}, ReturnCostMinor: cfg.SavingsReturnCostMinor,
		NetworkSignalsEnabled: s.participation(ctx, tenantID, cfg)}
	for _, d := range []string{"auto_approve", "voice_confirm", "advance_fee"} {
		st.Decision[d] = 0
	}
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		latest := `WITH latest AS (
			SELECT DISTINCT ON (order_id) order_id, decision, decision_basis, score, probability
			FROM shield.assessments WHERE created_at >= $1 AND created_at < $2 AND trigger <> 'port'
			ORDER BY order_id, created_at DESC, id DESC)`
		rows, err := tx.Query(ctx, latest+` SELECT decision, decision_basis, count(*), coalesce(avg(score),0)
			FROM latest GROUP BY decision, decision_basis`, from, to)
		if err != nil {
			return err
		}
		var sum float64
		for rows.Next() {
			var d, b string
			var n int
			var avg float64
			if err := rows.Scan(&d, &b, &n, &avg); err != nil {
				rows.Close()
				return err
			}
			st.Decision[d] += n
			st.Basis[b] += n
			st.Assessed += n
			sum += avg * float64(n)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if st.Assessed > 0 {
			st.AvgScore = sum / float64(st.Assessed)
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE outcome='delivered'), count(*) FILTER (WHERE outcome='refused'),
			count(*) FILTER (WHERE outcome='returned') FROM shield.local_outcomes WHERE occurred_at >= $1 AND occurred_at < $2`, from, to).
			Scan(&st.Delivered, &st.Refused, &st.Returned); err != nil {
			return err
		}
		if fin := st.Delivered + st.Refused + st.Returned; fin > 0 {
			st.RefusalRate = float64(st.Refused+st.Returned) / float64(fin)
		}
		rows, err = tx.Query(ctx, `WITH a AS (
			SELECT DISTINCT ON (order_id) order_id, decision, probability FROM shield.assessments WHERE trigger <> 'port'
			ORDER BY order_id, created_at DESC, id DESC)
			SELECT a.decision, count(*), count(*) FILTER (WHERE o.outcome <> 'delivered'), avg(a.probability)
			FROM shield.local_outcomes o JOIN a ON a.order_id = o.order_id
			WHERE o.occurred_at >= $1 AND o.occurred_at < $2 GROUP BY a.decision ORDER BY a.decision`, from, to)
		if err != nil {
			return err
		}
		for rows.Next() {
			var b BandStat
			if err := rows.Scan(&b.Decision, &b.Finished, &b.Refused, &b.AvgP); err != nil {
				rows.Close()
				return err
			}
			if b.Finished > 0 {
				b.RefusalRate = float64(b.Refused) / float64(b.Finished)
			}
			st.Bands = append(st.Bands, b)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		count := func(q string, into map[string]int) error {
			rows, err := tx.Query(ctx, q, from, to)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var k string
				var n int
				if err := rows.Scan(&k, &n); err != nil {
					return err
				}
				into[k] = n
			}
			return rows.Err()
		}
		if err := count(`SELECT state, count(*) FROM shield.verifications WHERE created_at >= $1 AND created_at < $2 GROUP BY state`, st.Verification); err != nil {
			return err
		}
		if err := count(`SELECT status, count(*) FROM shield.voice_calls WHERE created_at >= $1 AND created_at < $2 GROUP BY status`, st.Calls); err != nil {
			return err
		}
		if err := count(`SELECT status, count(*) FROM shield.shipments WHERE booked_at >= $1 AND booked_at < $2 GROUP BY status`, st.Shipments); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(DISTINCT order_id),
			count(*) FILTER (WHERE status IN ('paid','refunded') AND NOT unallocated),
			count(*) FILTER (WHERE status = 'expired'), count(*) FILTER (WHERE status = 'refunded'),
			count(*) FILTER (WHERE unallocated),
			coalesce(sum(paid_amount_minor) FILTER (WHERE status = 'paid'), 0)
			FROM shield.advance_payments WHERE created_at >= $1 AND created_at < $2`, from, to).
			Scan(&st.Advance.Requested, &st.Advance.Paid, &st.Advance.Expired, &st.Advance.Refunded, &st.Advance.Unallocated,
				&st.Advance.CollectedMinor); err != nil {
			return err
		}
		if st.Advance.Requested > 0 {
			st.Advance.ConversionPermil = st.Advance.Paid * 1000 / st.Advance.Requested
		}
		// orders shield stopped before dispatch (declined on the call, cancelled after review/expiry/override):
		// each would have been refused with its predicted probability p.
		if err := tx.QueryRow(ctx, `SELECT coalesce(sum(a.probability), 0) FROM shield.verifications v
			JOIN shield.assessments a ON a.id = v.assessment_id
			WHERE v.state = 'rejected' AND v.updated_at >= $1 AND v.updated_at < $2`, from, to).Scan(&st.PreventedRTO); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT coalesce(sum(return_fee_minor), 0) FROM shield.shipments
			WHERE status = 'returned' AND returned_at >= $1 AND returned_at < $2`, from, to).Scan(&st.ReturnFeesMinor)
	})
	st.SavingsEstimateMinor = int64(st.PreventedRTO*float64(st.ReturnCostMinor) + 0.5)
	return st, err
}
