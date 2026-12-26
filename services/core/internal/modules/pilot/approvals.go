package pilot

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/rbac"
)

// The approvals inbox and the phone path (task C5, ADR-0030 §7). A proposal whose policy decided "approve" — the
// policy's mode, the plan without "act", or money out above the two-step threshold — gets ONE approval (pilot.approvals,
// migration 0005) in the same transaction, and a job (pilot.notify_approval) tells every approver, the workspace's
// owners and admins, by email and SMS (notify's urgent template pilot_approval) with a signed, single-use, expiring
// link of their own (decide.go). A person decides it once:
//
//   - approve (console POST /v1/pilot/approvals/{id}/approve, or the link's one tap): the person must hold pilot.approve
//     AND the action's own permission, reach the proposal's branch, and — for money out above the two-step threshold —
//     be in a session with two-step login (mfa). Money out is never approved from the link, only signed in. The
//     proposal is queued and its job (pilot.execute) runs the command as the agent principal under the proposal's
//     idempotency key, after deciding the policy again (an approval never runs what the policy no longer allows);
//   - reject (console or link, one tap for every action): the proposal is rejected and the day's budget it held is
//     released;
//   - nobody answers by expires_at (ApprovalTTL): the job pilot.expire_approvals expires it (the expireConfirmations
//     pattern of connect's assistant orders) and nothing is done.
//
// Every step is audited with request id "pilot:<proposal id>", the decider as the actor (a person, or the system for
// an expiry). The approval is the only way an "approve" proposal ever runs.

// PilotApprovalStatus is one of the approval statuses below.
type PilotApprovalStatus = string

// Approval statuses.
const (
	ApprovalPending  PilotApprovalStatus = "pending"
	ApprovalApproved PilotApprovalStatus = "approved"
	ApprovalRejected PilotApprovalStatus = "rejected"
	ApprovalExpired  PilotApprovalStatus = "expired"
)

// DecidedVia is one of the how an approval was decided below.
type DecidedVia = string

// How an approval was decided.
const (
	ViaConsole DecidedVia = "console" // a signed-in person in the console (or any client of the REST route)
	ViaLink    DecidedVia = "link"    // the approver's emailed or texted link
	ViaExpiry  DecidedVia = "expiry"  // nobody answered in time
)

// ApprovalTTL is how long an approval (and its links) waits for a person.
const ApprovalTTL = 24 * time.Hour

// Jobs of the approvals.
const (
	JobNotifyApproval  = "pilot.notify_approval"  // tell the approvers (one per approval)
	JobExpireApprovals = "pilot.expire_approvals" // every few minutes: expire the unanswered ones
)

// expireEvery is how often the expiry job runs.
const expireEvery = 5 * time.Minute

// NotifyTemplate is notify's template of an approval request.
const NotifyTemplate = "pilot_approval"

// Audit actions of the approvals.
const (
	AuditApprovalRequested = "pilot.approval.requested"
	AuditApprovalApproved  = "pilot.approval.approved"
	AuditApprovalRejected  = "pilot.approval.rejected"
	AuditApprovalExpired   = "pilot.approval.expired"
)

// Reasons the approvals add to a proposal.
const (
	ReasonRejected        = "rejected_by_approver" // a person rejected it
	ReasonApprovalExpired = "approval_expired"     // nobody approved it in time
)

// approverRoles are the roles notified of an approval: the roles holding pilot.approve (the owner implies every
// permission; the admin role holds every one but the owner-only ones). A role that gains pilot.approve joins here.
var approverRoles = []string{rbac.Owner, rbac.Admin}

// titleBN are the Bangla titles of the catalogue's actions for the approval request (the console has its own copy).
var titleBN = map[string]string{
	"closer.conversation.reply":     "চ্যাটে উত্তর",
	"sales.order.confirm":           "অর্ডার নিশ্চিত করা",
	"shield.order.hold":             "যাচাইয়ের জন্য অর্ডার আটকে রাখা",
	"shield.courier.book":           "কুরিয়ার বুক করা",
	"stock.purchase_order.send":     "খসড়া ক্রয় আদেশ পাঠানো",
	"connect.listing_draft.publish": "লিস্টিং খসড়া প্রকাশ",
	"shield.advance.record_refund":  "রিফান্ড লিখে রাখা",
}

