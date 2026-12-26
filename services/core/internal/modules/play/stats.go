package play

import (
	"context"
	"errors"
	"math"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// DistRow compares a prize's configured odds with what actually happened.
type DistRow struct {
	PrizeID           uuid.UUID `json:"prize_id"`
	Label             string    `json:"label"`
	LabelBN           string    `json:"label_bn"`
	Type              PrizeType `json:"type"`
	Active            bool      `json:"active"`
	Weight            int       `json:"weight"`
	ConfiguredBP      int       `json:"configured_bp"` // weight / Σ active weights, basis points
	Draws             int       `json:"draws"`         // times it came up
	ActualBP          int       `json:"actual_bp"`     // draws / all plays, basis points
	MaxAwards         *int      `json:"max_awards"`
	Remaining         *int      `json:"remaining"` // stock left (null = unlimited)
	ExpectedCostMinor int64     `json:"expected_cost_minor"`
}

// VoucherStats counts a campaign's vouchers by status.
type VoucherStats struct {
	Issued           int   `json:"issued"`
	Active           int   `json:"active"`
	Redeemed         int   `json:"redeemed"`
	Expired          int   `json:"expired"`
	Voided           int   `json:"voided"`
	RedemptionRateBP int   `json:"redemption_rate_bp"` // redeemed / issued
	DiscountMinor    int64 `json:"discount_minor"`     // applied discount on redeemed vouchers
}

// CostStats compares the expected cost accounted at award time with what redemptions really cost.
type CostStats struct {
	Currency              string `json:"currency"`
	BudgetMinor           *int64 `json:"budget_minor"`
	ExpectedSpentMinor    int64  `json:"expected_spent_minor"`
	BudgetUsedBP          *int   `json:"budget_used_bp"`
	RealizedDiscountMinor int64  `json:"realized_discount_minor"`
}

// LinkStats is the funnel of the links issued for a campaign.
type LinkStats struct {
	Issued int `json:"issued"`
	Opened int `json:"opened"`
	Played int `json:"played"`
}

// CampaignStats is GET /v1/play/campaigns/{id}/stats.
type CampaignStats struct {
	CampaignID     uuid.UUID      `json:"campaign_id"`
	Status         CampaignStatus `json:"status"`
	Phase          CampaignPhase  `json:"phase"`
	Plays          int            `json:"plays"`
	UniqueContacts int            `json:"unique_contacts"`
	Wins           int            `json:"wins"`
	WinRateBP      int            `json:"win_rate_bp"`
	Distribution   []DistRow      `json:"distribution"`
	Vouchers       VoucherStats   `json:"vouchers"`
	Cost           CostStats      `json:"cost"`
	Links          LinkStats      `json:"links"`
}

func bp(n, d int) int {
	if d <= 0 {
		return 0
	}
	return int((int64(n)*10000 + int64(d)/2) / int64(d))
}

// CampaignStats computes the stats of one campaign.
func (s *service) CampaignStats(ctx context.Context, tenantID, id uuid.UUID) (CampaignStats, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return CampaignStats{}, err
	}
	now := s.now()
	var out CampaignStats
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		c, err := s.st.getCampaign(ctx, tx, id, false)
		if err != nil {
			return err
		}
		prizes, err := s.st.listPrizes(ctx, tx, id, false)
		if err != nil {
			return err
		}
		out = CampaignStats{CampaignID: id, Status: c.Status, Phase: c.PhaseAt(now), Distribution: []DistRow{}}
		if err := tx.QueryRow(ctx, `SELECT count(*), count(DISTINCT contact_id), count(*) FILTER (WHERE outcome = 'win')
			FROM play.plays WHERE campaign_id = $1`, id).Scan(&out.Plays, &out.UniqueContacts, &out.Wins); err != nil {
			return err
		}
		out.WinRateBP = bp(out.Wins, out.Plays)
		draws := map[uuid.UUID]int{}
		rows, err := tx.Query(ctx, `SELECT prize_id, count(*) FROM play.plays WHERE campaign_id = $1 AND prize_id IS NOT NULL GROUP BY prize_id`, id)
		if err != nil {
			return err
		}
		for rows.Next() {
			var pid uuid.UUID
			var n int
			if err := rows.Scan(&pid, &n); err != nil {
				rows.Close()
				return err
			}
			draws[pid] = n
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		var totalWeight int
		for _, p := range prizes {
			if p.Active {
				totalWeight += p.Weight
			}
		}
		cm := cfg.costModel()
		for _, p := range prizes {
			row := DistRow{PrizeID: p.ID, Label: p.Label, LabelBN: p.LabelBN, Type: p.Type, Active: p.Active, Weight: p.Weight,
				Draws: draws[p.ID], ActualBP: bp(draws[p.ID], out.Plays), MaxAwards: p.MaxAwards, ExpectedCostMinor: p.ExpectedCost(cm)}
			if p.Active {
				row.ConfiguredBP = bp(p.Weight, totalWeight)
			}
			if p.MaxAwards != nil {
				left := max(*p.MaxAwards-p.AwardedCount, 0)
				row.Remaining = &left
			}
			out.Distribution = append(out.Distribution, row)
		}
		var v VoucherStats
		if err := tx.QueryRow(ctx, `SELECT count(*),
			count(*) FILTER (WHERE voided_at IS NULL AND redeemed_at IS NULL AND expires_at > $2),
			count(*) FILTER (WHERE voided_at IS NULL AND redeemed_at IS NOT NULL),
			count(*) FILTER (WHERE voided_at IS NULL AND redeemed_at IS NULL AND expires_at <= $2),
			count(*) FILTER (WHERE voided_at IS NOT NULL),
			COALESCE(sum(discount_minor) FILTER (WHERE voided_at IS NULL AND redeemed_at IS NOT NULL), 0)
			FROM play.vouchers WHERE campaign_id = $1`, id, now).Scan(&v.Issued, &v.Active, &v.Redeemed, &v.Expired, &v.Voided, &v.DiscountMinor); err != nil {
			return err
		}
		v.RedemptionRateBP = bp(v.Redeemed, v.Issued)
		out.Vouchers = v
		out.Cost = CostStats{Currency: c.Currency, BudgetMinor: c.BudgetMinor, ExpectedSpentMinor: c.SpentMinor, RealizedDiscountMinor: v.DiscountMinor}
		if c.BudgetMinor != nil && *c.BudgetMinor > 0 {
			used := int(min(c.SpentMinor*10000 / *c.BudgetMinor, 1<<30))
			out.Cost.BudgetUsedBP = &used
		}
		return tx.QueryRow(ctx, `SELECT count(*), count(opened_at), count(*) FILTER (WHERE plays_count > 0)
			FROM play.play_links WHERE campaign_id = $1`, id).Scan(&out.Links.Issued, &out.Links.Opened, &out.Links.Played)
	})
	return out, err
}

