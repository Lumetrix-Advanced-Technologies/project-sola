/**
 * pilot — the owlKEEPER autopilot (/v1/pilot/…; public beta track C, ADR-0030). Server:
 * services/core/internal/modules/pilot; docs: kb/architecture/modules/pilot.md.
 *
 * "AI proposes, core disposes" (D-1681): the autopilot does only what its closed action catalogue lists, as the
 * workspace's agent principal ("pilot@<workspace>", an API-key row with no secret holding exactly the permissions of
 * the enabled actions, never a role), through the same routes and permission checks a person uses. The principal is
 * listed and revocable on the API keys page (`kind: "agent"`). There is no route that runs an action.
 *
 * Proposals (C4): deterministic core rules turn source events into proposals of catalogue actions; the owner policy
 * decides and the runtime records every outcome on the proposal (`GET /v1/pilot/proposals`, the Activity page).
 *
 * Approvals (C5): a proposal the policy sends for approval waits in `GET /v1/pilot/approvals`; a person holding
 * `pilot.approve` and the action's own permission approves or rejects it once (money out above the two-step threshold
 * needs a session with two-step login). Every owner and admin also gets it by email and SMS with a signed, single-use
 * link (`/public/v1/pilot/decide/{token}`, no session: one tap, except money out, which is approved signed in only).
 *
 * Dry run and safety (C6, C7): a dry run records what it would have done (`would_have`) and `GET /v1/pilot/shadow` sums it
 * with its amounts; a daily digest (email and SMS) carries each owner's and admin's own stop link; `POST /v1/pilot/stop`
 * switches every policy and the flag off in one tap (an owner releases it, every policy staying off); the anomaly stop
 * pauses an action after an unusual day until a person resumes it; money out above the two-step threshold is approved by
 * someone other than the policy's writer when the workspace has two or more owners and admins.
 *
 * Permissions: `pilot.read` (catalogue, principal, policies, proposals, approvals), `pilot.policy.manage` (the owner policies, C3; a branch
 * manager its own branches'), `pilot.approve` (C5), `pilot.stop` (C7). The flag `pilot.enabled` is off at launch and
 * every action ships `off`; `act` needs the ERP tier and seven dry-run days (or an owner's audited override), and money
 * out above the two-step threshold is never `act` (D-1681).
 */
import type { RequestOptions, OwletlyClient } from '../client'
import type { ID } from '../types'
import type { PilotAction, PilotAgent, PilotApprovalStatus, PilotApprovalView, PilotApprovals, PilotPolicies, PilotPolicyInput, PilotPolicyView, PilotProposal, PilotProposalStatus, PilotProposals, PilotShadow, PilotStopView } from '../generated/pilot.generated'
export type * from '../generated/pilot.generated'

type Opts = Omit<RequestOptions, 'body' | 'query'>

const P = '/v1/pilot'

/** The metered action a command may charge itself (the autopilot adds no token of its own, D-1681). */
export type PilotTokenCode = 'shield_full_check' | 'confirmation_call' | (string & {})

/** The anomaly stop's triggers (C7). */
export type PilotAnomalyReason = 'anomaly_single_amount' | 'anomaly_day_count' | 'anomaly_day_amount'

/** Why a decision is below its policy's mode (the shadow log and approvals show them). */
export type PilotReason =
  | 'amount_unknown'
  | 'currency_mismatch'
  | 'over_amount_limit'
  | 'over_daily_count'
  | 'over_daily_amount'
  | 'two_step_threshold'
  | 'plan_without_act'
  | 'quiet_hours'
  | 'workspace_ceiling'
  | 'no_longer_applies'
  | 'policy_changed'
  | 'outcome_unknown'
  /** Its job ran out of attempts before the call: refused, it never ran. */
  | 'execution_unavailable'
  | 'rejected_by_approver'
  | 'approval_expired'
  | 'action_paused'
  | PilotAnomalyReason

export interface PilotProposalQuery {
  status?: PilotProposalStatus
  action?: string
  rule?: string
  before?: string
  limit?: number
}

/** Why the caller cannot decide an approval. */
export type PilotApprovalBlock = 'decided' | 'expired' | 'person_required' | 'permission_denied' | 'mfa_required' | 'different_approver'