// Approval is one row of pilot.approvals.
type Approval struct {
	ID            uuid.UUID           `json:"id"`
	ProposalID    uuid.UUID           `json:"proposal_id"`
	Action        string              `json:"action"`
	Title         string              `json:"title"`
	BranchID      *uuid.UUID          `json:"branch_id"`
	MoneyOut      bool                `json:"money_out"`
	TwoStep       bool                `json:"two_step"`
	AmountMinor   *int64              `json:"amount_minor"`
	Currency      *string             `json:"currency"`
	Status        PilotApprovalStatus `json:"status"`
	ExpiresAt     time.Time           `json:"expires_at"`
	DecidedAt     *time.Time          `json:"decided_at,omitempty"`
	DecidedBy     *uuid.UUID          `json:"decided_by,omitempty"`
	DecidedByName string              `json:"decided_by_name,omitempty"`
	DecidedVia    *DecidedVia         `json:"decided_via,omitempty"`
	Reason        string              `json:"reason,omitempty"`
	NotifiedAt    *time.Time          `json:"notified_at,omitempty"`
	// PolicyBy: the last writer of the workspace policy that let the autopilot ask (task C7). With two or more owners
	// and admins, a two-step approval is approved by someone else (maker and checker).
	PolicyBy  *uuid.UUID `json:"policy_by,omitempty"`
	Version   int        `json:"version"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

const approvalCols = `id, proposal_id, action, branch_id, money_out, two_step, amount_minor, currency, status, expires_at, decided_at,
	decided_by, decided_by_name, decided_via, reason, notified_at, version, created_at, updated_at, policy_by`

func scanApproval(row pgx.Row) (Approval, error) {
	var a Approval
	var cur *string
	err := row.Scan(&a.ID, &a.ProposalID, &a.Action, &a.BranchID, &a.MoneyOut, &a.TwoStep, &a.AmountMinor, &cur, &a.Status, &a.ExpiresAt,
		&a.DecidedAt, &a.DecidedBy, &a.DecidedByName, &a.DecidedVia, &a.Reason, &a.NotifiedAt, &a.Version, &a.CreatedAt, &a.UpdatedAt, &a.PolicyBy)
	if err != nil {
		return Approval{}, err
	}
	if cur != nil {
		c := strings.TrimSpace(*cur)
		a.Currency = &c
	}
	if act, ok := ActionByCode(a.Action); ok {
		a.Title = act.Title
	}
	return a, nil
}

// --- store ----------------------------------------------------------------------------------------------------------

// insertApproval writes a new approval unless the proposal has one (ok false).
func (store) insertApproval(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, a Approval) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO pilot.approvals (id, tenant_id, proposal_id, action, branch_id, money_out, two_step, amount_minor,
			currency, status, expires_at, created_at, updated_at, policy_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$12,$13) ON CONFLICT (tenant_id, proposal_id) DO NOTHING`,
		a.ID, tenantID, a.ProposalID, a.Action, a.BranchID, a.MoneyOut, a.TwoStep, a.AmountMinor, a.Currency, a.Status, a.ExpiresAt, a.CreatedAt,
		a.PolicyBy)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (store) approval(ctx context.Context, tx pgx.Tx, tenantID, id uuid.UUID, forUpdate bool) (Approval, error) {
	q := `SELECT ` + approvalCols + ` FROM pilot.approvals WHERE tenant_id=$1 AND id=$2`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	a, err := scanApproval(tx.QueryRow(ctx, q, tenantID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Approval{}, apperr.NotFound("pilot.approval", id.String())
	}
	return a, err
}

// approvalOf is a proposal's approval (ok false: it never had one).
func (store) approvalOf(ctx context.Context, tx pgx.Tx, tenantID, proposalID uuid.UUID) (Approval, bool, error) {
	a, err := scanApproval(tx.QueryRow(ctx, `SELECT `+approvalCols+` FROM pilot.approvals WHERE tenant_id=$1 AND proposal_id=$2`,
		tenantID, proposalID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Approval{}, false, nil
	}
	return a, err == nil, err
}

// decideRow writes an approval's decision (read FOR UPDATE, still pending).
func (store) decideRow(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, a Approval) error {
	_, err := tx.Exec(ctx, `UPDATE pilot.approvals SET status=$3, decided_at=$4, decided_by=$5, decided_by_name=$6, decided_via=$7, reason=$8,
			version=version+1, updated_at=$4
		WHERE tenant_id=$1 AND id=$2 AND status='pending'`,
		tenantID, a.ID, a.Status, a.DecidedAt, a.DecidedBy, clip(a.DecidedByName, 200), a.DecidedVia, clip(a.Reason, 500))
	return err
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && (s[cut]&0xC0) == 0x80 { // never in the middle of a UTF-8 rune
		cut--
	}
	return s[:cut]
}

// --- opening an approval (the runtime) -------------------------------------------------------------------------------

// openApproval records the approval of a proposal decided "approve" by policy pol and schedules telling its approvers,
// inside the proposal's transaction (once per proposal). The workspace policy's last writer is kept (PolicyBy): the
// maker of a two-step approval, who does not check it alone (task C7).
func (s *service) openApproval(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, p Proposal, pol Policy, now time.Time) error {
	a, ok := ActionByCode(p.Action)
	if !ok {
		return errUnknownAction(p.Action)
	}
	ap := Approval{ID: ids.New(), ProposalID: p.ID, Action: p.Action, BranchID: p.BranchID, MoneyOut: a.MoneyOut, TwoStep: p.TwoStep,
		AmountMinor: p.AmountMinor, Currency: p.Currency, Status: ApprovalPending, ExpiresAt: now.Add(ApprovalTTL), CreatedAt: now, UpdatedAt: now,
		PolicyBy: workspacePolicy(pol).UpdatedBy}
	inserted, err := s.st.insertApproval(ctx, tx, tenantID, ap)
	if err != nil || !inserted {
		return err
	}
	if _, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobNotifyApproval, Payload: jobs.MustJSON(approvalJob{ApprovalID: ap.ID}),
		UniqueKey: "pilot:notify_approval:" + ap.ID.String()}); err != nil {
		return err
	}
	return s.d.Audit.Record(ctx, tx, audit.Entry{Actor: audit.System(ModuleID), Action: AuditApprovalRequested, Resource: "pilot.approval",
		ResourceID: ap.ID.String(), RequestID: RequestIDOf(p.ID), After: approvalAudit(ap, "")})
}

