package pilot

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// Proposals (task C4, ADR-0030 §5): what the autopilot proposed, why, what the owner policy decided and what became of
// it. A rule (rules.go) turns one source event into one proposal; the runtime (runtime.go) decides and executes it.
// The table is pilot.proposals (migration 0004); this file is its type, its reads and writes, and the list a person
// reads on the console's Autopilot → Activity page.

// PilotProposalStatus is one of the constants below.
type PilotProposalStatus = string

// Proposal statuses: where a proposal is. Every outcome is recorded on the row (never only in a log).
const (
	StatusQueued           PilotProposalStatus = "queued"            // an "act": its job runs it now, or when the quiet hours end (not_before)
	StatusExecuting        PilotProposalStatus = "executing"         // the command call is under way, or was interrupted by a crash (resumed under the same key)
	StatusExecuted         PilotProposalStatus = "executed"          // the command answered 2xx
	StatusFailed           PilotProposalStatus = "failed"            // the command refused or failed (its answer is the error); never retried
	StatusRefused          PilotProposalStatus = "refused"           // a limit refused it, or the executor did before the call (the error says why)
	StatusAwaitingApproval PilotProposalStatus = "awaiting_approval" // "approve": a person decides (task C5)
	StatusSuggested        PilotProposalStatus = "suggested"         // "suggest": a person runs it themselves
	StatusDryRun           PilotProposalStatus = "dry_run"           // "dry_run": outcome is what would have happened; nothing ran
	StatusSkipped          PilotProposalStatus = "skipped"           // before it ran, the rule no longer applied or the policy no longer acted
	StatusRejected         PilotProposalStatus = "rejected"          // a person rejected its approval (task C5); nothing ran
	StatusExpired          PilotProposalStatus = "expired"           // nobody approved it in time (task C5); nothing ran
)

// Reasons the runtime adds to a decision's (policy.go) on the proposal.
const (
	ReasonNoLongerApplies = "no_longer_applies" // the rule's condition no longer held when it was about to run (e.g. the order moved on)
	ReasonPolicyChanged   = "policy_changed"    // the policy no longer acts on it (switched off, or to another mode) before it ran
	ReasonOutcomeUnknown  = "outcome_unknown"   // an interrupted execution that cannot be replayed (too old, or the key still in progress): never run again
	// ReasonExecutionUnavailable: its job ran out of attempts before the call (the rule's re-check or the decision kept
	// failing): refused, it never ran (BUG-1413)
	ReasonExecutionUnavailable = "execution_unavailable"
)

// Proposal is one row of pilot.proposals.
type Proposal struct {
	ID              uuid.UUID            `json:"id"`
	Action          string               `json:"action"`
	Title           string               `json:"title"`
	MoneyOut        bool                 `json:"money_out"`
	Rule            string               `json:"rule"`
	DedupeKey       string               `json:"dedupe_key"`
	SourceEventID   uuid.UUID            `json:"source_event_id"`
	SourceEventType string               `json:"source_event_type"`
	Subject         string               `json:"subject"`
	BranchID        *uuid.UUID           `json:"branch_id"`
	Input           map[string]any       `json:"input"`
	AmountMinor     *int64               `json:"amount_minor"`
	Currency        *string              `json:"currency"`
	Status          PilotProposalStatus  `json:"status"`
	Mode            string               `json:"mode" ts:"'act' | 'approve' | 'dry_run' | 'suggest'"` // the policy's mode when it was decided
	Outcome         PilotProposalOutcome `json:"outcome"`                                             // the decision: act, approve, suggest or refused (in dry run: what would have happened)
	DryRun          bool                 `json:"dry_run"`
	// WouldHave is a dry run's outcome (act, approve, suggest or refused: what it would have done; task C6's shadow
	// log); empty for a live proposal.
	WouldHave     PilotProposalOutcome `json:"would_have,omitempty"`
	TwoStep       bool                 `json:"two_step"`
	Reasons       []string             `json:"reasons" ts:"(PilotReason | (string & {}))[]"`
	NotBefore     *time.Time           `json:"not_before,omitempty"`
	PolicyID      *uuid.UUID           `json:"policy_id,omitempty"`
	PolicyVersion int                  `json:"policy_version"`
	AgentID       *uuid.UUID           `json:"agent_id,omitempty"`
	HTTPStatus    *int                 `json:"http_status,omitempty"`
	Replayed      bool                 `json:"replayed"`
	Error         *CallError           `json:"error,omitempty"`
	Attempts      int                  `json:"attempts"`
	StartedAt     *time.Time           `json:"started_at,omitempty"`
	ExecutedAt    *time.Time           `json:"executed_at,omitempty"`
	Version       int                  `json:"version"`
	CreatedAt     time.Time            `json:"created_at"`
	UpdatedAt     time.Time            `json:"updated_at"`
}

