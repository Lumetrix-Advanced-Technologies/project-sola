package pilot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// The anomaly stop (task C7, ADR-0030 §7): when an action has an unusual day the runtime PAUSES it before it runs, so a
// broken rule, a flood of source events or a misread amount cannot run on and on. Per workspace and action, against a
// rolling seven-day baseline — the decisions to act or approve of the seven workspace days before today, live or
// rehearsed by a dry run (so the seven dry-run days before "act" are the baseline):
//
//   - anomaly_single_amount: one amount above 2 × the largest amount approved (run, or approved by a person) in the
//     last 30 days, and above the currency's two-step threshold (a Tk 300 order after a Tk 120 one is no anomaly);
//   - anomaly_day_count: today's decisions above max(3 × the baseline's daily average, the policy's day count limit,
//     10): with a day limit the owner already said how many are fine;
//   - anomaly_day_amount: with a baseline amount, today's amount above max(3 × its daily average, the policy's day
//     amount limit, the two-step threshold).
//
// The floors are a deliberate departure from the task's bare "2 × the largest approved" and "3 × the baseline": with
// nothing approved in 30 days there is no largest amount and the single-amount trigger does not fire, and no trigger
// fires at ten decisions a day or fewer or below the two-step threshold. The first large amount of a new or quiet
// action is then held by the policy's own max_amount_minor and, for money out above the threshold, by the two-step
// approval a person gives (money out is never "act" above it); see pilot.md §10.
//
// A dry run's decision to act or approve is weighed too, as its day would have been had it run, but never pauses
// (nothing runs): its would_have reads refused with the trigger as its reason, so the shadow log shows the day a live
// run would have stopped. A live proposal that tips it is refused with the trigger as its reason, and in the same
// transaction the workspace's policy is paused (paused_at, the trigger and its numbers), so every branch stops too, and
// the job pilot.anomaly is enqueued: it opens an ops incident (ops' contracts.Incidents, once per pause: its key is the
// policy and the pause; the pause holds without it), tells the owners (notify's urgent pilot_anomaly, email and SMS)
// and narrows the agent principal to the actions still executing. A paused policy runs at off (Policy.EffectiveMode;
// queued and approved proposals are skipped with action_paused when their job decides them again) until an owner or
// admin resumes it (POST /v1/pilot/policies/{action}/resume), which keeps the mode and limits the owner set.

// AnomalyReason is one of the reasons of the anomaly stop (on the refused proposal, and the pause's paused_reason) below.
type AnomalyReason = string

// Reasons of the anomaly stop (on the refused proposal, and the pause's paused_reason).
const (
	ReasonAnomalySingleAmount AnomalyReason = "anomaly_single_amount"
	ReasonAnomalyDayCount     AnomalyReason = "anomaly_day_count"
	ReasonAnomalyDayAmount    AnomalyReason = "anomaly_day_amount"
)

const (
	anomalyBaselineDays  = 7                   // the rolling baseline, in workspace days before today
	anomalyDayFactor     = 3                   // a day above 3 × the baseline's daily average
	anomalyAmountFactor  = 2                   // one amount above 2 × the largest approved
	anomalyMinDailyCount = 10                  // never an anomaly at ten decisions a day or fewer
	anomalyLargestWindow = 30 * 24 * time.Hour // the largest approved amount of the last 30 days
)

// JobAnomaly opens the incident, tells the owners and narrows the agent principal after a pause (one per pause).
const JobAnomaly = "pilot.anomaly"

// AnomalyTemplate is notify's template of a pause.
const AnomalyTemplate = "pilot_anomaly"

// Audit actions of the pause.
const (
	AuditPolicyPaused  = "pilot.policy.paused"
	AuditPolicyResumed = "pilot.policy.resumed"
)

// anomalyStats is what the anomaly stop weighs: the baseline (the seven days before today: count and amount, in the
// amount's currency) and today's live decisions before this one, and the largest amount approved in 30 days.
type anomalyStats struct {
	BaselineCount  int64
	BaselineAmount int64
	DayCount       int64
	DayAmount      int64
	Largest        int64
}

// anomalyHit is a pause: its trigger and the numbers behind it (kept on the policy and shown to the owner).
type anomalyHit struct {
	Reason string
	Detail map[string]any
}

