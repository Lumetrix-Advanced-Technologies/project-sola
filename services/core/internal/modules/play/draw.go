package play

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/google/uuid"
)

// ------------------------------------------------------------------------------------------------
// Weighted, budget-aware selection (the fairness core). Pure and deterministic given the roll.
// ------------------------------------------------------------------------------------------------

// Exclusion reasons recorded in the audit trail.
const (
	ExclZeroWeight  = "zero_weight"
	ExclStock       = "stock"
	ExclBudget      = "budget"
	ExclDailyBudget = "daily_budget"
)

// Candidate is a prize that can be drawn right now.
type Candidate struct {
	Prize Prize
	Cost  int64
}

// Exclusion records why an active prize could not be drawn.
type Exclusion struct {
	PrizeID uuid.UUID `json:"prize_id"`
	Reason  string    `json:"reason" ts:"ExclusionReason"`
}

// Limits are the spendable amounts left; nil = unlimited.
type Limits struct {
	Budget *int64 // campaign budget remaining
	Daily  *int64 // tenant daily budget remaining
}

// BuildCandidates keeps the active prizes that still have stock and fit within both budgets (a prize
// whose expected cost is 0 always fits). Order is preserved.
func BuildCandidates(prizes []Prize, m CostModel, lim Limits) ([]Candidate, []Exclusion) {
	var cands []Candidate
	var excl []Exclusion
	for _, p := range prizes {
		if !p.Active {
			continue
		}
		cost := p.ExpectedCost(m)
		switch {
		case p.Weight <= 0:
			excl = append(excl, Exclusion{p.ID, ExclZeroWeight})
		case p.Exhausted():
			excl = append(excl, Exclusion{p.ID, ExclStock})
		case lim.Budget != nil && cost > *lim.Budget:
			excl = append(excl, Exclusion{p.ID, ExclBudget})
		case lim.Daily != nil && cost > *lim.Daily:
			excl = append(excl, Exclusion{p.ID, ExclDailyBudget})
		default:
			cands = append(cands, Candidate{Prize: p, Cost: cost})
		}
	}
	return cands, excl
}

// IntnFunc returns a uniform integer in [0, n).
type IntnFunc func(n int64) (int64, error)

// CryptoIntn is the production IntnFunc: crypto/rand with rejection sampling (no modulo bias).
func CryptoIntn(n int64) (int64, error) {
	if n <= 0 {
		return 0, errors.New("play: intn needs n > 0")
	}
	un := uint64(n)
	thresh := -un % un // values below it would bias the result
	var b [8]byte
	for {
		if _, err := rand.Read(b[:]); err != nil {
			return 0, fmt.Errorf("play: random source: %w", err)
		}
		if v := binary.BigEndian.Uint64(b[:]); v >= thresh {
			return int64(v % un), nil
		}
	}
}

// Draw is the result of one weighted selection.
type Draw struct {
	Index int   // into the candidates slice
	Roll  int64 // uniform in [0, Total)
	Total int64 // sum of candidate weights
}

// DrawPrize picks a candidate with probability weight/Σweights using cumulative weights: the winner is the
// first candidate whose running total exceeds the roll. ErrExhausted when nothing can be drawn.
func DrawPrize(cands []Candidate, intn IntnFunc) (Draw, error) {
	var total int64
	for _, c := range cands {
		total += int64(c.Prize.Weight)
	}
	if len(cands) == 0 || total <= 0 {
		return Draw{}, errExhausted
	}
	roll, err := intn(total)
	if err != nil {
		return Draw{}, err
	}
	return Draw{Index: pickByRoll(cands, roll), Roll: roll, Total: total}, nil
}

func pickByRoll(cands []Candidate, roll int64) int {
	var run int64
	for i, c := range cands {
		run += int64(c.Prize.Weight)
		if roll < run {
			return i
		}
	}
	return len(cands) - 1
}

// AuditCandidate is a drawable prize as recorded in the audit trail.
type AuditCandidate struct {
	PrizeID   uuid.UUID `json:"prize_id"`
	Weight    int       `json:"weight"`
	CostMinor int64     `json:"cost_minor"`
}

// PlayAudit is the deterministic audit record stored with every play: given Candidates (in order) and
// Roll, the winner is Replay() — anyone can re-derive the result.
type PlayAudit struct {
	Algo                 string           `json:"algo"`
	Roll                 int64            `json:"roll"`
	TotalWeight          int64            `json:"total_weight"`
	Candidates           []AuditCandidate `json:"candidates"`
	Excluded             []Exclusion      `json:"excluded,omitempty"`
	BudgetRemainingMinor *int64           `json:"budget_remaining_minor,omitempty"`
	DailyRemainingMinor  *int64           `json:"daily_remaining_minor,omitempty"`
}

// AuditAlgo names the selection algorithm recorded in PlayAudit.Algo.
const AuditAlgo = "cumulative-weights-v1"

func newAudit(cands []Candidate, excl []Exclusion, d Draw, lim Limits) PlayAudit {
	a := PlayAudit{Algo: AuditAlgo, Roll: d.Roll, TotalWeight: d.Total, Excluded: excl,
		BudgetRemainingMinor: lim.Budget, DailyRemainingMinor: lim.Daily}
	for _, c := range cands {
		a.Candidates = append(a.Candidates, AuditCandidate{PrizeID: c.Prize.ID, Weight: c.Prize.Weight, CostMinor: c.Cost})
	}
	return a
}

// Replay re-derives the winning prize id from the recorded candidates and roll (uuid.Nil if inconsistent).
func (a PlayAudit) Replay() uuid.UUID {
	var run int64
	for _, c := range a.Candidates {
		run += int64(c.Weight)
		if a.Roll < run {
			return c.PrizeID
		}
	}
	return uuid.Nil
}