type approvalJob struct {
	ApprovalID uuid.UUID `json:"approval_id"`
}

func approvalAudit(a Approval, via string) map[string]any {
	out := map[string]any{"proposal_id": a.ProposalID, "action": a.Action, "money_out": a.MoneyOut, "two_step": a.TwoStep,
		"expires_at": a.ExpiresAt}
	if a.AmountMinor != nil && a.Currency != nil {
		out["amount_minor"], out["currency"] = *a.AmountMinor, *a.Currency
	}
	if a.BranchID != nil {
		out["branch_id"] = *a.BranchID
	}
	if via != "" {
		out["via"] = via
	}
	return out
}

// --- the inbox (GET /v1/pilot/approvals) -----------------------------------------------------------------------------

// ApprovalView is one approval with its proposal and whether the CALLER may decide it (and why not).
type ApprovalView struct {
	Approval
	Proposal Proposal `json:"proposal"`
	// CallerCanDecide: the approval is pending and the caller may approve or reject it now. Blocked says why not:
	// person_required (an API key), permission_denied (pilot.approve or the action's permission, Permission names it),
	// mfa_required (money out above the two-step threshold needs a session with two-step login), different_approver
	// (that money out is approved by someone other than the policy's writer while the workspace has two or more owners
	// and admins; rejecting it is still possible), expired, decided.
	CallerCanDecide bool   `json:"caller_can_decide"`
	Blocked         string `json:"blocked,omitempty" ts:"PilotApprovalBlock"`
	Permission      string `json:"permission,omitempty"`
}

