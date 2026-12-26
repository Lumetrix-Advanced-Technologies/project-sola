/**
 * connect · Meta — one-click "Connect Facebook & Instagram" and "Connect WhatsApp" in owletly connect → Apps & channels
 * (ADR-0025 §4, D-744). The seller's Pages, Instagram professional accounts and WhatsApp numbers become owlKEEPER
 * inbox channels (AI agent, comment replies, broadcasts) without pasting a token. Server: /v1/connect/meta (connect)
 * on closer's contracts.MetaChannels port · docs: kb/architecture/integrations/meta.md.
 *
 * Flow (live): `startMeta(c, 'facebook')` → load the Facebook JS SDK with `app_id`, then
 * `FB.login(cb, metaLoginOptions(start))` (Facebook Login for Business: `config_id`, `response_type: 'code'`,
 * `override_default_response_type: true`) → post `{state, code}` to `completeFacebook`. WhatsApp Embedded Signup v4:
 * same with kind `whatsapp`; listen for the `WA_EMBEDDED_SIGNUP` message event (`event: 'FINISH'` carries `waba_id`,
 * `phone_number_id`, `business_id`) and post them with the code to `completeWhatsApp`.
 *
 * Flow (simulator, `mode === 'simulator'`): open `consent_url` (the TEST consent page: pick pages, Instagram accounts
 * or a number); it returns to the console with `?meta=<kind>&state=&code=` (+ WhatsApp ids) — `parseMetaReturn`.
 * Always show a TEST badge in simulator mode.
 *
 * Secrets: tokens are sealed server-side and never returned (hints and expiries only). Access: reads need
 * `connect.read`; everything else `connect.manage`.
 */
import type { RequestOptions, OwletlyClient } from '../client'
import type { ID, Timestamp } from '../types'
import type { MetaAsset, MetaConnectStatus, MetaDisconnect, MetaFacebookComplete, MetaKind, MetaSimulatedInbound, MetaSimulatedResult, MetaStart, MetaWhatsAppComplete } from '../generated/connectMeta.generated'
export type * from '../generated/connectMeta.generated'

type Opts = Omit<RequestOptions, 'body' | 'query'>

const API = '/v1/connect/meta'
export type MetaChannel = 'messenger' | 'instagram' | 'whatsapp'
export type MetaStatusValue = 'active' | 'reauth_required' | 'disconnected'
export type MetaSubscriptionState = 'unknown' | 'subscribed' | 'partial' | 'failed' | 'unsubscribed'
export type MetaRegistrationState = 'not_applicable' | 'pending' | 'registered' | 'failed' | 'expired'
export type CAPIMode = 'off' | 'meta_sources' | 'all_orders'

export const connectMeta = {
  status: (c: OwletlyClient, opts?: Opts) => c.get<MetaConnectStatus>(API, opts),
  /** Open a consent session (15 minutes, single use). `returnPath` is a console path such as /apps/channels. */
  start: (c: OwletlyClient, kind: MetaKind, returnPath?: string, opts?: Opts) =>
    c.post<MetaStart>(`${API}/${kind}/start`, returnPath ? { return_path: returnPath } : undefined, opts),
  completeFacebook: (c: OwletlyClient, input: MetaFacebookComplete, opts?: Opts) =>
    c.post<MetaConnectStatus>(`${API}/facebook/complete`, input, opts),
  completeWhatsApp: (c: OwletlyClient, input: MetaWhatsAppComplete, opts?: Opts) =>
    c.post<MetaConnectStatus>(`${API}/whatsapp/complete`, input, opts),
  /** Subscribe owletly's app to the webhooks again (one asset, or all). */
  resubscribe: (c: OwletlyClient, assetId?: ID, opts?: Opts) =>
    c.post<MetaConnectStatus>(`${API}/resubscribe`, assetId ? { asset_id: assetId } : undefined, opts),
  /** Token health: debug_token, expiry, page tokens re-derived, pending WhatsApp registration retried. */
  check: (c: OwletlyClient, loginId?: ID, opts?: Opts) =>
    c.post<MetaConnectStatus>(`${API}/check`, loginId ? { login_id: loginId } : undefined, opts),
  /** Unsubscribe the webhooks and delete the tokens (a page takes its Instagram account along). */
  disconnect: (c: OwletlyClient, input: MetaDisconnect, opts?: Opts) => c.post<MetaConnectStatus>(`${API}/disconnect`, input, opts),
  /** Simulator mode only: a customer message or comment through closer's real webhook path. */
  simulate: (c: OwletlyClient, input: MetaSimulatedInbound, opts?: Opts) => c.post<MetaSimulatedResult>(`${API}/simulate`, input, opts),
}

