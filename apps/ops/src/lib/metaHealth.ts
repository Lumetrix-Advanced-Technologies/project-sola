// Meta (closer) in ops' connect views: the one-click and channel health of every workspace, from closer's health
// details (connect.ts).
import { isObj, num, objArr, optStr, str, type Obj } from './connectJson'

// ───────────────────────────── Meta (closer) ─────────────────────────────

interface MetaWorkspaceHealth {
  tenant_id: string
  assets: number
  invalid_tokens: number
  tokens_expiring_7d: number
  subscription_problems: number
  registration_pending: number
  registration_overdue: number
  capi_failed_24h: number
  capi_sent_24h: number
}

interface MetaHealth {
  status: string
  mode: string
  graphVersion: string | null
  counts: { invalid_tokens: number; subscription_problems: number; registration_overdue: number; capi_failed_24h: number }
  workspaces: MetaWorkspaceHealth[]
  /** closer capped the list (500 workspaces, closer.meta_health): a workspace missing from it is unread there (BUG-1028) */
  truncated: boolean
  present: boolean
  /** why the counters could not be read: closer's query failed (`meta_connect.error`) or the whole health check did
   *  ('health check timed out'); null when read (N-08 review: an unread list is not "none connected") */
  error: string | null
}

export function parseMetaHealth(health: { status?: string; details?: unknown } | null | undefined): MetaHealth {
  const d = isObj(health?.details) ? health.details : {}
  const mc = isObj(d.meta_connect) ? d.meta_connect : null
  const c = mc && isObj(mc.counts) ? mc.counts : {}
  return {
    status: str(health?.status, 'unknown'),
    mode: str(mc?.mode, str(d.integrations_mode, 'unknown')),
    graphVersion: optStr(mc?.graph_version),
    counts: { invalid_tokens: num(c.invalid_tokens), subscription_problems: num(c.subscription_problems), registration_overdue: num(c.registration_overdue), capi_failed_24h: num(c.capi_failed_24h) },
    workspaces: objArr(mc?.workspaces).map((o) => ({
      tenant_id: str(o.tenant_id),
      assets: num(o.assets),
      invalid_tokens: num(o.invalid_tokens),
      tokens_expiring_7d: num(o.tokens_expiring_7d),
      subscription_problems: num(o.subscription_problems),
      registration_pending: num(o.registration_pending),
      registration_overdue: num(o.registration_overdue),
      capi_failed_24h: num(o.capi_failed_24h),
      capi_sent_24h: num(o.capi_sent_24h),
    })),
    truncated: mc?.truncated === true,
    present: mc !== null,
    error: healthError(d, mc),
  }
}

/** The error of one health detail (`{error}` when closer's query failed) or, when the detail is missing, of the whole
 *  health check (ops answers `{error: 'health check timed out'}` in place of the details). */
function healthError(details: Obj, detail: Obj | null): string | null {
  return detail ? optStr(detail.error) : optStr(details.error)
}

/** Needs attention: the same conditions that make closer degraded, plus tokens about to expire and failed CAPI events. */
export function metaWorkspaceProblems(w: MetaWorkspaceHealth): string[] {
  const out: string[] = []
  if (w.invalid_tokens) out.push(`${w.invalid_tokens} invalid ${w.invalid_tokens === 1 ? 'token' : 'tokens'}: the owner must reconnect`)
  if (w.subscription_problems) out.push(`${w.subscription_problems} webhook ${w.subscription_problems === 1 ? 'subscription' : 'subscriptions'} broken`)
  if (w.registration_overdue) out.push(`${w.registration_overdue} WhatsApp ${w.registration_overdue === 1 ? 'registration' : 'registrations'} overdue`)
  if (w.tokens_expiring_7d) out.push(`${w.tokens_expiring_7d} ${w.tokens_expiring_7d === 1 ? 'token expires' : 'tokens expire'} within 7 days`)
  if (w.capi_failed_24h) out.push(`${w.capi_failed_24h} Conversions API ${w.capi_failed_24h === 1 ? 'event' : 'events'} failed (24 h)`)
  return out
}

export const META_CHANNEL_LABEL: Record<string, string> = { messenger: 'Facebook Page', instagram: 'Instagram', whatsapp: 'WhatsApp number' }

/**
 * The inbox channels a workspace has connected (closer's health `details.channels`, from closer.channel_accounts): every
 * channel the console inbox lists, one-click or not. `meta_connect` counts only the one-click assets, so a channel
 * connected with a pasted token, by the demo seed or in the simulator shows here and not there (N-08).
 */
export interface ChannelWorkspaceHealth {
  tenant_id: string
  messenger: number
  instagram: number
  whatsapp: number
  needs_attention: number
}