// ApprovalsView is GET /v1/pilot/approvals.
type ApprovalsView struct {
	Data []ApprovalView `json:"data"`
	// Pending is how many pending approvals wait for the caller: unexpired, in their branches, of actions they may
	// decide (pilot.approve and the action's permission); 0 for someone who cannot decide any
	Pending int  `json:"pending"`
	Enabled bool `json:"enabled"` // the flag pilot.enabled
	// TTLHours: how long an approval waits for a person.
	TTLHours int `json:"ttl_hours"`
}

var approvalStatuses = []string{ApprovalPending, ApprovalApproved, ApprovalRejected, ApprovalExpired}

// blockedFor is why p cannot decide a (""): an approval that is still open (pending, not past its time) and a person
// holding pilot.approve and the action's permission in a two-step session when the money-out rule asks for one — and,
// for that money out, someone other than the policy's writer while the workspace has two or more owners and admins
// (approvers: their count; task C7's maker and checker). mfa_required and different_approver block approving only.
func blockedFor(p httpx.Principal, a Approval, now time.Time, approvers int) (string, string) {
	switch {
	case a.Status != ApprovalPending:
		return "decided", ""
	case !now.Before(a.ExpiresAt):
		return "expired", ""
	case p.UserID == uuid.Nil || p.IsAPIKey():
		return "person_required", ""
	case !p.Can(PermApprove):
		return "permission_denied", PermApprove
	}
	if act, ok := ActionByCode(a.Action); !ok {
		return "permission_denied", ""
	} else if !p.Can(act.Permission) {
		return "permission_denied", act.Permission
	}
	if a.TwoStep && !p.MFA {
		return "mfa_required", ""
	}
	if a.TwoStep && approvers >= 2 && a.PolicyBy != nil && *a.PolicyBy == p.UserID {
		return "different_approver", ""
	}
	return "", ""
}

// decidableActions are the catalogue codes whose approvals p may decide (blockedFor's person and permission rules):
// none for an API key, the agent or someone without pilot.approve.
func decidableActions(p httpx.Principal) []string {
	out := []string{}
	if p.UserID == uuid.Nil || p.IsAPIKey() || !p.Can(PermApprove) {
		return out
	}
	for _, a := range catalogue {
		if p.Can(a.Permission) {
			out = append(out, a.Code)
		}
	}
	return out
}

// approverCount is how many people may approve: the workspace's active owners and admins.
func (s *service) approverCount(ctx context.Context, tenantID uuid.UUID) (int, error) {
	people, err := s.approvers(ctx, tenantID)
	return len(people), err
}

// shownApproverCount is approverCount for the inbox's reads: when the members cannot be read it assumes another
// approver exists (the stricter reading: the policy's writer sees it blocked), so the inbox still lists; deciding
// reads the count again and fails closed (decideApproval).
func (s *service) shownApproverCount(ctx context.Context, tenantID uuid.UUID) int {
	n, err := s.approverCount(ctx, tenantID)
	if err != nil {
		s.d.Log.Warn("pilot: the approvers could not be counted; the inbox assumes another approver", "tenant_id", tenantID, "err", err)
		return 2
	}
	return n
}