const proposalCols = `id, action, rule, dedupe_key, source_event_id, source_event_type, subject, branch_id, input, amount_minor, currency,
	status, mode, outcome, dry_run, two_step, reasons, not_before, policy_id, policy_version, agent_id, http_status, replayed, error,
	attempts, started_at, executed_at, version, created_at, updated_at`

func scanProposal(row pgx.Row) (Proposal, error) {
	var p Proposal
	var input, errJSON []byte
	var cur *string
	err := row.Scan(&p.ID, &p.Action, &p.Rule, &p.DedupeKey, &p.SourceEventID, &p.SourceEventType, &p.Subject, &p.BranchID, &input,
		&p.AmountMinor, &cur, &p.Status, &p.Mode, &p.Outcome, &p.DryRun, &p.TwoStep, &p.Reasons, &p.NotBefore, &p.PolicyID,
		&p.PolicyVersion, &p.AgentID, &p.HTTPStatus, &p.Replayed, &errJSON, &p.Attempts, &p.StartedAt, &p.ExecutedAt, &p.Version,
		&p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return Proposal{}, err
	}
	if cur != nil {
		c := *cur
		p.Currency = &c
	}
	if err := json.Unmarshal(input, &p.Input); err != nil {
		return Proposal{}, err
	}
	if len(errJSON) > 0 && string(errJSON) != "null" {
		p.Error = &CallError{}
		if err := json.Unmarshal(errJSON, p.Error); err != nil {
			return Proposal{}, err
		}
	}
	if p.Reasons == nil {
		p.Reasons = []string{}
	}
	if p.DryRun {
		p.WouldHave = p.Outcome
	}
	if a, ok := ActionByCode(p.Action); ok {
		p.Title, p.MoneyOut = a.Title, a.MoneyOut
	}
	return p, nil
}