/** TanStack Query keys. */
/** A Meta data deletion request as its public status page shows it (no personal data). */
export interface MetaDataDeletion {
  confirmation_code: string
  kind: 'data_deletion' | 'deauthorize'
  status: 'received' | 'completed' | 'failed'
  workspaces: number
  logins_erased: number
  assets_disconnected: number
  requested_at: Timestamp
  completed_at?: Timestamp
}

/** Public paths of Meta's Data Deletion Request Callback and Deauthorize Callback (App Dashboard fields). */
export const META_DATA_DELETION_PATH = '/public/v1/closer/meta/data-deletion'
export const META_DEAUTHORIZE_PATH = '/public/v1/closer/meta/deauthorize'

/** The status of a data deletion request by its confirmation code (public, no credential). 404 unknown code. */
export function metaDataDeletionStatus(c: OwletlyClient, code: string, opts?: Opts) {
  return c.get<MetaDataDeletion>(`${META_DATA_DELETION_PATH}/${encodeURIComponent(code)}`, opts)
}

export const connectMetaKeys = {
  all: ['connect', 'meta'] as const,
  status: () => ['connect', 'meta', 'status'] as const,
}

/** FB.login options of a live start (Facebook Login for Business / Embedded Signup). */
export function metaLoginOptions(start: Pick<MetaStart, 'config_id' | 'login_options'>): Record<string, unknown> {
  return { config_id: start.config_id, response_type: 'code', override_default_response_type: true, ...(start.login_options ?? {}) }
}

/** What the console's return URL carries after the TEST consent page (or what the JS SDK callback produced). */
export type MetaReturn =
  | { result: 'consented'; kind: 'facebook'; state: string; code: string }
  | { result: 'consented'; kind: 'whatsapp'; state: string; code: string; waba_id: string; phone_number_id: string; business_id: string }
  | { result: 'denied'; kind: MetaKind; state: string }
  | { result: 'none' }

export function parseMetaReturn(search: string): MetaReturn {
  const q = new URLSearchParams(search)
  const kind = q.get('meta')
  if (kind !== 'facebook' && kind !== 'whatsapp') return { result: 'none' }
  const state = q.get('state') ?? ''
  if (q.get('error') || !q.get('code')) return { result: 'denied', kind, state }
  const code = q.get('code') ?? ''
  if (kind === 'facebook') return { result: 'consented', kind, state, code }
  return {
    result: 'consented',
    kind,
    state,
    code,
    waba_id: q.get('waba_id') ?? '',
    phone_number_id: q.get('phone_number_id') ?? '',
    business_id: q.get('business_id') ?? '',
  }
}

/** Assets that need the owner (reconnect, failed subscription, overdue WhatsApp registration). */
export function metaNeedsAttention(a: MetaAsset, now: Date = new Date()): boolean {
  if (a.status === 'disconnected') return false
  if (a.reauth_required || !a.token_valid) return true
  if (a.subscription_state === 'failed' || a.subscription_state === 'partial' || a.subscription_state === 'unsubscribed') return true
  if (a.registration_state === 'expired') return true
  return !!a.register_by && (a.registration_state === 'pending' || a.registration_state === 'failed') &&
    new Date(a.register_by).getTime() - now.getTime() < 2 * 24 * 3600 * 1000
}