// listApprovals is GET /v1/pilot/approvals?status=pending|approved|rejected|expired|all (pending by default): newest
// first, at most 200; a branch-scoped caller sees its branches' approvals only.
func (s *service) listApprovals(ctx context.Context, tenantID uuid.UUID, p httpx.Principal, status string) (ApprovalsView, error) {
	if status == "" {
		status = ApprovalPending
	}
	if status != "all" && !slices.Contains(approvalStatuses, status) {
		return ApprovalsView{}, apperr.Invalid("invalid filter", apperr.Field("status", "invalid", "pending | approved | rejected | expired | all"))
	}
	scope := p.BranchScope()
	now := s.d.Clock.Now()
	n := s.shownApproverCount(ctx, tenantID)
	v := ApprovalsView{Data: []ApprovalView{}, Enabled: s.d.Flags.Enabled(ctx, tenantID, FlagEnabled), TTLHours: int(ApprovalTTL / time.Hour)}
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		args := []any{tenantID, status}
		where := ` WHERE tenant_id=$1 AND ($2 = 'all' OR status = $2)`
		// pending is what waits for the CALLER's decision (BUG-1419): not past its time (the sweep may not have reached
		// it yet), in their branches, and of an action they may decide — a person holding pilot.approve and the
		// action's own permission (approving money out may still need a two-step session; rejecting never does)
		pendingWhere := ` WHERE tenant_id=$1 AND status = 'pending' AND expires_at > $2 AND action = ANY($3)`
		pargs := []any{tenantID, now, decidableActions(p)}
		if !scope.Unscoped() {
			args = append(args, scope.IDs())
			where += ` AND branch_id = ANY($3)`
			pargs = append(pargs, scope.IDs())
			pendingWhere += ` AND branch_id = ANY($4)`
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM pilot.approvals`+pendingWhere, pargs...).Scan(&v.Pending); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT `+approvalCols+` FROM pilot.approvals`+where+` ORDER BY created_at DESC, id DESC LIMIT 200`, args...)
		if err != nil {
			return err
		}
		var list []Approval
		for rows.Next() {
			a, err := scanApproval(rows)
			if err != nil {
				rows.Close()
				return err
			}
			list = append(list, a)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(list) == 0 {
			return nil
		}
		pids := make([]uuid.UUID, 0, len(list))
		for _, a := range list {
			pids = append(pids, a.ProposalID)
		}
		prows, err := tx.Query(ctx, `SELECT `+proposalCols+` FROM pilot.proposals WHERE tenant_id=$1 AND id = ANY($2)`, tenantID, pids)
		if err != nil {
			return err
		}
		defer prows.Close()
		byID := make(map[uuid.UUID]Proposal, len(list))
		for prows.Next() {
			pr, err := scanProposal(prows)
			if err != nil {
				return err
			}
			byID[pr.ID] = pr
		}
		if err := prows.Err(); err != nil {
			return err
		}
		for _, a := range list {
			v.Data = append(v.Data, s.approvalView(p, a, byID[a.ProposalID], now, n))
		}
		return nil
	})
	if err != nil {
		return ApprovalsView{}, err
	}
	return v, nil
}

func (s *service) approvalView(p httpx.Principal, a Approval, pr Proposal, now time.Time, approvers int) ApprovalView {
	blocked, perm := blockedFor(p, a, now, approvers)
	return ApprovalView{Approval: a, Proposal: pr, CallerCanDecide: blocked == "", Blocked: blocked, Permission: perm}
}

// getApproval is one approval (404 outside a branch-scoped caller's branches).
func (s *service) getApproval(ctx context.Context, tenantID uuid.UUID, p httpx.Principal, id uuid.UUID) (ApprovalView, error) {
	var a Approval
	var pr Proposal
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if a, err = s.st.approval(ctx, tx, tenantID, id, false); err != nil {
			return err
		}
		pr, err = s.st.proposal(ctx, tx, tenantID, a.ProposalID, false)
		return err
	})
	if err != nil {
		return ApprovalView{}, err
	}
	if scope := p.BranchScope(); !scope.Unscoped() && (a.BranchID == nil || !scope.Allows(*a.BranchID)) {
		return ApprovalView{}, apperr.NotFound("pilot.approval", id.String())
	}
	return s.approvalView(p, a, pr, s.d.Clock.Now(), s.shownApproverCount(ctx, tenantID)), nil
}

// --- deciding ---------------------------------------------------------------------------------------------------------

