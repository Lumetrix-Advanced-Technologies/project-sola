package shield

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// Calibration (public beta D6, fraud-scoring §9 as built): is the refusal probability p shield gives an order the share
// of such orders that are refused? Measured before any scoring weight changes (srs-2.1's DEVICE_REUSE included).
//
// The daily job shield.calibration_snapshot (and the ops action of the same key) labels, per workspace, every order
// whose outcome shield recorded (shield.local_outcomes: delivered y = 0, refused or returned y = 1) in the trailing
// calibration_window_days with the LAST assessment made before the outcome. Left out: orders without such an
// assessment, prepaid orders (decision_basis prepaid: nothing was at risk on delivery) and seeded demo data. Cancelled
// orders never have a label (the selective-labels problem of §9): the per-decision bands are reported apart for it.
// A snapshot keeps the sums the metrics are made of (shield.calibration_snapshots, one row per workspace and UTC day,
// replaced when the day is computed again), so the network view adds workspaces up exactly: Brier score and its skill
// against the constant predictor μ(1 − μ), log loss, the ten-bin reliability diagram with Wilson intervals and ECE,
// calibration-in-the-large (mean p against μ), ROC-AUC from a 100-bin histogram of p, per decision band and per model
// version. A snapshot is "ready" from calibration_min_labels labelled orders (default 400, §9's minimum per arm). Each
// computed snapshot publishes shield.calibration.snapshot_computed. Aggregates only: no order, phone or customer.

// calibrationBins and histBins are the reliability diagram's bins and the ROC histogram's.
const (
	calibrationBins = 10
	histBins        = 100
)

// calGroup is the sums of one group of labelled orders.
type calGroup struct {
	Labelled int     `json:"labelled"`
	Refused  int     `json:"refused"`
	PSum     float64 `json:"p_sum"`
	BrierSum float64 `json:"brier_sum"`
}

func (g *calGroup) add(p float64, y float64) {
	g.Labelled++
	g.Refused += int(y)
	g.PSum += p
	g.BrierSum += (p - y) * (p - y)
}

func (g *calGroup) merge(o calGroup) {
	g.Labelled += o.Labelled
	g.Refused += o.Refused
	g.PSum += o.PSum
	g.BrierSum += o.BrierSum
}

// calBin is one reliability bin's sums.
type calBin struct {
	Labelled int     `json:"labelled"`
	Refused  int     `json:"refused"`
	PSum     float64 `json:"p_sum"`
}

// calHist is the histogram of p by label (ROC-AUC).
type calHist struct {
	Neg []int `json:"neg"`
	Pos []int `json:"pos"`
}

// calSnapshot is one workspace's (or the network's) calibration sums.
type calSnapshot struct {
	Day         string
	WindowStart time.Time
	WindowEnd   time.Time
	ComputedAt  time.Time
	Workspaces  int
	MinLabels   int
	All         calGroup
	LogLossSum  float64
	Bins        []calBin
	Bands       map[string]calGroup
	Models      map[string]calGroup
	Hist        calHist
}

func newCalSnapshot() calSnapshot {
	return calSnapshot{Bins: make([]calBin, calibrationBins), Bands: map[string]calGroup{}, Models: map[string]calGroup{},
		Hist: calHist{Neg: make([]int, histBins), Pos: make([]int, histBins)}}
}

// binOf is p's bin among n equal-width bins of [0, 1].
func binOf(p float64, n int) int {
	return max(0, min(n-1, int(p*float64(n))))
}

// add labels one order: p the assessment's probability, refused its outcome.
func (c *calSnapshot) add(p float64, refused bool, decision, model string) {
	y := 0.0
	if refused {
		y = 1
	}
	c.All.add(p, y)
	q := math.Min(math.Max(p, 1e-12), 1-1e-12) // p is in (0, 1) by the table's CHECK; guard the logarithm anyway
	c.LogLossSum += -(y*math.Log(q) + (1-y)*math.Log(1-q))
	b := &c.Bins[binOf(p, calibrationBins)]
	b.Labelled++
	b.Refused += int(y)
	b.PSum += p
	g := c.Bands[decision]
	g.add(p, y)
	c.Bands[decision] = g
	g = c.Models[model]
	g.add(p, y)
	c.Models[model] = g
	if h := binOf(p, histBins); refused {
		c.Hist.Pos[h]++
	} else {
		c.Hist.Neg[h]++
	}
}

