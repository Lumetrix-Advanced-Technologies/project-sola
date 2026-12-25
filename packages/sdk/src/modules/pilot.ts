/**
 * pilot — the owlKEEPER autopilot (/v1/pilot/…; public beta track C, ADR-0030). Server:
 * services/core/internal/modules/pilot; docs: kb/architecture/modules/pilot.md.
 *
 * "AI proposes, core disposes" (D-1681): the autopilot does only what its closed action catalogue lists, as the
 * workspace's agent principal ("pilot@<workspace>", an API-key row with no secret holding exactly the permissions of
 * the enabled actions, never a role), through the same routes and permission checks a person uses. The principal is
 * listed and revocable on the API keys page (`kind: "agent"`). There is no route that runs an action.
 *
 * Permissions: `pilot.read` (catalogue, principal), `pilot.policy.manage`, `pilot.approve`, `pilot.stop` (tasks C3-C7).
 * The flag `pilot.enabled` is off at launch and every action ships `off`.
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

export const pilot = {
  /** The catalogue with the caller's permission per action, and the agent principal. */
  listActions: (c: OwletlyClient, opts?: Opts) => c.get<{ data: PilotAction[]; agent: PilotAgent }>(`${P}/actions`, opts),
  getAgent: (c: OwletlyClient, opts?: Opts) => c.get<PilotAgent>(`${P}/agent`, opts),
}

export const pilotKeys = {
  all: ['pilot'] as const,
  actions: () => ['pilot', 'actions'] as const,
  agent: () => ['pilot', 'agent'] as const,
}