// Decision is one person's answer to an approval.
type decision struct {
	approve bool
	via     string     // ViaConsole or ViaLink
	reason  string     // optional, kept on the approval and in the audit row
	linkID  *uuid.UUID // the link it came from (ViaLink): marked used in the same transaction
}

func errDecided(status string) error {
	return apperr.Conflict("approval_decided", "this approval was already "+status).WithMeta("status", status)
}

var errApprovalExpired = apperr.Conflict("approval_expired", "this approval expired: nothing was done, and the autopilot will propose again when it applies")

// decideApproval approves or rejects one approval as p (a person): the checks of blockedFor, then in one transaction —
// serialised with the action's other proposals, so the day's usage the job weighs again is exact — the approval's
// decision, the proposal queued (and its execute job) or rejected, the link used, and the audit row.
func (s *service) decideApproval(ctx context.Context, tenantID uuid.UUID, p httpx.Principal, id uuid.UUID, d decision) (ApprovalView, error) {
	cur, err := s.getApproval(ctx, tenantID, p, id)
	if err != nil {
		return ApprovalView{}, err
	}
	now := s.d.Clock.Now()
	n, err := s.approverCount(ctx, tenantID)
	if err != nil {
		return ApprovalView{}, err
	}
	blocked, perm := blockedFor(p, cur.Approval, now, n)
	switch blocked {
	case "decided":
		return ApprovalView{}, errDecided(cur.Status)
	case "expired":
		return ApprovalView{}, errApprovalExpired
	case "person_required":
		return ApprovalView{}, apperr.Forbidden("person_required", "only a signed-in person approves or rejects what the autopilot proposes")
	case "permission_denied":
		return ApprovalView{}, apperr.Forbidden("permission_denied", "missing permission "+perm).WithMeta("permission", perm)
	}
	switch {
	case d.approve && d.via == ViaLink && cur.MoneyOut: // never one tap: the console, signed in
		return ApprovalView{}, apperr.Forbidden("sign_in_required", "money going out is approved only after signing in to Owletly")
	case d.approve && blocked == "mfa_required": // rejecting never needs the second step
		return ApprovalView{}, apperr.Forbidden("mfa_required",
			"money going out above the two-step amount is approved only in a session with two-step login: sign in with it and try again")
	case d.approve && blocked == "different_approver": // maker and checker: the policy's writer may still reject it
		return ApprovalView{}, apperr.Forbidden("different_approver_required",
			"you set the policy that lets the autopilot ask for this: another owner or admin approves money going out above the two-step amount")
	}
	var out ApprovalView
	expired := false
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.lockAction(ctx, tx, tenantID, cur.Action); err != nil {
			return err
		}
		a, err := s.st.approval(ctx, tx, tenantID, id, true)
		if err != nil {
			return err
		}
		if a.Status != ApprovalPending {
			return errDecided(a.Status)
		}
		if !now.Before(a.ExpiresAt) {
			expired = true // the expiry job records it
			return nil
		}
		pr, err := s.st.proposal(ctx, tx, tenantID, a.ProposalID, true)
		if err != nil {
			return err
		}
		if pr.Status != StatusAwaitingApproval { // never: only an approval moves an awaiting proposal on
			return apperr.Conflict("proposal_moved_on", "this proposal no longer waits for an approval").WithMeta("status", pr.Status)
		}
		if d.linkID != nil {
			tag, err := tx.Exec(ctx, `UPDATE pilot.approval_links SET used_at=$3, decision=$4 WHERE tenant_id=$1 AND id=$2 AND used_at IS NULL`,
				tenantID, *d.linkID, now, map[bool]string{true: "approve", false: "reject"}[d.approve])
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return errLinkUsed
			}
		}
		by, via := p.UserID, d.via
		a.DecidedAt, a.DecidedBy, a.DecidedByName, a.DecidedVia, a.Reason = &now, &by, p.Name, &via, d.reason
		action := AuditApprovalRejected
		if d.approve {
			a.Status, action = ApprovalApproved, AuditApprovalApproved
			pr.Status = StatusQueued
		} else {
			a.Status = ApprovalRejected
			pr.Status, pr.Reasons = StatusRejected, appendReason(pr.Reasons, ReasonRejected)
		}
		pr.UpdatedAt = now
		if err := s.st.decideRow(ctx, tx, tenantID, a); err != nil {
			return err
		}
		if err := s.st.updateProposal(ctx, tx, tenantID, pr); err != nil {
			return err
		}
		if d.approve {
			if err := s.enqueue(ctx, tx, pr, now); err != nil {
				return err
			}
		}
		after := approvalAudit(a, via)
		if a.Reason != "" {
			after["reason"] = clip(a.Reason, 500)
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{Actor: p.Actor(), Action: action, Resource: "pilot.approval", ResourceID: a.ID.String(),
			RequestID: RequestIDOf(pr.ID), After: after}); err != nil {
			return err
		}
		out = s.approvalView(p, a, pr, now, n)
		return nil
	})
	if err != nil {
		return ApprovalView{}, err
	}
	if expired {
		return ApprovalView{}, errApprovalExpired
	}
	return out, nil
}