// merge adds another snapshot's sums (the network view).
func (c *calSnapshot) merge(o calSnapshot) {
	c.All.merge(o.All)
	c.LogLossSum += o.LogLossSum
	for i := range c.Bins {
		if i < len(o.Bins) {
			c.Bins[i].Labelled += o.Bins[i].Labelled
			c.Bins[i].Refused += o.Bins[i].Refused
			c.Bins[i].PSum += o.Bins[i].PSum
		}
	}
	for k, g := range o.Bands {
		x := c.Bands[k]
		x.merge(g)
		c.Bands[k] = x
	}
	for k, g := range o.Models {
		x := c.Models[k]
		x.merge(g)
		c.Models[k] = x
	}
	for i := 0; i < histBins; i++ {
		if i < len(o.Hist.Neg) {
			c.Hist.Neg[i] += o.Hist.Neg[i]
		}
		if i < len(o.Hist.Pos) {
			c.Hist.Pos[i] += o.Hist.Pos[i]
		}
	}
	c.Workspaces++
	if o.ComputedAt.After(c.ComputedAt) {
		c.ComputedAt = o.ComputedAt
	}
	if c.WindowStart.IsZero() || o.WindowStart.Before(c.WindowStart) {
		c.WindowStart = o.WindowStart
	}
	if o.WindowEnd.After(c.WindowEnd) {
		c.WindowEnd = o.WindowEnd
	}
}

func ratio(a, n float64) *float64 {
	if n <= 0 {
		return nil
	}
	v := a / n
	return &v
}

// wilson is the Wilson 95 % interval of k successes in n.
func wilson(k, n int) (*float64, *float64) {
	if n == 0 {
		return nil, nil
	}
	const z = 1.959963984540054
	nf, ph := float64(n), float64(k)/float64(n)
	den := 1 + z*z/nf
	centre := (ph + z*z/(2*nf)) / den
	half := z * math.Sqrt(ph*(1-ph)/nf+z*z/(4*nf*nf)) / den
	lo, hi := math.Max(0, centre-half), math.Min(1, centre+half)
	return &lo, &hi
}

// auc is the ROC-AUC of the histogram (ties within a bin count half): nil without both labels.
func (h calHist) auc() *float64 {
	var pos, neg, below, sum float64
	for i := range h.Pos {
		pos += float64(h.Pos[i])
	}
	for i := range h.Neg {
		neg += float64(h.Neg[i])
	}
	if pos == 0 || neg == 0 {
		return nil
	}
	for i := 0; i < len(h.Pos) && i < len(h.Neg); i++ {
		sum += float64(h.Pos[i]) * (below + float64(h.Neg[i])/2)
		below += float64(h.Neg[i])
	}
	v := sum / (pos * neg)
	return &v
}

func groupOf(key string, g calGroup) contracts.CalibrationGroup {
	n := float64(g.Labelled)
	return contracts.CalibrationGroup{Key: key, Labelled: g.Labelled, Refused: g.Refused, MeanP: ratio(g.PSum, n),
		Observed: ratio(float64(g.Refused), n), Brier: ratio(g.BrierSum, n)}
}

func groups(m map[string]calGroup, order []string) []contracts.CalibrationGroup {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	rank := func(k string) int {
		for i, o := range order {
			if o == k {
				return i
			}
		}
		return len(order)
	}
	sort.Slice(keys, func(i, j int) bool {
		if ri, rj := rank(keys[i]), rank(keys[j]); ri != rj {
			return ri < rj
		}
		return keys[i] < keys[j]
	})
	out := make([]contracts.CalibrationGroup, 0, len(keys))
	for _, k := range keys {
		out = append(out, groupOf(k, m[k]))
	}
	return out
}