// OverviewStats is GET /v1/play/stats: the tenant at a glance.
type OverviewStats struct {
	Campaigns      map[string]int `json:"campaigns" ts:"Record<CampaignStatus, number>"` // by status
	PlaysToday     int            `json:"plays_today"`
	WinsToday      int            `json:"wins_today"`
	SpentTodayMin  int64          `json:"spent_today_minor"`
	DailyBudget    int64          `json:"daily_budget_minor"` // 0 = no cap
	Vouchers       VoucherStats   `json:"vouchers"`
	Currency       string         `json:"currency"`
	StartOfDayAt   time.Time      `json:"day_started_at"`
	ActiveVouchers int            `json:"active_vouchers"`
}

// Overview computes the tenant-wide numbers.
func (s *service) Overview(ctx context.Context, tenantID uuid.UUID) (OverviewStats, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return OverviewStats{}, err
	}
	now := s.now()
	if cfg.loc == nil { // the day the budget counts is shown even without a cap
		cfg.loc = s.dayZone(ctx, tenantID)
	}
	day := cfg.dayStart(now)
	out := OverviewStats{Campaigns: map[string]int{StatusDraft: 0, StatusActive: 0, StatusPaused: 0, StatusEnded: 0}, DailyBudget: cfg.MaxDailyBudgetMinor,
		Currency: "BDT", StartOfDayAt: day}
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT status, count(*) FROM play.campaigns GROUP BY status`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var st string
			var n int
			if err := rows.Scan(&st, &n); err != nil {
				rows.Close()
				return err
			}
			out.Campaigns[st] = n
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE outcome='win'), COALESCE(sum(expected_cost_minor),0)
			FROM play.plays WHERE played_at >= $1`, day).Scan(&out.PlaysToday, &out.WinsToday, &out.SpentTodayMin); err != nil {
			return err
		}
		v := &out.Vouchers
		if err := tx.QueryRow(ctx, `SELECT count(*),
			count(*) FILTER (WHERE voided_at IS NULL AND redeemed_at IS NULL AND expires_at > $1),
			count(*) FILTER (WHERE voided_at IS NULL AND redeemed_at IS NOT NULL),
			count(*) FILTER (WHERE voided_at IS NULL AND redeemed_at IS NULL AND expires_at <= $1),
			count(*) FILTER (WHERE voided_at IS NOT NULL),
			COALESCE(sum(discount_minor) FILTER (WHERE voided_at IS NULL AND redeemed_at IS NOT NULL), 0)
			FROM play.vouchers`, now).Scan(&v.Issued, &v.Active, &v.Redeemed, &v.Expired, &v.Voided, &v.DiscountMinor); err != nil {
			return err
		}
		v.RedemptionRateBP = bp(v.Redeemed, v.Issued)
		out.ActiveVouchers = v.Active
		return nil
	})
	return out, err
}

// ------------------------------------------------------------------------------------------------
// fairness simulation (action play.simulate_distribution)
// ------------------------------------------------------------------------------------------------