var errLinkUsed = apperr.Conflict("link_used", "this link was already used: open the approvals in Owletly to see what was decided")

// --- telling the approvers (pilot.notify_approval) ------------------------------------------------------------------

// approvers are the people who may approve: the workspace's active owners and admins (identity's WorkspaceMembers;
// without it, the owners alone through contracts.Workspace).
func (s *service) approvers(ctx context.Context, tenantID uuid.UUID) ([]contracts.WorkspaceMember, error) {
	if wm, err := ports.Get[contracts.WorkspaceMembers](s.d.Ports); err == nil {
		return wm.MembersWithRole(ctx, tenantID, approverRoles...)
	}
	ws, err := ports.Get[contracts.Workspace](s.d.Ports)
	if err != nil {
		return nil, apperr.Unavailable("workspace_unavailable", "the workspace's members are not available")
	}
	owners, err := ws.Owners(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	out := make([]contracts.WorkspaceMember, 0, len(owners))
	for _, o := range owners {
		out = append(out, contracts.WorkspaceMember{WorkspaceUser: o, Roles: []string{rbac.Owner}})
	}
	return out, nil
}

// runNotifyApproval sends each approver their own link (pilot.approval_links, one per approver; the token is derived
// from the row, so a retried job sends the same link, and notify's dedupe key sends it once per person and channel).
// Without notify the approval still waits in the console's inbox.
func (s *service) runNotifyApproval(ctx context.Context, j jobs.Job) error {
	var in approvalJob
	if err := j.Decode(&in); err != nil || j.TenantID == nil || in.ApprovalID == uuid.Nil {
		return jobs.Permanent(fmt.Errorf("pilot: bad notify_approval payload: %v", err))
	}
	tid := *j.TenantID
	a, err := db.TenantRead(ctx, s.d.DB, tid, func(tx pgx.Tx) (Approval, error) {
		return s.st.approval(ctx, tx, tid, in.ApprovalID, false)
	})
	if err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	now := s.d.Clock.Now()
	if a.Status != ApprovalPending || !now.Before(a.ExpiresAt) {
		return nil
	}
	n, err := ports.Get[contracts.Notifier](s.d.Ports)
	if err != nil {
		s.d.Log.Warn("pilot: notify is not available: the approval waits in the console only", "approval_id", a.ID)
		return nil
	}
	people, err := s.approvers(ctx, tid)
	if err != nil {
		return err
	}
	_, _, loc, err := s.workspace(ctx, tid)
	if err != nil {
		return err
	}
	data := map[string]string{"title": a.Title, "title_bn": titleBN[a.Action], "expires": a.ExpiresAt.In(loc).Format("2 Jan 2006, 15:04")}
	if a.AmountMinor != nil && a.Currency != nil {
		data["amount"] = money.New(*a.AmountMinor, *a.Currency).Format()
	}
	if a.MoneyOut {
		data["money_out"] = "yes"
	}
	if a.TwoStep {
		data["two_step"] = "yes"
	}
	var firstErr error
	for _, person := range people {
		var linkID uuid.UUID
		if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `INSERT INTO pilot.approval_links (id, tenant_id, approval_id, user_id, expires_at, created_at)
				VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (tenant_id, approval_id, user_id) DO NOTHING`,
				ids.New(), tid, a.ID, person.ID, a.ExpiresAt, now); err != nil {
				return err
			}
			return tx.QueryRow(ctx, `SELECT id FROM pilot.approval_links WHERE tenant_id=$1 AND approval_id=$2 AND user_id=$3`,
				tid, a.ID, person.ID).Scan(&linkID)
		}); err != nil {
			return err
		}
		d := make(map[string]string, len(data)+1)
		for k, v := range data {
			d[k] = v
		}
		d["action_url"] = s.decideURL(tid, linkID, a.ExpiresAt)
		if _, err := n.Notify(ctx, tid, contracts.Notice{Template: NotifyTemplate, Audience: contracts.NoticeUser, UserID: person.ID,
			Data: d, DedupeKey: "pilot:approval:" + a.ID.String()}); err != nil {
			if apperr.IsNotFound(err) { // left the workspace meanwhile
				continue
			}
			s.d.Log.Warn("pilot: tell an approver", "approval_id", a.ID, "err", err)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	if firstErr != nil {
		return firstErr // retried: notify's dedupe key sends nobody twice
	}
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE pilot.approvals SET notified_at=$3 WHERE tenant_id=$1 AND id=$2 AND notified_at IS NULL`, tid, a.ID, now)
		return err
	})
}

// --- expiry (pilot.expire_approvals) --------------------------------------------------------------------------------

// runExpireApprovals expires the approvals nobody answered in time (connect's expireConfirmations pattern): the
// approval expired, its proposal expired with reason approval_expired (the day's budget it held is released), and
// nothing is done.
func (s *service) runExpireApprovals(ctx context.Context, _ jobs.Job) error {
	return s.expireApprovals(ctx, s.d.Clock.Now())
}

func (s *service) expireApprovals(ctx context.Context, now time.Time) error {
	type due struct{ tenant, id uuid.UUID }
	var list []due
	if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT tenant_id, approval_id FROM pilot.due_approvals($1, $2)`, now, 500)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d due
			if err := rows.Scan(&d.tenant, &d.id); err != nil {
				return err
			}
			list = append(list, d)
		}
		return rows.Err()
	}); err != nil {
		return err
	}
	for _, d := range list {
		if err := s.expireOne(ctx, d.tenant, d.id, now); err != nil {
			return err
		}
	}
	return nil
}