// report derives the metrics from the sums.
func (c calSnapshot) report() contracts.CalibrationReport {
	n := float64(c.All.Labelled)
	r := contracts.CalibrationReport{Day: c.Day, WindowStart: c.WindowStart, WindowEnd: c.WindowEnd, ComputedAt: c.ComputedAt,
		Workspaces: c.Workspaces, Labelled: c.All.Labelled, Refused: c.All.Refused, MinLabels: c.MinLabels,
		Ready:    c.MinLabels > 0 && c.All.Labelled >= c.MinLabels,
		BaseRate: ratio(float64(c.All.Refused), n), MeanP: ratio(c.All.PSum, n), Brier: ratio(c.All.BrierSum, n),
		LogLoss: ratio(c.LogLossSum, n), AUC: c.Hist.auc()}
	if r.BaseRate != nil {
		ref := *r.BaseRate * (1 - *r.BaseRate)
		r.Reference = &ref
		if ref > 0 {
			skill := 1 - *r.Brier/ref
			r.BrierSkill = &skill
		}
	}
	ece := 0.0
	for i, b := range c.Bins {
		bin := contracts.CalibrationBin{Lower: float64(i) / calibrationBins, Upper: float64(i+1) / calibrationBins, Labelled: b.Labelled,
			Refused: b.Refused, MeanP: ratio(b.PSum, float64(b.Labelled)), Observed: ratio(float64(b.Refused), float64(b.Labelled))}
		bin.Low, bin.High = wilson(b.Refused, b.Labelled)
		if bin.MeanP != nil && n > 0 {
			ece += float64(b.Labelled) / n * math.Abs(*bin.Observed-*bin.MeanP)
		}
		r.Bins = append(r.Bins, bin)
	}
	if n > 0 {
		r.ECE = &ece
	}
	r.Bands = groups(c.Bands, []string{string(contracts.DecisionAutoApprove), string(contracts.DecisionVoiceConfirm), string(contracts.DecisionAdvanceFee)})
	r.Models = groups(c.Models, []string{ModelVersion, ModelVersionDevice})
	return r
}

// --- computing ---------------------------------------------------------------------------------------------------

// labelledQuery is every labelled order of the window with its last assessment before the outcome.
const labelledQuery = `SELECT o.outcome, a.probability, a.decision, a.model_version
	FROM shield.local_outcomes o
	JOIN LATERAL (SELECT x.probability, x.decision, x.decision_basis, x.model_version FROM shield.assessments x
	               WHERE x.order_id = o.order_id AND x.trigger <> 'seed' AND x.created_at <= o.occurred_at
	               ORDER BY x.created_at DESC, x.id DESC LIMIT 1) a ON true
	WHERE o.occurred_at >= $1 AND o.occurred_at < $2 AND o.source <> 'seed' AND a.decision_basis <> 'prepaid'`

// calibrateTenant computes and stores the workspace's snapshot of today and publishes
// shield.calibration.snapshot_computed.
func (s *service) calibrateTenant(ctx context.Context, tenantID uuid.UUID) (contracts.CalibrationReport, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return contracts.CalibrationReport{}, err
	}
	now := s.now()
	c := newCalSnapshot()
	c.Day, c.WindowEnd, c.WindowStart, c.ComputedAt, c.MinLabels = now.Format(time.DateOnly), now.Add(time.Second),
		now.AddDate(0, 0, -cfg.CalibrationWindowDays), now, cfg.CalibrationMinLabels
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, labelledQuery, c.WindowStart, c.WindowEnd)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var outcome, decision, model string
			var p float64
			if err := rows.Scan(&outcome, &p, &decision, &model); err != nil {
				return err
			}
			c.add(p, outcome != OutcomeDelivered, decision, model)
		}
		return rows.Err()
	})
	if err != nil {
		return contracts.CalibrationReport{}, err
	}
	rep := c.report()
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var id uuid.UUID
		if err := tx.QueryRow(ctx, `INSERT INTO shield.calibration_snapshots (id, tenant_id, day, window_start, window_end, labelled, refused,
			p_sum, brier_sum, log_loss_sum, bins, bands, models, hist, min_labels, computed_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)
			ON CONFLICT (tenant_id, day) DO UPDATE SET window_start = EXCLUDED.window_start, window_end = EXCLUDED.window_end,
			  labelled = EXCLUDED.labelled, refused = EXCLUDED.refused, p_sum = EXCLUDED.p_sum, brier_sum = EXCLUDED.brier_sum,
			  log_loss_sum = EXCLUDED.log_loss_sum, bins = EXCLUDED.bins, bands = EXCLUDED.bands, models = EXCLUDED.models,
			  hist = EXCLUDED.hist, min_labels = EXCLUDED.min_labels, computed_at = EXCLUDED.computed_at
			RETURNING id`, ids.New(), tenantID, now.Truncate(24*time.Hour), c.WindowStart, c.WindowEnd, c.All.Labelled, c.All.Refused, c.All.PSum, c.All.BrierSum,
			c.LogLossSum, jsonb(c.Bins), jsonb(c.Bands), jsonb(c.Models), jsonb(c.Hist), c.MinLabels, c.ComputedAt).Scan(&id); err != nil {
			return err
		}
		return s.publish(ctx, tx, tenantID, EvCalibrationComputed, id.String(), calibrationEvent{SnapshotID: id, Day: c.Day,
			WindowStart: c.WindowStart, WindowEnd: c.WindowEnd, Labelled: rep.Labelled, Refused: rep.Refused, Brier: rep.Brier,
			BrierSkill: rep.BrierSkill, ECE: rep.ECE, AUC: rep.AUC, Ready: rep.Ready})
	})
	return rep, err
}