// Simulate draws n plays against a campaign's CURRENT prize table with the production selection code and
// compares the empirical distribution with the configured one. Nothing is written.
//
// respectLimits=false answers "are the odds what the weights say?": every active prize with weight > 0 is
// drawable every time. respectLimits=true plays the campaign forward from its current state: stock and
// the campaign / daily budgets deplete as prizes are awarded, which shows how the real distribution shifts
// as the campaign runs (probabilities renormalise over what is left).
func (s *service) Simulate(ctx context.Context, tenantID, campaignID uuid.UUID, n int, respectLimits bool) (SimResult, error) {
	return s.simulate(ctx, tenantID, campaignID, n, respectLimits, CryptoIntn)
}

func (s *service) simulate(ctx context.Context, tenantID, campaignID uuid.UUID, n int, respectLimits bool, intn IntnFunc) (SimResult, error) {
	if n < 1 || n > maxSimulationN {
		return SimResult{}, apperr.Invalid("validation failed", apperr.Field("n", "out_of_range", "n must be between 1 and 1000000"))
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return SimResult{}, err
	}
	var c Campaign
	var prizes []Prize
	var spentToday int64
	now := s.now()
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if c, err = s.st.getCampaign(ctx, tx, campaignID, false); err != nil {
			return err
		}
		if prizes, err = s.st.listPrizes(ctx, tx, campaignID, false); err != nil {
			return err
		}
		if cfg.MaxDailyBudgetMinor > 0 {
			spentToday, err = s.st.spentSince(ctx, tx, cfg.dayStart(now))
		}
		return err
	}); err != nil {
		return SimResult{}, err
	}
	cm := cfg.costModel()
	res, err := runSimulation(ctx, c, prizes, cm, cfg.MaxDailyBudgetMinor, spentToday, n, respectLimits, intn)
	return res, err
}

func runSimulation(ctx context.Context, c Campaign, prizes []Prize, cm CostModel, dailyCap, spentToday int64, n int, respectLimits bool, intn IntnFunc) (SimResult, error) {
	res := SimResult{CampaignID: c.ID, N: n, RespectLimits: respectLimits}
	// work on copies: the simulation must never touch live counters
	work := append([]Prize(nil), prizes...)
	idx := map[uuid.UUID]int{}
	for i, p := range work {
		idx[p.ID] = i
	}
	wins := make([]int, len(work))
	spent := c.SpentMinor
	daily := spentToday

	var fixed []Candidate // the unconstrained candidate set
	for _, p := range work {
		if p.Active && p.Weight > 0 {
			fixed = append(fixed, Candidate{Prize: p, Cost: p.ExpectedCost(cm)})
		}
	}
	for i := 0; i < n; i++ {
		if i&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return res, err
			}
		}
		cands := fixed
		if respectLimits {
			var lim Limits
			if c.BudgetMinor != nil {
				left := max(*c.BudgetMinor-spent, 0)
				lim.Budget = &left
			}
			if dailyCap > 0 {
				left := max(dailyCap-daily, 0)
				lim.Daily = &left
			}
			cands, _ = BuildCandidates(work, cm, lim)
		}
		d, err := DrawPrize(cands, intn)
		if err != nil {
			if errors.Is(err, errExhausted) {
				res.NoPrize++
				continue
			}
			return res, err
		}
		w := cands[d.Index]
		j := idx[w.Prize.ID]
		wins[j]++
		if respectLimits {
			work[j].AwardedCount++
			spent += w.Cost
			daily += w.Cost
		}
	}

	var totalWeight int
	for _, p := range prizes {
		if p.Active && p.Weight > 0 {
			totalWeight += p.Weight
		}
	}
	drawn := n - res.NoPrize
	for i, p := range prizes {
		row := SimRow{PrizeID: p.ID, Label: p.Label, Type: p.Type, Weight: p.Weight, Wins: wins[i], EmpiricalBP: bp(wins[i], drawn)}
		if p.Active && p.Weight > 0 && totalWeight > 0 {
			row.ConfiguredBP = bp(p.Weight, totalWeight)
		}
		row.DeltaBP = row.EmpiricalBP - row.ConfiguredBP
		prob := float64(row.Weight) / math.Max(float64(totalWeight), 1)
		if !p.Active || p.Weight == 0 {
			prob = 0
		}
		exp := prob * float64(drawn)
		sigma := math.Sqrt(float64(drawn) * prob * (1 - prob))
		row.WithinTolerance = math.Abs(float64(wins[i])-exp) <= 4*sigma+1
		if exp > 0 {
			res.ChiSquare += math.Pow(float64(wins[i])-exp, 2) / exp
			res.DegreesFree++
		}
		res.Rows = append(res.Rows, row)
	}
	if res.DegreesFree > 0 {
		res.DegreesFree--
	}
	res.Fair = true
	for _, r := range res.Rows {
		if !r.WithinTolerance {
			res.Fair = false
		}
	}
	sort.SliceStable(res.Rows, func(i, j int) bool { return res.Rows[i].Weight > res.Rows[j].Weight })
	return res, nil
}
