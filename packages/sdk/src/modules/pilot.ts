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
import type { ID, Timestamp } from '../types'

type Opts = Omit<RequestOptions, 'body' | 'query'>

const P = '/v1/pilot'

export type PilotMode = 'off' | 'dry_run' | 'suggest' | 'approve' | 'act'

/** The metered action a command may charge itself (the autopilot adds no token of its own, D-1681). */
export type PilotTokenCode = 'shield_full_check' | 'confirmation_call' | (string & {})

export interface PilotAction {
  /** `<module>.<entity>.<verb>`, e.g. `sales.order.confirm`. */
  code: string
  title: string
  description: string
  /** The module that owns the command. */
  module: string
  via: 'rest'
  method: 'POST' | 'PATCH' | 'PUT'
  /** The route, `{name}` filled from the input field of that name. */
  path: string
  /** The permission the route requires (the agent principal holds it while the action is enabled). */
  permission: string
  input_schema: Record<string, unknown>
  /** Money leaves the merchant: two steps above the threshold (task C7). */
  money_out: boolean
  /** `input.amount_minor` or `proposal` (money-out actions only). */
  amount_from?: 'input.amount_minor' | 'proposal'
  reversible: boolean
  /** How a person undoes it (reversible actions only). */
  undo?: string
  /** Every action ships off (D-1681). */
  default_mode: PilotMode
  token_code?: PilotTokenCode
  /** The caller holds the permission (may switch it on or approve it). */
  caller_allowed: boolean
  /** The autopilot may run it now: its policy switches it on and the active agent principal holds its permission. */
  agent_allowed: boolean
}

/** The autopilot's agent principal. Never a secret: none exists. */
export interface AgentPrincipal {
  id: ID
  tenant_id: ID
  agent: 'pilot' | (string & {})
  /** "pilot@<workspace slug>" */
  name: string
  permissions: string[]
  /** The branches it reaches: its giver's current ones (null = every branch, [] = none). */
  branch_ids: ID[] | null
  /** The person who last gave it its rights; their current access narrows it. */
  created_by?: ID
  created_at: Timestamp
  updated_at?: Timestamp
  last_used_at?: Timestamp
  /** Revoked on the API keys page: the autopilot can do nothing until an action is enabled again (a new principal). */
  revoked_at?: Timestamp
}

export interface PilotAgent {
  /** null until the first action is enabled. */
  principal: AgentPrincipal | null
  active: boolean
  /** The catalogue codes it may run: switched on by their policy and covered by its permissions. */
  actions: string[]
  /** The flag `pilot.enabled`. */
  enabled: boolean
}

/** Quiet hours: "HH:MM" in the workspace's zone (may wrap past midnight); an `act` waits until they end. */
export interface PilotQuietHours {
  start: string
  end: string
}

/** One owner policy (task C3): an action's mode and limits for the workspace (`branch_id` null) or one branch. */
export interface PilotPolicy {
  /** null: no row yet, the action's default (off). */
  id: ID | null
  action: string
  branch_id: ID | null
  mode: PilotMode
  /** The currency of the amount limits. */
  currency: string
  /** Per action: a proposal above it is refused. */
  max_amount_minor: number | null
  /** Per day (the workspace's zone): at most this many, over the whole workspace, or over the branch for a branch's policy. */
  daily_count: number | null
  /** Per day: at most this much in all, counted like `daily_count`. */
  daily_amount_minor: number | null
  quiet_hours: PilotQuietHours | null
  dry_run_started_at?: Timestamp
  dry_run_ended_at?: Timestamp
  /** An owner let it act without the seven dry-run days (audited). */
  act_override_at?: Timestamp
  act_override_by?: ID
  /** Last written by an owner or admin: a branch manager may only make it stricter and may not remove it. */
  owner_held: boolean
  /** The anomaly stop paused the action after an unusual day (C7): it runs at off until a person resumes it. */
  paused_at?: Timestamp
  paused_reason?: PilotAnomalyReason
  /** The numbers behind the pause (baseline, today's count or amount, the threshold). */
  paused_detail?: Record<string, number | string>
  /** The ops incident it opened ("INC-NNNN"). */
  paused_incident?: string
  /** 0 until the first write; send it back on PUT (409 version_conflict when it moved). */
  version: number
  updated_by?: ID
  created_at?: Timestamp
  updated_at?: Timestamp
}