// calibrationEvent is the shield.calibration.snapshot_computed payload (aggregates only).
type calibrationEvent struct {
	SnapshotID  uuid.UUID `json:"snapshot_id"`
	Day         string    `json:"day"`
	WindowStart time.Time `json:"window_start"`
	WindowEnd   time.Time `json:"window_end"`
	Labelled    int       `json:"labelled"`
	Refused     int       `json:"refused"`
	Brier       *float64  `json:"brier"`
	BrierSkill  *float64  `json:"brier_skill"`
	ECE         *float64  `json:"ece"`
	AUC         *float64  `json:"auc"`
	Ready       bool      `json:"ready"`
}

// CalibrationResult is what one calibration pass did.
type CalibrationResult struct {
	Workspaces int      `json:"workspaces"`
	Computed   int      `json:"computed"`
	Failed     []string `json:"failed,omitempty"` // workspace ids whose snapshot failed (logged; the next day retries)
}

// calibrateAll computes today's snapshot of every workspace with a recorded outcome (or of one).
func (s *service) calibrateAll(ctx context.Context, only *uuid.UUID) (CalibrationResult, error) {
	var tenants []uuid.UUID
	if only != nil {
		tenants = []uuid.UUID{*only}
	} else {
		err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT DISTINCT tenant_id FROM shield.local_outcomes WHERE source <> 'seed' ORDER BY 1`)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var t uuid.UUID
				if err := rows.Scan(&t); err != nil {
					return err
				}
				tenants = append(tenants, t)
			}
			return rows.Err()
		})
		if err != nil {
			return CalibrationResult{}, err
		}
	}
	res := CalibrationResult{Workspaces: len(tenants)}
	for _, t := range tenants {
		if _, err := s.calibrateTenant(ctx, t); err != nil {
			if only != nil {
				return res, err
			}
			s.d.Log.Warn("shield: calibration snapshot failed", "tenant", t, "err", err)
			res.Failed = append(res.Failed, t.String())
			continue
		}
		res.Computed++
	}
	return res, nil
}

func (s *service) runCalibration(ctx context.Context, _ jobs.Job) error {
	res, err := s.calibrateAll(ctx, nil)
	if err == nil {
		s.d.Log.Info("shield: calibration snapshots computed", "workspaces", res.Workspaces, "computed", res.Computed, "failed", len(res.Failed))
	}
	return err
}

// --- reading (contracts.RiskCalibration, GET /v1/shield/calibration) --------------------------------------------------

const snapshotCols = `tenant_id, day, window_start, window_end, labelled, refused, p_sum, brier_sum, log_loss_sum, bins, bands,
	models, hist, min_labels, computed_at`

func scanSnapshot(row pgx.Row) (uuid.UUID, calSnapshot, error) {
	c := newCalSnapshot()
	var tenant uuid.UUID
	var day time.Time
	var bins, bands, models, hist []byte
	err := row.Scan(&tenant, &day, &c.WindowStart, &c.WindowEnd, &c.All.Labelled, &c.All.Refused, &c.All.PSum, &c.All.BrierSum,
		&c.LogLossSum, &bins, &bands, &models, &hist, &c.MinLabels, &c.ComputedAt)
	if err != nil {
		return tenant, c, err
	}
	c.Day = day.Format(time.DateOnly)
	for _, f := range []struct {
		b []byte
		v any
	}{{bins, &c.Bins}, {bands, &c.Bands}, {models, &c.Models}, {hist, &c.Hist}} {
		if err := json.Unmarshal(f.b, f.v); err != nil {
			return tenant, c, err
		}
	}
	if len(c.Bins) != calibrationBins {
		c.Bins = append(c.Bins, make([]calBin, max(0, calibrationBins-len(c.Bins)))...)[:calibrationBins]
	}
	for _, h := range []*[]int{&c.Hist.Neg, &c.Hist.Pos} {
		if len(*h) != histBins {
			*h = append(*h, make([]int, max(0, histBins-len(*h)))...)[:histBins]
		}
	}
	return tenant, c, nil
}

// Calibration implements contracts.RiskCalibration: the workspace's latest snapshot and up to history earlier days.
func (s *service) Calibration(ctx context.Context, tenantID uuid.UUID, history int) (contracts.CalibrationView, error) {
	history = max(0, min(history, 366))
	out := contracts.CalibrationView{History: []contracts.CalibrationPoint{}}
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+snapshotCols+` FROM shield.calibration_snapshots ORDER BY day DESC LIMIT $1`, history+1)
		if err != nil {
			return err
		}
		defer rows.Close()
		for i := 0; rows.Next(); i++ {
			_, c, err := scanSnapshot(rows)
			if err != nil {
				return err
			}
			rep := c.report()
			if i == 0 {
				out.Latest = &rep
			}
			out.History = append(out.History, contracts.CalibrationPoint{Day: rep.Day, Labelled: rep.Labelled, Brier: rep.Brier,
				BrierSkill: rep.BrierSkill, ECE: rep.ECE})
		}
		return rows.Err()
	})
	return out, err
}

// NetworkCalibration implements contracts.RiskCalibration: every workspace's latest snapshot added up (ops), shown only
// from contracts.CalibrationMinWorkspaces workspaces with labelled orders (unaudited view: no single workspace's figures).
func (s *service) NetworkCalibration(ctx context.Context) (contracts.NetworkCalibration, error) {
	out := contracts.NetworkCalibration{MinWorkspaces: contracts.CalibrationMinWorkspaces}
	total := newCalSnapshot()
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT ON (tenant_id) `+snapshotCols+` FROM shield.calibration_snapshots
			ORDER BY tenant_id, day DESC`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			_, c, err := scanSnapshot(rows)
			if err != nil {
				return err
			}
			total.merge(c)
			if total.MinLabels == 0 || c.MinLabels < total.MinLabels {
				total.MinLabels = c.MinLabels
			}
			rep := c.report()
			out.Spread.Add(rep) // counted, never named (the workspace's own view is audited by ops)
			if rep.Labelled > 0 {
				out.Contributing++
			}
		}
		return rows.Err()
	})
	if err != nil {
		return out, err
	}
	if out.Contributing < contracts.CalibrationMinWorkspaces {
		// the k-threshold of the view: the sums and the verdicts would be one or two workspaces' own figures
		out.Suppressed = out.Spread.Workspaces > 0
		out.Spread = contracts.CalibrationSpread{Workspaces: out.Spread.Workspaces}
		return out, nil
	}
	rep := total.report()
	out.Combined = &rep
	return out, nil
}

// getCalibration is GET /v1/shield/calibration?history=30: the workspace's latest snapshot and its history.
func (m *Module) getCalibration(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenantOf(r)
	if err != nil {
		return err
	}
	// the workspace's labelled orders and Brier figures have no branch form (BUG-1502; security.md §3.3)
	if err := httpx.BranchScopeFrom(r.Context()).RequireUnscoped("the fraud-score calibration"); err != nil {
		return err
	}
	history := 30
	if v := r.URL.Query().Get("history"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 366 {
			return apperr.Invalid("invalid query", apperr.Field("history", "out_of_range", "0 to 366 days"))
		}
		history = n
	}
	v, err := m.svc.Calibration(r.Context(), tid, history)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}