export const pilot = {
  /** The catalogue with the caller's permission per action, and the agent principal. */
  listActions: (c: OwletlyClient, opts?: Opts) => c.get<{ data: PilotAction[]; agent: PilotAgent }>(`${P}/actions`, opts),
  getAgent: (c: OwletlyClient, opts?: Opts) => c.get<PilotAgent>(`${P}/agent`, opts),
  /** The owner policies: every action (off by default) and the branch policies in the caller's branches. */
  listPolicies: (c: OwletlyClient, opts?: Opts) => c.get<PilotPolicies>(`${P}/policies`, opts),
  /** Sets an action's policy for the workspace or a branch (a person only; switching it on needs the action's permission). */
  setPolicy: (c: OwletlyClient, action: string, input: PilotPolicyInput, opts?: Opts) =>
    c.put<PilotPolicyView>(`${P}/policies/${encodeURIComponent(action)}`, input, opts),
  /** Removes a branch's own policy: the workspace's applies to the branch again. */
  removeBranchPolicy: (c: OwletlyClient, action: string, branchId: ID, opts?: Opts) =>
    c.delete<void>(`${P}/policies/${encodeURIComponent(action)}`, { ...opts, query: { branch_id: branchId } }),
  /** What the autopilot proposed and what became of it, newest first (C4). */
  listProposals: (c: OwletlyClient, q: PilotProposalQuery = {}, opts?: Opts) =>
    c.get<PilotProposals>(`${P}/proposals`, { ...opts, query: { ...q } }),
  getProposal: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<PilotProposal>(`${P}/proposals/${encodeURIComponent(id)}`, opts),
  /** The approvals inbox (C5): `pending` by default, or `approved`, `rejected`, `expired`, `all`. */
  listApprovals: (c: OwletlyClient, status: PilotApprovalStatus | 'all' = 'pending', opts?: Opts) =>
    c.get<PilotApprovals>(`${P}/approvals`, { ...opts, query: { status } }),
  getApproval: (c: OwletlyClient, id: ID, opts?: Opts) => c.get<PilotApprovalView>(`${P}/approvals/${encodeURIComponent(id)}`, opts),
  /** Approves it (pilot.approve and the action's permission; two-step login for money out above the threshold): its job runs it. */
  approve: (c: OwletlyClient, id: ID, reason?: string, opts?: Opts) =>
    c.post<PilotApprovalView>(`${P}/approvals/${encodeURIComponent(id)}/approve`, reason ? { reason } : undefined, opts),
  /** Rejects it: nothing runs, and the day's budget it held is released. */
  reject: (c: OwletlyClient, id: ID, reason?: string, opts?: Opts) =>
    c.post<PilotApprovalView>(`${P}/approvals/${encodeURIComponent(id)}/reject`, reason ? { reason } : undefined, opts),
  /** The dry run's shadow log (C6): per action what it would have done and for how much, and the newest entries. */
  shadow: (c: OwletlyClient, q: { days?: number; action?: string } = {}, opts?: Opts) =>
    c.get<PilotShadow>(`${P}/shadow`, { ...opts, query: { ...q } }),
  /** Stops the autopilot at once (pilot.stop): every policy off and the flag off. */
  stop: (c: OwletlyClient, reason?: string, opts?: Opts) => c.post<PilotStopView>(`${P}/stop`, reason ? { reason } : undefined, opts),
  /** Releases a stop (an owner): the flag back as it was; every policy stays off. */
  release: (c: OwletlyClient, opts?: Opts) => c.post<PilotStopView>(`${P}/release`, undefined, opts),
  /** Resumes an action the anomaly stop paused (as for switching it on). */
  resumePolicy: (c: OwletlyClient, action: string, opts?: Opts) =>
    c.post<PilotPolicyView>(`${P}/policies/${encodeURIComponent(action)}/resume`, undefined, opts),
}

export const pilotKeys = {
  all: ['pilot'] as const,
  actions: () => ['pilot', 'actions'] as const,
  agent: () => ['pilot', 'agent'] as const,
  policies: () => ['pilot', 'policies'] as const,
  proposals: (q: PilotProposalQuery = {}) => ['pilot', 'proposals', q] as const,
  proposal: (id: ID) => ['pilot', 'proposal', id] as const,
  approvals: (status: PilotApprovalStatus | 'all' = 'pending') => ['pilot', 'approvals', status] as const,
  approval: (id: ID) => ['pilot', 'approval', id] as const,
  shadow: (q: { days?: number; action?: string } = {}) => ['pilot', 'shadow', q] as const,
}