export interface PilotPolicyView extends PilotPolicy {
  /** No row: the action's default (off). */
  default: boolean
  title: string
  money_out: boolean
  /** The caller may change it (pilot.policy.manage, the action's permission, its branch in their scope). */
  caller_allowed: boolean
  /** Whole days of its last dry run (to now while it runs). */
  dry_run_days: number
  /** Seven dry-run days done, or an owner's override on record. */
  act_ready: boolean
  /** The mode it runs at: a branch's policy is held to the workspace's (the lower of the two; its limits apply too). */
  effective_mode: PilotMode
  /** A branch's policy an owner or admin wrote, and the caller is a branch manager: stricter only, never removed. */
  caller_held: boolean
}

export interface PilotPolicies {
  /** Per catalogue action the workspace's policy, then the branch policies in the caller's branches. */
  data: PilotPolicyView[]
  currency: string
  zone: string
  /** Money out above it is never `act` and needs two steps (Tk 5,000 or the equivalent, D-1681). */
  two_step_threshold_minor: number
  /** The plan has `act` (the ERP tier and above). */
  act_available: boolean
  dry_run_days_required: number
  /** The caller is an owner: may switch to `act` before the seven dry-run days, with a reason. */
  can_override_dry_run: boolean
  /** The flag `pilot.enabled`. */
  enabled: boolean
  /** The caller's branches (null: every branch). */
  branch_ids: ID[] | null
  /** The open one-tap stop (C7); null when not stopped. */
  stopped: PilotStop | null
  /** The caller holds pilot.stop. */
  can_stop: boolean
  /** The caller is an owner (who releases a stop). */
  can_release: boolean
}

/** The anomaly stop's triggers (C7). */
export type PilotAnomalyReason = 'anomaly_single_amount' | 'anomaly_day_count' | 'anomaly_day_amount'

/** One one-tap stop (C7): every policy and the flag switched off. */
export interface PilotStop {
  id: ID
  stopped_by: ID
  stopped_by_name: string
  via: 'console' | 'link'
  reason?: string
  /** The workspace's own override of `pilot.enabled` before it (a release restores it). */
  flag_before: 'on' | 'off' | 'unset'
  policies_off: number
  released_at?: Timestamp
  released_by?: ID
  created_at: Timestamp
}

export interface PilotStopView {
  stop: PilotStop | null
  /** The flag `pilot.enabled` now. */
  enabled: boolean
}

/** One would-have of a dry run: how many and their amount (in the workspace's currency). */
export interface PilotShadowOutcome {
  count: number
  amount_minor: number
  largest_minor: number
}

export interface PilotShadowAction {
  action: string
  title: string
  money_out: boolean
  /** The workspace policy's mode now. */
  mode: PilotMode
  dry_run_days: number
  act_ready: boolean
  would_have: Partial<Record<'act' | 'approve' | 'suggest' | 'refused', PilotShadowOutcome>>
  total: number
}

/** GET /v1/pilot/shadow (C6): the dry run's shadow log over the last days. */
export interface PilotShadow {
  days: number
  since: Timestamp
  currency: string
  actions: PilotShadowAction[]
  /** The period's newest dry-run proposals (at most 50). */
  items: PilotProposal[]
}

/** PUT /v1/pilot/policies/{action}: the whole policy (a limit left out or null is none). */
export interface PilotPolicyInput {
  branch_id?: ID | null
  mode: PilotMode
  max_amount_minor?: number | null
  daily_count?: number | null
  daily_amount_minor?: number | null
  quiet_hours?: PilotQuietHours | null
  override_dry_run?: boolean
  override_reason?: string
  version?: number
}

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

/** Where a proposal is (C4). Every outcome is recorded on the proposal. */
export type PilotProposalStatus =
  | 'queued'
  | 'executing'
  | 'executed'
  | 'failed'
  | 'refused'
  | 'awaiting_approval'
  | 'suggested'
  | 'dry_run'
  | 'skipped'
  /** A person rejected its approval (C5): nothing ran. */
  | 'rejected'
  /** Nobody approved it in time (C5): nothing ran. */
  | 'expired'

/** A refused or failed command as its module answered it (never an internal detail). */
export interface PilotCallError {
  status: number
  code: string
  message: string
  errors?: { field: string; code: string; message: string }[]
  /** The permission a 403 named (the agent principal does not hold it). */
  permission?: string
}