// insertProposal writes a new proposal unless its rule already proposed for the dedupe key (ok false: it had; a
// redelivered event, or a second event about the same entity).
func (store) insertProposal(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, p Proposal) (bool, error) {
	input, err := json.Marshal(p.Input)
	if err != nil {
		return false, err
	}
	errJSON, err := json.Marshal(p.Error)
	if err != nil {
		return false, err
	}
	if p.Error == nil {
		errJSON = nil
	}
	tag, err := tx.Exec(ctx, `INSERT INTO pilot.proposals (id, tenant_id, action, rule, dedupe_key, source_event_id, source_event_type, subject,
			branch_id, input, amount_minor, currency, status, mode, outcome, dry_run, two_step, reasons, not_before, policy_id, policy_version,
			error, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$23)
		ON CONFLICT (tenant_id, rule, dedupe_key) DO NOTHING`,
		p.ID, tenantID, p.Action, p.Rule, p.DedupeKey, p.SourceEventID, p.SourceEventType, p.Subject, p.BranchID, input, p.AmountMinor,
		p.Currency, p.Status, p.Mode, p.Outcome, p.DryRun, p.TwoStep, p.Reasons, p.NotBefore, p.PolicyID, p.PolicyVersion, errJSON, p.CreatedAt)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// proposal reads one proposal (FOR UPDATE: the runtime's claim).
func (store) proposal(ctx context.Context, tx pgx.Tx, tenantID, id uuid.UUID, forUpdate bool) (Proposal, error) {
	q := `SELECT ` + proposalCols + ` FROM pilot.proposals WHERE tenant_id=$1 AND id=$2`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	p, err := scanProposal(tx.QueryRow(ctx, q, tenantID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Proposal{}, apperr.NotFound("pilot.proposal", id.String())
	}
	return p, err
}

// updateProposal rewrites the fields the runtime changes after the proposal was made.
func (store) updateProposal(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, p Proposal) error {
	var errJSON []byte
	if p.Error != nil {
		b, err := json.Marshal(p.Error)
		if err != nil {
			return err
		}
		errJSON = b
	}
	_, err := tx.Exec(ctx, `UPDATE pilot.proposals SET status=$3, mode=$4, outcome=$5, dry_run=$6, two_step=$7, reasons=$8, not_before=$9,
			policy_id=$10, policy_version=$11, agent_id=$12, http_status=$13, replayed=$14, error=$15, attempts=$16, started_at=$17,
			executed_at=$18, version=version+1, updated_at=$19
		WHERE tenant_id=$1 AND id=$2`,
		tenantID, p.ID, p.Status, p.Mode, p.Outcome, p.DryRun, p.TwoStep, p.Reasons, p.NotBefore, p.PolicyID, p.PolicyVersion, p.AgentID,
		p.HTTPStatus, p.Replayed, errJSON, p.Attempts, p.StartedAt, p.ExecutedAt, p.UpdatedAt)
	return err
}

// lockAction serialises the proposals of one action in a workspace: the day's usage a decision weighs (Usage) must
// count every proposal decided before it.
func (store) lockAction(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, action string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "pilot.proposals:"+tenantID.String()+":"+action)
	return err
}

// usage is what an action already did in [from, to): the count and amount of its proposals that ran, are running or
// queued to run, or wait for an approval (the budget an approval would spend is held; a rejected or expired one,
// task C5, releases it). dryRun counts the dry run's own rehearsal instead (what it WOULD have run), so a dry run weighs its limits as
// the live policy will, and the rehearsal never uses up the live day. branchID non-nil: that branch's day only;
// exclude: a proposal not to count (the one being decided again).
func (store) usage(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, action string, branchID *uuid.UUID, from, to time.Time, dryRun bool,
	exclude uuid.UUID) (Usage, error) {
	q := `SELECT count(*), COALESCE(sum(amount_minor), 0) FROM pilot.proposals
		WHERE tenant_id=$1 AND action=$2 AND created_at >= $3 AND created_at < $4 AND id <> $5 AND outcome IN ('act', 'approve') AND `
	if dryRun {
		q += `status = 'dry_run'`
	} else {
		q += `status IN ('queued', 'executing', 'executed', 'awaiting_approval')`
	}
	args := []any{tenantID, action, from, to, exclude}
	if branchID != nil {
		q += ` AND branch_id = $6`
		args = append(args, *branchID)
	}
	var u Usage
	err := tx.QueryRow(ctx, q, args...).Scan(&u.Count, &u.AmountMinor)
	return u, err
}

// ProposalFilter narrows GET /v1/pilot/proposals.
type ProposalFilter struct {
	Status string
	Action string
	Rule   string
	// Before: the page after a previous one (its next_before cursor), newest first.
	Before *Cursor
	Limit  int
}

// ProposalsView is GET /v1/pilot/proposals.
type ProposalsView struct {
	Data []Proposal `json:"data"`
	// NextBefore: pass it as ?before= for the next (older) page; null when this is the last one.
	NextBefore *string    `json:"next_before"`
	Enabled    bool       `json:"enabled"` // the flag pilot.enabled
	Rules      []RuleView `json:"rules"`   // the deterministic rules that make proposals
}

// listProposals is GET /v1/pilot/proposals: newest first; a branch-scoped caller sees its branches' proposals only.
func (s *service) listProposals(ctx context.Context, tenantID uuid.UUID, p httpx.Principal, f ProposalFilter) (ProposalsView, error) {
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	if f.Status != "" && !validStatus(f.Status) {
		return ProposalsView{}, apperr.Invalid("invalid filter", apperr.Field("status", "invalid", "a proposal status"))
	}
	scope := p.BranchScope()
	v := ProposalsView{Data: []Proposal{}, Enabled: s.d.Flags.Enabled(ctx, tenantID, FlagEnabled), Rules: Rules()}
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		q := `SELECT ` + proposalCols + ` FROM pilot.proposals WHERE tenant_id=$1`
		args := []any{tenantID}
		add := func(cond string, v any) {
			args = append(args, v)
			q += " AND " + cond + "$" + strconv.Itoa(len(args))
		}
		if f.Status != "" {
			add("status=", f.Status)
		}
		if f.Action != "" {
			add("action=", f.Action)
		}
		if f.Rule != "" {
			add("rule=", f.Rule)
		}
		if f.Before != nil {
			args = append(args, f.Before.At, f.Before.ID)
			q += " AND (created_at, id) < ($" + strconv.Itoa(len(args)-1) + ", $" + strconv.Itoa(len(args)) + ")"
		}
		if !scope.Unscoped() {
			add("branch_id = ANY(", scope.IDs())
			q += ")"
		}
		q += ` ORDER BY created_at DESC, id DESC LIMIT ` + strconv.Itoa(f.Limit+1)
		rows, err := tx.Query(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			pr, err := scanProposal(rows)
			if err != nil {
				return err
			}
			v.Data = append(v.Data, pr)
		}
		return rows.Err()
	})
	if err != nil {
		return ProposalsView{}, err
	}
	if len(v.Data) > f.Limit {
		v.Data = v.Data[:f.Limit]
		c := Cursor{At: v.Data[f.Limit-1].CreatedAt, ID: v.Data[f.Limit-1].ID}.String()
		v.NextBefore = &c
	}
	return v, nil
}