// anomalyStats reads the numbers of one action (lockAction held: every earlier decision is counted). For a live
// decision (dry false) today counts the live decisions and the largest amount is one run or approved by a person; for a
// dry run's rehearsal (dry true) today counts every decision, live and rehearsed, and the largest amount also counts
// the amounts a dry run would have run ("act"), so a rehearsed day is weighed as it would have been had it run.
func (store) anomalyStats(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, action, currency string, dayStart, now time.Time,
	dry bool) (anomalyStats, error) {
	var st anomalyStats
	from := dayStart.AddDate(0, 0, -anomalyBaselineDays)
	if err := tx.QueryRow(ctx, `SELECT
			count(*) FILTER (WHERE created_at < $3),
			COALESCE(sum(amount_minor) FILTER (WHERE created_at < $3 AND currency = $5), 0),
			count(*) FILTER (WHERE created_at >= $3 AND ($7 OR NOT dry_run)),
			COALESCE(sum(amount_minor) FILTER (WHERE created_at >= $3 AND ($7 OR NOT dry_run) AND currency = $5), 0)
		FROM pilot.proposals
		WHERE tenant_id=$1 AND action=$2 AND created_at >= $4 AND created_at <= $6 AND outcome IN ('act', 'approve')`,
		tenantID, action, dayStart, from, currency, now, dry).Scan(&st.BaselineCount, &st.BaselineAmount, &st.DayCount, &st.DayAmount); err != nil {
		return anomalyStats{}, err
	}
	if currency == "" {
		return st, nil
	}
	err := tx.QueryRow(ctx, `SELECT COALESCE(max(p.amount_minor), 0) FROM pilot.proposals p
		WHERE p.tenant_id=$1 AND p.action=$2 AND p.created_at >= $3 AND p.currency = $4
		  AND ((NOT p.dry_run AND (p.status = 'executed' OR EXISTS (SELECT 1 FROM pilot.approvals a
		        WHERE a.tenant_id = p.tenant_id AND a.proposal_id = p.id AND a.status = 'approved')))
		    OR ($5 AND p.dry_run AND p.outcome = 'act'))`,
		tenantID, action, now.Add(-anomalyLargestWindow), currency, dry).Scan(&st.Largest)
	return st, err
}

// anomalyOf is the anomaly stop's rule (pure): ws is the workspace's policy (its day limits), amount the proposal's
// (nil: none), st the numbers before this proposal. nil: no anomaly.
func anomalyOf(ws Policy, amount *money.Amount, st anomalyStats) *anomalyHit {
	var floor int64 // the currency's two-step threshold: below it a day or an amount is never an anomaly
	cur := ""
	if amount != nil {
		floor, _ = TwoStepThreshold(amount.Currency)
		cur = money.New(0, amount.Currency).Currency
	}
	perDay := float64(st.BaselineCount) / anomalyBaselineDays
	base := map[string]any{"baseline_days": anomalyBaselineDays, "baseline_count": st.BaselineCount, "baseline_per_day": round2(perDay)}
	with := func(kv ...any) map[string]any {
		out := make(map[string]any, len(base)+len(kv)/2)
		for k, v := range base {
			out[k] = v
		}
		for i := 0; i+1 < len(kv); i += 2 {
			out[kv[i].(string)] = kv[i+1]
		}
		return out
	}
	if amount != nil && st.Largest > 0 {
		limit := max(anomalyAmountFactor*st.Largest, floor)
		if amount.Minor > limit {
			return &anomalyHit{Reason: ReasonAnomalySingleAmount, Detail: with("amount_minor", amount.Minor, "currency", cur,
				"largest_approved_minor", st.Largest, "threshold_minor", limit)}
		}
	}
	day := st.DayCount + 1
	limit := math.Max(anomalyDayFactor*perDay, anomalyMinDailyCount)
	if ws.DailyCount != nil {
		limit = math.Max(limit, float64(*ws.DailyCount))
	}
	if float64(day) > limit {
		return &anomalyHit{Reason: ReasonAnomalyDayCount, Detail: with("day_count", day, "threshold", round2(limit))}
	}
	if amount != nil && st.BaselineAmount > 0 {
		perDayAmount := float64(st.BaselineAmount) / anomalyBaselineDays
		limit := math.Max(anomalyDayFactor*perDayAmount, float64(floor))
		if ws.DailyAmountMinor != nil && sameCurrency(ws.Currency, amount.Currency) {
			limit = math.Max(limit, float64(*ws.DailyAmountMinor))
		}
		if dayAmount := st.DayAmount + amount.Minor; float64(dayAmount) > limit {
			return &anomalyHit{Reason: ReasonAnomalyDayAmount, Detail: with("day_amount_minor", dayAmount, "currency", cur,
				"baseline_amount_minor", st.BaselineAmount, "threshold_minor", int64(math.Ceil(limit)))}
		}
	}
	return nil
}