interface ChannelHealth {
  workspaces: ChannelWorkspaceHealth[]
  /** closer capped the list (1,500 workspace × channel rows, closer.channel_health) and left out the workspaces past
   *  the cap: one missing from it is unread there, never "none connected" (BUG-1028) */
  truncated: boolean
  /** closer reported the list (false: an owletly-core older than closer migration 0011, or a health check that failed) */
  present: boolean
  /** why the list could not be read (closer's query failed, or the whole health check did); null when read */
  error: string | null
}

export function parseChannelHealth(health: { details?: unknown } | null | undefined): ChannelHealth {
  const d = isObj(health?.details) ? health.details : {}
  const ch = isObj(d.channels) ? d.channels : null
  return {
    workspaces: objArr(ch?.workspaces).map((o) => ({
      tenant_id: str(o.tenant_id),
      messenger: num(o.messenger),
      instagram: num(o.instagram),
      whatsapp: num(o.whatsapp),
      needs_attention: num(o.needs_attention),
    })),
    truncated: ch?.truncated === true,
    present: ch !== null,
    error: healthError(d, ch),
  }
}

/** Whether a health list was read: present and without an error. Only then may ops say "none connected" (N-08 review). */
export const healthRead = (h: { present: boolean; error: string | null }) => h.present && h.error === null

/** Why a health list is not there, for "could not be read: …" (the error, or the list missing from an older core). */
export const healthUnreadReason = (h: { present: boolean; error: string | null }) => h.error ?? (h.present ? '' : 'this owletly-core does not report it')

type HealthList = { present: boolean; error: string | null; truncated: boolean; workspaces: readonly { tenant_id: string }[] }

/**
 * Whether a health list speaks for one workspace: read, and either complete or listing it. closer caps both lists and
 * says `truncated` when it hit the cap; a workspace past the cap is unread there, never "none connected" (BUG-1028).
 */
export const healthReadFor = (h: HealthList, tenantId: string) => healthRead(h) && (!h.truncated || h.workspaces.some((w) => w.tenant_id === tenantId))

/** Why a health list does not speak for one workspace, for "could not be read: …" (healthUnreadReason, or the cap). */
export const healthUnreadReasonFor = (h: HealthList, tenantId: string) =>
  healthReadFor(h, tenantId) ? '' : healthRead(h) ? 'closer’s list is capped and stops before this workspace' : healthUnreadReason(h)

const META_CHANNEL_PLURAL: Record<string, string> = { messenger: 'Facebook Pages', instagram: 'Instagram accounts', whatsapp: 'WhatsApp numbers' }

/** "Facebook Page, Instagram and 2 WhatsApp numbers": the connected channels of a workspace in words ('' when none). */
export function channelSummary(w: ChannelWorkspaceHealth): string {
  const parts = (['messenger', 'instagram', 'whatsapp'] as const)
    .filter((ch) => w[ch] > 0)
    .map((ch) => (w[ch] === 1 ? META_CHANNEL_LABEL[ch] : `${w[ch]} ${META_CHANNEL_PLURAL[ch]}`))
  return parts.length > 1 ? `${parts.slice(0, -1).join(', ')} and ${parts[parts.length - 1]}` : (parts[0] ?? '')
}

/** A row of ops' Meta workspaces table: the one-click counters (zero when the workspace has none) with its inbox channels. */
export interface MetaWorkspaceRow extends MetaWorkspaceHealth {
  channels: ChannelWorkspaceHealth | null
}

/**
 * Every workspace with a connected Meta inbox channel or a one-click asset: closer's two health lists joined by
 * workspace. A workspace whose channels were seeded, pasted or simulated has no one-click row and is listed too (N-08).
 */
export function metaWorkspaceRows(meta: readonly MetaWorkspaceHealth[], channels: readonly ChannelWorkspaceHealth[]): MetaWorkspaceRow[] {
  const chOf = new Map(channels.map((c) => [c.tenant_id, c]))
  const rows: MetaWorkspaceRow[] = meta.map((m) => ({ ...m, channels: chOf.get(m.tenant_id) ?? null }))
  const seen = new Set(meta.map((m) => m.tenant_id))
  for (const c of channels) {
    if (seen.has(c.tenant_id)) continue
    rows.push({ tenant_id: c.tenant_id, assets: 0, invalid_tokens: 0, tokens_expiring_7d: 0, subscription_problems: 0, registration_pending: 0, registration_overdue: 0, capi_failed_24h: 0, capi_sent_24h: 0, channels: c })
  }
  return rows
}

/** What needs attention in a row: the one-click problems and the inbox channels in `needs_attention`. */
export function metaRowProblems(w: MetaWorkspaceRow): string[] {
  const out = metaWorkspaceProblems(w)
  const n = w.channels?.needs_attention ?? 0
  if (n) out.push(`${n} ${n === 1 ? 'channel needs' : 'channels need'} attention in the inbox settings`)
  return out
}

/** The public status page of a confirmation code (served by owletly-core; Meta shows it to the person). */
export const dataDeletionStatusPath = (code: string) => `/public/v1/closer/meta/data-deletion/${encodeURIComponent(code)}`