// Cursor is a page boundary of the proposals list: the last row's creation time and id ("<RFC 3339>,<id>").
type Cursor struct {
	At time.Time
	ID uuid.UUID
}

func (c Cursor) String() string { return c.At.UTC().Format(time.RFC3339Nano) + "," + c.ID.String() }

// ParseCursor reads a next_before cursor.
func ParseCursor(s string) (Cursor, bool) {
	at, id, ok := strings.Cut(s, ",")
	if !ok {
		return Cursor{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, at)
	u, err2 := uuid.Parse(id)
	if err != nil || err2 != nil {
		return Cursor{}, false
	}
	return Cursor{At: t, ID: u}, true
}

// getProposal is GET /v1/pilot/proposals/{id} (404 outside a branch-scoped caller's branches).
func (s *service) getProposal(ctx context.Context, tenantID uuid.UUID, p httpx.Principal, id uuid.UUID) (Proposal, error) {
	out, err := db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (Proposal, error) { return s.st.proposal(ctx, tx, tenantID, id, false) })
	if err != nil {
		return Proposal{}, err
	}
	if scope := p.BranchScope(); !scope.Unscoped() && (out.BranchID == nil || !scope.Allows(*out.BranchID)) {
		return Proposal{}, apperr.NotFound("pilot.proposal", id.String())
	}
	return out, nil
}

var statuses = []string{StatusQueued, StatusExecuting, StatusExecuted, StatusFailed, StatusRefused, StatusAwaitingApproval,
	StatusSuggested, StatusDryRun, StatusSkipped, StatusRejected, StatusExpired}

func validStatus(s string) bool { return slices.Contains(statuses, s) }