func round2(f float64) float64 { return math.Round(f*100) / 100 }

// workspacePolicy is the workspace's policy above a resolved one (itself for the workspace's).
func workspacePolicy(pol Policy) Policy {
	if pol.Ceiling != nil {
		return *pol.Ceiling
	}
	return pol
}

// checkAnomaly weighs one decision to act or approve, live or a dry run's rehearsal (inside the proposal's
// transaction, lockAction held).
func (s *service) checkAnomaly(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, a *Action, pol Policy, amount *money.Amount,
	loc *time.Location, now time.Time, dry bool) (*anomalyHit, error) {
	cur := ""
	if amount != nil {
		cur = money.New(0, amount.Currency).Currency
	}
	st, err := s.st.anomalyStats(ctx, tx, tenantID, a.Code, cur, clock.StartOfDayIn(now, loc), now, dry)
	if err != nil {
		return nil, err
	}
	return anomalyOf(workspacePolicy(pol), amount, st), nil
}

type anomalyJob struct {
	PolicyID   uuid.UUID `json:"policy_id"`
	ProposalID uuid.UUID `json:"proposal_id"`
}

// pauseForAnomaly pauses the workspace's policy of the proposal's action (inside the proposal's transaction, after the
// proposal was recorded as refused), audits it and enqueues pilot.anomaly. Already paused: nothing more.
func (s *service) pauseForAnomaly(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, pol Policy, p Proposal, hit anomalyHit, now time.Time) error {
	ws := workspacePolicy(pol)
	if ws.ID == nil { // no row: off, so never executing (fail closed: nothing to pause)
		return nil
	}
	detail, err := json.Marshal(hit.Detail)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE pilot.policies SET paused_at=$3, paused_reason=$4, paused_detail=$5, paused_incident=NULL,
			version=version+1, updated_at=$3
		WHERE tenant_id=$1 AND id=$2 AND paused_at IS NULL`, tenantID, *ws.ID, now, hit.Reason, detail)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	if _, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobAnomaly, Payload: jobs.MustJSON(anomalyJob{PolicyID: *ws.ID, ProposalID: p.ID}),
		UniqueKey: fmt.Sprintf("pilot:anomaly:%s:%d", *ws.ID, now.Unix())}); err != nil {
		return err
	}
	return s.d.Audit.Record(ctx, tx, audit.Entry{Actor: audit.System(ModuleID), Action: AuditPolicyPaused, Resource: "pilot.policy",
		ResourceID: policyResource(ws), RequestID: RequestIDOf(p.ID), At: now,
		After: map[string]any{"action": p.Action, "reason": hit.Reason, "detail": hit.Detail, "proposal_id": p.ID}})
}

// policyByID reads one policy row (ok false: none).
func (store) policyByID(ctx context.Context, tx pgx.Tx, tenantID, id uuid.UUID, forUpdate bool) (Policy, bool, error) {
	q := `SELECT ` + policyCols + ` FROM pilot.policies WHERE tenant_id=$1 AND id=$2`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	p, err := scanPolicy(tx.QueryRow(ctx, q, tenantID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Policy{}, false, nil
	}
	return p, err == nil, err
}

// runAnomaly is the job pilot.anomaly: the incident (once: its code is kept on the pause), the owners told (notify's
// dedupe key: once per pause), the agent principal narrowed to the actions still executing. Resumed meanwhile: done.
func (s *service) runAnomaly(ctx context.Context, j jobs.Job) error {
	var in anomalyJob
	if err := j.Decode(&in); err != nil || j.TenantID == nil || in.PolicyID == uuid.Nil {
		return jobs.Permanent(fmt.Errorf("pilot: bad anomaly payload: %v", err))
	}
	tid := *j.TenantID
	ctx = audit.WithActor(ctx, audit.System(ModuleID))
	var pol Policy
	var found bool
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		pol, found, err = s.st.policyByID(ctx, tx, tid, in.PolicyID, false)
		return err
	}); err != nil {
		return err
	}
	if !found || pol.PausedAt == nil {
		return nil
	}
	a, ok := ActionByCode(pol.Action)
	if !ok {
		return jobs.Permanent(errUnknownAction(pol.Action))
	}
	reason := ""
	if pol.PausedReason != nil {
		reason = *pol.PausedReason
	}
	what, whatBN := anomalyText(reason, pol.PausedDetail)
	incident := ""
	if pol.PausedIncident != nil {
		incident = *pol.PausedIncident
	} else if inc, err := ports.Get[contracts.Incidents](s.d.Ports); err == nil {
		// keyed on the pause: a retry after the incident was opened but before its code was kept finds the same one
		ref, err := inc.OpenIncident(ctx, contracts.IncidentReport{TenantID: &tid, ModuleID: ModuleID, Severity: "sev3",
			Key:   fmt.Sprintf("anomaly:%s:%d", in.PolicyID, pol.PausedAt.UnixMicro()),
			Title: "Autopilot paused " + a.Code + " after an unusual day",
			Summary: "The anomaly stop paused the action " + a.Code + " (" + reason + ") in workspace " + tid.String() + ": " + what +
				". Proposal " + in.ProposalID.String() + " was refused. The owner checks the autopilot's activity and resumes the action " +
				"on the console's Autopilot → Policies page; see kb/architecture/modules/pilot.md §10."})
		if err != nil {
			return err
		}
		incident = ref.Code
		if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE pilot.policies SET paused_incident=$4 WHERE tenant_id=$1 AND id=$2 AND paused_at=$3 AND paused_incident IS NULL`,
				tid, in.PolicyID, *pol.PausedAt, ref.Code)
			return err
		}); err != nil {
			return err
		}
	} else {
		s.d.Log.Warn("pilot: ops' incidents are not available: the pause holds without an incident", "tenant_id", tid, "action", a.Code)
	}
	if n, err := ports.Get[contracts.Notifier](s.d.Ports); err == nil {
		data := map[string]string{"title": a.Title, "title_bn": titleBN[a.Code], "what": what, "what_bn": whatBN,
			"action_url": strings.TrimRight(s.d.Config.ConsoleBaseURL(), "/") + "/pilot/policies"}
		if incident != "" {
			data["incident"] = incident
		}
		if _, err := n.Notify(ctx, tid, contracts.Notice{Template: AnomalyTemplate, Audience: contracts.NoticeOwners, Data: data,
			DedupeKey: fmt.Sprintf("pilot:anomaly:%s:%d", in.PolicyID, pol.PausedAt.Unix())}); err != nil && !apperr.IsNotFound(err) {
			return err // retried: the incident is kept, notify's dedupe key sends nobody twice
		}
	} else {
		s.d.Log.Warn("pilot: notify is not available: the pause is shown on the console only", "tenant_id", tid, "action", a.Code)
	}
	// the principal holds exactly the actions still executing (the giver kept: no person made this change)
	rows, err := s.policyRows(ctx, tid)
	if err != nil {
		return err
	}
	if _, err := s.sync(ctx, tid, nil, executingActions(rows), "paused "+a.Code+" (anomaly stop: "+reason+")"); err != nil {
		s.d.Log.Warn("pilot: narrow the agent principal after a pause (the gate already refuses the action)", "tenant_id", tid, "err", err)
	}
	return nil
}