/** One proposal: a rule turned a source event into one catalogue action; the policy decided; the runtime recorded the outcome. */
export interface PilotProposal {
  id: ID
  action: string
  title: string
  money_out: boolean
  /** The deterministic rule that proposed it (e.g. `confirm_new_draft`). */
  rule: string
  dedupe_key: string
  source_event_id: ID
  source_event_type: string
  /** The entity it is about: an order, a purchase order, a listing draft, a conversation. */
  subject: string
  branch_id: ID | null
  /** The action's input: ids and fixed text only. */
  input: Record<string, unknown>
  /** null: the proposal carries no amount (money out is then never `act`). */
  amount_minor: number | null
  currency: string | null
  status: PilotProposalStatus
  /** The policy's mode when it was decided. */
  mode: Exclude<PilotMode, 'off'>
  /** What was decided; in dry run what would have happened. */
  outcome: 'act' | 'approve' | 'suggest' | 'refused'
  dry_run: boolean
  /** A dry run's outcome: what it would have done (C6). */
  would_have?: 'act' | 'approve' | 'suggest' | 'refused'
  two_step: boolean
  reasons: (PilotReason | (string & {}))[]
  /** An `act` inside the quiet hours runs then. */
  not_before?: Timestamp
  policy_id?: ID
  policy_version: number
  agent_id?: ID
  /** The command's HTTP status. */
  http_status?: number
  /** The command had already run under this proposal's idempotency key (a resumed execution). */
  replayed: boolean
  error?: PilotCallError
  attempts: number
  started_at?: Timestamp
  executed_at?: Timestamp
  version: number
  created_at: Timestamp
  updated_at: Timestamp
}

/** A deterministic rule that makes proposals. */
export interface PilotRule {
  name: string
  action: string
  events: string[]
  when: string
  does: string
}

export interface PilotProposals {
  /** Newest first; a branch manager sees its own branches' only. */
  data: PilotProposal[]
  /** Pass as `before` for the next (older) page; null on the last. */
  next_before: string | null
  /** The flag `pilot.enabled`. */
  enabled: boolean
  rules: PilotRule[]
}

export interface PilotProposalQuery {
  status?: PilotProposalStatus
  action?: string
  rule?: string
  before?: string
  limit?: number
}

export type PilotApprovalStatus = 'pending' | 'approved' | 'rejected' | 'expired'

/** One approval (C5): a proposal waiting for (or decided by) a person, decided once. */
export interface PilotApproval {
  id: ID
  proposal_id: ID
  action: string
  title: string
  branch_id: ID | null
  /** Money leaves the merchant: never approved from the emailed or texted link, only signed in. */
  money_out: boolean
  /** Money out above the two-step threshold (or of an unknown amount): approved only with two-step login. */
  two_step: boolean
  amount_minor: number | null
  currency: string | null
  status: PilotApprovalStatus
  /** 24 hours after it opened: unanswered, it expires and nothing is done. */
  expires_at: Timestamp
  decided_at?: Timestamp
  decided_by?: ID
  decided_by_name?: string
  decided_via?: 'console' | 'link' | 'expiry'
  reason?: string
  /** The approvers were sent their links. */
  notified_at?: Timestamp
  /** The last writer of the workspace policy that let the autopilot ask: with two or more owners and admins, not the one who approves money out above the threshold (C7). */
  policy_by?: ID
  version: number
  created_at: Timestamp
  updated_at: Timestamp
}

/** Why the caller cannot decide an approval. */
export type PilotApprovalBlock = 'decided' | 'expired' | 'person_required' | 'permission_denied' | 'mfa_required' | 'different_approver'

export interface PilotApprovalView extends PilotApproval {
  proposal: PilotProposal
  /** Pending, and the caller may approve or reject it now. */
  caller_can_decide: boolean
  blocked?: PilotApprovalBlock
  /** The permission the caller lacks (`blocked: permission_denied`). */
  permission?: string
}

export interface PilotApprovals {
  /** Newest first, at most 200; a branch manager sees its own branches' only. */
  data: PilotApprovalView[]
  /** How many wait for the caller's own decision: pending, not past `expires_at`, in their branches, of actions they may
   * decide (`pilot.approve` and the action's permission); 0 for someone who can decide none. */
  pending: number
  /** The flag `pilot.enabled`. */
  enabled: boolean
  ttl_hours: number
}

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
