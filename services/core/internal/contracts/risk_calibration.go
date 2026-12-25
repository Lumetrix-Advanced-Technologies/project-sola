// Owned by module shield. Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// RiskCalibration is provided by shield (public beta D6, 2026-12-25; kb/architecture/fraud-scoring.md §9): how well the
// refusal probabilities shield gave matched what happened. Shield's daily job shield.calibration_snapshot labels every
// cash-on-delivery order that finished in the trailing calibration window (delivered 0, refused or returned 1; prepaid
// orders and seeded demo data left out) with the last assessment made before it finished, and keeps per workspace and
// day the sums the metrics are made of (aggregates only: no order, phone or customer). Consumed by ops (the network
// view and a workspace's view). Read-only.
type RiskCalibration interface {
	// Calibration is one workspace's latest snapshot and its history (up to history earlier days, newest first).
	Calibration(ctx context.Context, tenantID uuid.UUID, history int) (CalibrationView, error)
	// NetworkCalibration combines every workspace's latest snapshot (sums added, metrics recomputed) and counts the
	// workspaces by verdict, only once at least CalibrationMinWorkspaces workspaces have labelled orders (suppressed
	// otherwise). It names no workspace: one workspace's figures are read with Calibration, which ops audits.
	NetworkCalibration(ctx context.Context) (NetworkCalibration, error)
}

// CalibrationReport is one calibration snapshot, its metrics derived from the stored sums. A metric is nil when it is
// undefined (no labelled order; a Brier skill score where every order had the same outcome).
type CalibrationReport struct {
	Day         string    `json:"day"` // YYYY-MM-DD (UTC) the snapshot was computed for; "" for a combined report
	WindowStart time.Time `json:"window_start"`
	WindowEnd   time.Time `json:"window_end"`
	ComputedAt  time.Time `json:"computed_at"`
	Workspaces  int       `json:"workspaces,omitempty"` // a combined report: the snapshots it adds up
	Labelled    int       `json:"labelled"`             // orders with an outcome and an assessment before it
	Refused     int       `json:"refused"`              // refused or returned (y = 1)
	BaseRate    *float64  `json:"base_rate"`            // observed refusal rate μ
	MeanP       *float64  `json:"mean_p"`               // calibration-in-the-large: mean predicted p against μ
	Brier       *float64  `json:"brier"`                // (1/N) Σ (p − y)²
	Reference   *float64  `json:"reference"`            // μ(1 − μ): the Brier score of always predicting μ
	BrierSkill  *float64  `json:"brier_skill"`          // 1 − Brier/Reference: above 0 beats the constant predictor
	LogLoss     *float64  `json:"log_loss"`
	ECE         *float64  `json:"ece"` // expected calibration error over the ten bins
	AUC         *float64  `json:"auc"` // ROC-AUC (from a 100-bin histogram of p)
	MinLabels   int       `json:"min_labels"`
	// Ready: at least MinLabels labelled orders, the evidence a change of the scoring weights needs (runbook).
	Ready  bool               `json:"ready"`
	Bins   []CalibrationBin   `json:"bins"`   // the reliability diagram: ten equal-width bins of p
	Bands  []CalibrationGroup `json:"bands"`  // per decision (selective labels: report per band)
	Models []CalibrationGroup `json:"models"` // per model_version (srs-2, srs-2.1)
}

// CalibrationBin is one bin of the reliability diagram.
type CalibrationBin struct {
	Lower    float64  `json:"lower"`
	Upper    float64  `json:"upper"`
	Labelled int      `json:"labelled"`
	Refused  int      `json:"refused"`
	MeanP    *float64 `json:"mean_p"`
	Observed *float64 `json:"observed"`
	Low      *float64 `json:"low"`  // Wilson 95 % interval of Observed
	High     *float64 `json:"high"` // Wilson 95 % interval of Observed
}

// CalibrationGroup is the figures of one decision band or one model version.
type CalibrationGroup struct {
	Key      string   `json:"key"`
	Labelled int      `json:"labelled"`
	Refused  int      `json:"refused"`
	MeanP    *float64 `json:"mean_p"`
	Observed *float64 `json:"observed"`
	Brier    *float64 `json:"brier"`
}

// CalibrationView is a workspace's latest snapshot (nil before the first one) and its history.
type CalibrationView struct {
	Latest  *CalibrationReport `json:"latest"`
	History []CalibrationPoint `json:"history"`
}

// CalibrationPoint is one day of a workspace's history.
type CalibrationPoint struct {
	Day        string   `json:"day"`
	Labelled   int      `json:"labelled"`
	Brier      *float64 `json:"brier"`
	BrierSkill *float64 `json:"brier_skill"`
	ECE        *float64 `json:"ece"`
}

// CalibrationMinWorkspaces is how many workspaces with labelled orders the network calibration view needs before it
// shows its sums or its verdict counts (the k-threshold of the view; D6 review). With one workspace the combined
// figures would be that workspace's, and with two an audited read of one plus the unaudited view would give the
// other's: below the threshold the view says only how many workspaces have a snapshot. From three, isolating one
// workspace's figures takes audited reads of every other one.
const CalibrationMinWorkspaces = 3

// NetworkCalibration is every workspace's latest snapshot added up, and how many workspaces stand where. Aggregates
// only, with no workspace named: one workspace's figures are business data, read through Calibration (ops audits that
// read, with the operator's reason, as ops.tenant_data.viewed). Below MinWorkspaces workspaces with labelled orders
// it is Suppressed: Combined is nil and Spread carries only Workspaces.
type NetworkCalibration struct {
	Combined      *CalibrationReport `json:"combined"` // nil before any snapshot, or while suppressed
	Spread        CalibrationSpread  `json:"spread"`
	Suppressed    bool               `json:"suppressed"`     // fewer than MinWorkspaces workspaces have labelled orders
	Contributing  int                `json:"contributing"`   // workspaces with labelled orders in their latest snapshot
	MinWorkspaces int                `json:"min_workspaces"` // CalibrationMinWorkspaces
}

// CalibrationSpread counts the workspaces with a snapshot by what their latest one says (the verdicts of the screens:
// sdk calibrationVerdict).
type CalibrationSpread struct {
	Workspaces int `json:"workspaces"` // with a snapshot
	None       int `json:"none"`       // no labelled order in the window
	Gathering  int `json:"gathering"`  // labelled orders, fewer than min_labels
	Skilled    int `json:"skilled"`    // ready, Brier skill above 0
	Unskilled  int `json:"unskilled"`  // ready, Brier skill 0 or below (or undefined)
}

// Add counts one workspace's latest report.
func (s *CalibrationSpread) Add(r CalibrationReport) {
	s.Workspaces++
	switch {
	case r.Labelled == 0:
		s.None++
	case !r.Ready:
		s.Gathering++
	case r.BrierSkill != nil && *r.BrierSkill > 0:
		s.Skilled++
	default:
		s.Unskilled++
	}
}