// anomalyText says what was unusual, in English and Bangla, from a pause's numbers.
func anomalyText(reason string, d map[string]any) (string, string) {
	num := func(k string) string {
		switch v := d[k].(type) {
		case float64:
			return strconv.FormatFloat(v, 'f', -1, 64)
		case int64:
			return strconv.FormatInt(v, 10)
		case int:
			return strconv.Itoa(v)
		case json.Number:
			return v.String()
		}
		return "?"
	}
	amt := func(k string) string {
		cur, _ := d["currency"].(string)
		var minor int64
		switch v := d[k].(type) {
		case float64:
			minor = int64(v)
		case int64:
			minor = v
		}
		if cur == "" {
			return strconv.FormatInt(minor, 10)
		}
		return money.New(minor, cur).Format()
	}
	switch reason {
	case ReasonAnomalySingleAmount:
		return "one amount of " + amt("amount_minor") + ", more than twice the largest approved in 30 days (" + amt("largest_approved_minor") + ")",
			"একটি লেনদেন " + amt("amount_minor") + ", গত ৩০ দিনে অনুমোদিত সবচেয়ে বড়টির (" + amt("largest_approved_minor") + ") দ্বিগুণের বেশি"
	case ReasonAnomalyDayCount:
		return num("day_count") + " times today, against about " + num("baseline_per_day") + " a day over the last seven days",
			"আজ " + num("day_count") + " বার, যেখানে গত সাত দিনে দিনে গড়ে প্রায় " + num("baseline_per_day") + " বার"
	case ReasonAnomalyDayAmount:
		return amt("day_amount_minor") + " today, more than three times the usual day of the last seven days",
			"আজ " + amt("day_amount_minor") + ", গত সাত দিনের সাধারণ দিনের তিন গুণের বেশি"
	}
	return "an unusual day", "অস্বাভাবিক একটি দিন"
}
