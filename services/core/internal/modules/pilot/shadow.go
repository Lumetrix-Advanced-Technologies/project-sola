package pilot

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// The dry run's shadow log (task C6, ADR-0030 §6): a policy in dry_run records every proposal with what the autopilot
// WOULD have done — would_have act, approve, suggest or refused — and runs nothing (runtime.go: status dry_run, never a
// job, never an approval). GET /v1/pilot/shadow sums the dry run per action over the last days with its amounts, beside
// its newest entries, so the owner sees before "act" what it would have done and for how much: the console's Activity
// page shows it above the proposals. The seven dry-run days before "act" (D-1681, policies.go setPolicy) are counted on
// the policy; the shadow log is their evidence.

// ShadowOutcome is one would-have of an action's dry run: how many, and their amount in the workspace's currency
// (proposals in another currency are counted, not summed).
type ShadowOutcome struct {
	Count       int   `json:"count"`
	AmountMinor int64 `json:"amount_minor"`
	// LargestMinor is the largest single amount.
	LargestMinor int64 `json:"largest_minor"`
}

// ShadowAction is one action's dry run over the period.
type ShadowAction struct {
	Action   string `json:"action"`
	Title    string `json:"title"`
	MoneyOut bool   `json:"money_out"`
	// Mode is the workspace policy's mode now; DryRunDays its last dry run's whole days; ActReady: seven of them, or an
	// owner's override on record.
	Mode       PilotMode `json:"mode"`
	DryRunDays int       `json:"dry_run_days"`
	ActReady   bool      `json:"act_ready"`
	// WouldHave: per outcome (act, approve, suggest, refused) what the dry run would have done.
	WouldHave map[string]ShadowOutcome `json:"would_have" ts:"{ act?: PilotShadowOutcome; approve?: PilotShadowOutcome; suggest?: PilotShadowOutcome; refused?: PilotShadowOutcome }"`
	Total     int                      `json:"total"`
}

// ShadowView is GET /v1/pilot/shadow?days=7&action=.
type ShadowView struct {
	Days     int            `json:"days"`
	Since    time.Time      `json:"since"`
	Currency string         `json:"currency"`
	Actions  []ShadowAction `json:"actions"`
	// Items: the newest dry-run proposals of the period (at most 50), with their amounts and would_have.
	Items []Proposal `json:"items"`
}

// shadow is GET /v1/pilot/shadow: a branch-scoped caller sees its branches' dry run only.
func (s *service) shadow(ctx context.Context, tenantID uuid.UUID, p httpx.Principal, days int, action string) (ShadowView, error) {
	if days == 0 {
		days = DryRunDays
	}
	if days < 1 || days > 30 {
		return ShadowView{}, apperr.Invalid("invalid filter", apperr.Field("days", "invalid", "1 to 30"))
	}
	if action != "" {
		if _, ok := ActionByCode(action); !ok {
			return ShadowView{}, errUnknownAction(action)
		}
	}
	cur, _, _, err := s.workspace(ctx, tenantID)
	if err != nil {
		return ShadowView{}, err
	}
	rows, err := s.policyRows(ctx, tenantID)
	if err != nil {
		return ShadowView{}, err
	}
	now := s.d.Clock.Now()
	since := now.Add(-time.Duration(days) * 24 * time.Hour)
	v := ShadowView{Days: days, Since: since, Currency: cur, Actions: []ShadowAction{}, Items: []Proposal{}}
	scope := p.BranchScope()
	byAction := map[string]*ShadowAction{}
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		where := ` WHERE tenant_id=$1 AND status='dry_run' AND created_at >= $2 AND ($3 = '' OR action = $3)`
		args := []any{tenantID, since, action}
		if !scope.Unscoped() {
			args = append(args, scope.IDs())
			where += ` AND branch_id = ANY($4)`
		}
		curArg := "$" + strconv.Itoa(len(args)+1) // the workspace's currency: amounts in it are summed
		sums, err := tx.Query(ctx, `SELECT action, outcome, count(*), COALESCE(sum(amount_minor) FILTER (WHERE currency = `+curArg+`), 0),
				COALESCE(max(amount_minor) FILTER (WHERE currency = `+curArg+`), 0)
			FROM pilot.proposals`+where+` GROUP BY action, outcome`, append(slices.Clone(args), cur)...)
		if err != nil {
			return err
		}
		for sums.Next() {
			var code, outcome string
			var o ShadowOutcome
			if err := sums.Scan(&code, &outcome, &o.Count, &o.AmountMinor, &o.LargestMinor); err != nil {
				sums.Close()
				return err
			}
			sa := byAction[code]
			if sa == nil {
				sa = &ShadowAction{Action: code, WouldHave: map[string]ShadowOutcome{}}
				byAction[code] = sa
			}
			sa.WouldHave[outcome] = o
			sa.Total += o.Count
		}
		sums.Close()
		if err := sums.Err(); err != nil {
			return err
		}
		items, err := tx.Query(ctx, `SELECT `+proposalCols+` FROM pilot.proposals`+where+` ORDER BY created_at DESC, id DESC LIMIT 50`, args...)
		if err != nil {
			return err
		}
		defer items.Close()
		for items.Next() {
			pr, err := scanProposal(items)
			if err != nil {
				return err
			}
			v.Items = append(v.Items, pr)
		}
		return items.Err()
	})
	if err != nil {
		return ShadowView{}, err
	}
	for _, a := range catalogue { // catalogue order; an action without a dry run in the period is left out
		sa := byAction[a.Code]
		if sa == nil {
			continue
		}
		pol := resolvePolicy(rows, a.Code, nil, cur)
		sa.Title, sa.MoneyOut, sa.Mode = a.Title, a.MoneyOut, pol.Mode
		sa.DryRunDays, sa.ActReady = int(pol.dryRunFor(now)/(24*time.Hour)), pol.dryRunDone(now) || pol.ActOverrideAt != nil
		v.Actions = append(v.Actions, *sa)
	}
	slices.SortStableFunc(v.Actions, func(a, b ShadowAction) int { return b.Total - a.Total })
	return v, nil
}
