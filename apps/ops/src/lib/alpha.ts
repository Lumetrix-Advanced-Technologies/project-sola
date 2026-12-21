/**
 * The internal alpha in ops (founders A-01, A-13, A-14, A-27; kb/runbooks/alpha.md): the manifest actions behind the
 * Alpha page and what they answer. They run through the generic, audited action endpoint
 * (POST /ops/v1/modules/{module}/actions/{key}); one-time passwords in their results are shown once and never kept
 * (owletly-core sends them with no replay and redacts them from the audit log).
 */
import type { OwletlyClient } from '@owletly/sdk'
import { ops, type ActionResult } from '@owletly/sdk/modules/ops'

export const ALPHA_ACTIONS = {
  createTesterWorkspace: { module: 'ops', key: 'ops.create_tester_workspace', dangerous: false },
  addWorkspaceMember: { module: 'ops', key: 'ops.add_workspace_member', dangerous: false },
  allowlistList: { module: 'identity', key: 'identity.access_allowlist_list', dangerous: false },
  allowlistAdd: { module: 'identity', key: 'identity.access_allowlist_add', dangerous: false },
  allowlistRemove: { module: 'identity', key: 'identity.access_allowlist_remove', dangerous: true },
  listOperators: { module: 'identity', key: 'identity.list_platform_admins', dangerous: false },
  resetTwoStep: { module: 'identity', key: 'identity.reset_two_step', dangerous: true },
} as const

export type AlphaAction = keyof typeof ALPHA_ACTIONS

/** Runs one of the alpha's actions; a dangerous one carries the operator's confirmation and reason. */
export async function runAlpha<T>(c: OwletlyClient, action: AlphaAction, input: unknown, opts: { tenantId?: string | null; reason?: string } = {}): Promise<T> {
  const a = ALPHA_ACTIONS[action]
  const res: ActionResult = await ops.runAction(c, a.module, a.key, {
    input,
    tenant_id: opts.tenantId ?? null,
    confirm: a.dangerous ? true : undefined,
    reason: opts.reason || undefined,
  })
  return res.result as T
}

/** Tester profiles (A-27): the team gets every module; a friendly shop the main flow, connect and owlEDU. */
export const PROFILES = [
  { value: 'team', label: 'Team member', help: 'Every module.' },
  { value: 'shop', label: 'Friendly shop', help: 'The main flow (chat to order, stock, books, payments), connect and owlEDU.' },
] as const
export type TesterProfile = (typeof PROFILES)[number]['value']

export const ROLES = ['owner', 'admin', 'accountant', 'sales', 'warehouse', 'marketer', 'viewer'] as const

/** ops.create_tester_workspace input. */
export interface TesterWorkspaceInput {
  name: string
  slug: string
  owner_email: string
  owner_name: string
  profile: TesterProfile
  country: string
  note?: string
}

export interface OwnerResult {
  user_id: string
  email: string
  name: string
  created: boolean
  temporary_password?: string
  /** owletly-core's notifications module emailed the one-time password (then none is shown). */
  invitation_sent?: boolean
}

/** ops.create_tester_workspace result (services/core ops alpha.go TesterWorkspace). */
export interface TesterWorkspace {
  tenant: { id: string; slug: string; name: string; plan?: string }
  owner?: OwnerResult | null
  profile: TesterProfile
  plan: string
  plan_applied: boolean
  allowlisted: boolean
}

/** ops.add_workspace_member result. */
export interface MemberResult {
  tenant_id: string
  slug: string
  user_id: string
  email: string
  role: string
  created: boolean
  temporary_password?: string
  invitation_sent?: boolean
  allowlisted?: boolean
}

export interface AllowlistEntry {
  email: string
  note: string
  added_by: string
  created_at: string
}

export interface AllowlistView {
  enabled: boolean
  forced_by_alpha: boolean
  entries: AllowlistEntry[]
}

export interface OperatorView {
  user_id: string
  email: string
  name: string
  two_step_enabled: boolean
  disabled: boolean
  created_at: string
  last_login_at: string | null
}

export interface OperatorsView {
  operators: OperatorView[]
  max: number
  two_step_required: boolean
}

/**
 * identity.reset_two_step's answer (BUG-0852): whether two-step login was on, and whether the security notice was
 * emailed (false: no notifications module, no mail server, or nothing was on to reset).
 */
export interface TwoStepReset {
  email?: string
  two_step_enabled?: boolean
  was_enabled?: boolean
  notice_sent?: boolean
}

/**
 * What the operator is told after resetting someone's two-step login (BUG-1036: the result was thrown away). Unless the
 * notice was emailed, they must tell the person themselves; a core that does not say (no notice_sent) counts as not
 * emailed. `keep`: the toast stays until dismissed, since it asks the operator to act.
 */
export function twoStepResetNotice(email: string, r: TwoStepReset | undefined): { tone: 'ok' | 'degraded' | 'info'; title: string; description: string; keep: boolean } {
  if (r?.notice_sent) return { tone: 'ok', title: `Two-step login reset for ${email}`, description: 'A security notice was emailed to them.', keep: false }
  if (r?.was_enabled === false) {
    return { tone: 'info', title: `Two-step login was already off for ${email}`, description: 'Nothing was turned off, so no notice was emailed.', keep: false }
  }
  return {
    tone: 'degraded',
    title: `Two-step login reset for ${email}`,
    description: 'No notice was emailed: tell them yourself, through a channel you know is theirs.',
    keep: true,
  }
}

/** A workspace slug from its name: lower-case letters, digits and dashes (2-63, as owletly-core requires). */
export function slugFromName(name: string): string {
  return name
    .toLowerCase()
    .normalize('NFKD')
    .replace(/[̀-ͯ]/g, '')
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 63)
    .replace(/-+$/g, '')
}

const EMAIL = /^[^\s@<>]+@[^\s@<>]+\.[^\s@<>]+$/

/** Emails typed one per line, or separated by commas or spaces: the valid ones, lower-cased, once each, and the rest. */
export function parseEmails(text: string): { valid: string[]; invalid: string[] } {
  const all = text
    .split(/[\s,;]+/)
    .map((s) => s.trim().toLowerCase())
    .filter(Boolean)
  const valid = [...new Set(all.filter((e) => EMAIL.test(e)))]
  const invalid = [...new Set(all.filter((e) => !EMAIL.test(e)))]
  return { valid, invalid }
}

/** The one-time password a result carries, if the account was new and no invitation went out. */
export function oneTimePasswordOf(r: { temporary_password?: string } | null | undefined): string | null {
  return r?.temporary_password ? r.temporary_password : null
}

/** The address a new account's one-time password was emailed to (the notifications module), if it was. */
export function emailedInvitationOf(r: { email: string; temporary_password?: string; invitation_sent?: boolean } | null | undefined): string | null {
  return r?.invitation_sent && !r.temporary_password ? r.email : null
}