func (s *service) expireOne(ctx context.Context, tid, id uuid.UUID, now time.Time) error {
	var action string
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		a, err := s.st.approval(ctx, tx, tid, id, false)
		action = a.Action
		return err
	}); err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if err := s.st.lockAction(ctx, tx, tid, action); err != nil {
			return err
		}
		a, err := s.st.approval(ctx, tx, tid, id, true)
		if err != nil || a.Status != ApprovalPending || now.Before(a.ExpiresAt) {
			return err
		}
		via := ViaExpiry
		a.Status, a.DecidedAt, a.DecidedVia = ApprovalExpired, &now, &via
		if err := s.st.decideRow(ctx, tx, tid, a); err != nil {
			return err
		}
		pr, err := s.st.proposal(ctx, tx, tid, a.ProposalID, true)
		if err != nil {
			return err
		}
		if pr.Status == StatusAwaitingApproval {
			pr.Status, pr.Reasons, pr.UpdatedAt = StatusExpired, appendReason(pr.Reasons, ReasonApprovalExpired), now
			if err := s.st.updateProposal(ctx, tx, tid, pr); err != nil {
				return err
			}
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Actor: audit.System(ModuleID), Action: AuditApprovalExpired, Resource: "pilot.approval",
			ResourceID: a.ID.String(), RequestID: RequestIDOf(a.ProposalID), After: approvalAudit(a, ViaExpiry)})
	})
}
