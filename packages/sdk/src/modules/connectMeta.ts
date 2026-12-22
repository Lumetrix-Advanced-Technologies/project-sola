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

type Opts = Omit<RequestOptions, 'body' | 'query'>

const API = '/v1/connect/meta'

export type MetaKind = 'facebook' | 'whatsapp'
export type MetaMode = 'simulator' | 'live'
export type MetaChannel = 'messenger' | 'instagram' | 'whatsapp'
export type MetaStatusValue = 'active' | 'reauth_required' | 'disconnected'
export type MetaSubscriptionState = 'unknown' | 'subscribed' | 'partial' | 'failed' | 'unsubscribed'
export type MetaRegistrationState = 'not_applicable' | 'pending' | 'registered' | 'failed' | 'expired'
export type CAPIMode = 'off' | 'meta_sources' | 'all_orders'

/** What the console needs to run the consent step. */
export interface MetaStart {
  kind: MetaKind
  mode: MetaMode
  state: string
  expires_at: Timestamp
  /** simulator: the TEST consent page */
  consent_url?: string
  /** live: FB.init / FB.login parameters */
  app_id?: string
  config_id?: string
  graph_version?: string
  login_options?: Record<string, unknown>
}

export interface MetaLogin {
  id: ID
  kind: MetaKind
  external_id: string
  name: string
  business_id?: string
  mode: MetaMode
  token_type: string
  /** "••••abcd" — the token itself is never returned */
  token_hint: string
  scopes: string[]
  /** absent = never expires */
  expires_at?: Timestamp
  status: MetaStatusValue
  last_checked_at?: Timestamp
  last_error?: string
  created_at: Timestamp
}

export interface MetaAsset {
  id: ID
  login_id: ID
  /** closer's channel account (inbox) */
  channel_account_id?: ID
  channel: MetaChannel
  /** page id / Instagram account id / WhatsApp phone number id */
  account_id: string
  /** the page of an Instagram account; the WhatsApp Business account of a number */
  parent_id?: string
  name: string
  /** username, display_phone_number, verified_name, quality_rating, dataset_id … */
  info?: Record<string, string>
  status: MetaStatusValue
  token_hint: string
  token_expires_at?: Timestamp
  token_valid: boolean
  token_checked_at?: Timestamp
  subscribed_fields: string[]
  subscription_state: MetaSubscriptionState
  registration_state: MetaRegistrationState
  /** WhatsApp: register within 14 days of the signup */
  register_by?: Timestamp
  last_error?: string
  reauth_required: boolean
}

export interface MetaCAPIStatus {
  enabled: boolean
  mode: CAPIMode
  sent_24h: number
  failed_24h: number
  pending: number
}

export interface MetaConnectStatus {
  mode: MetaMode
  /** flag closer.meta_connect */
  enabled: boolean
  /** live: owletly's Meta app is configured */
  app_ready: boolean
  /**
   * Where owletly's Meta app comes from: the server environment (OWLETLY_META_*, D-1676; the one source of the app's
   * id and secret), or closer's own settings (the public app id alone, a development fallback that is never ready
   * without the environment). Absent when none is configured.
   */
  app_source?: 'platform_env' | 'closer_settings'
  graph_version: string
  logins: MetaLogin[]
  assets: MetaAsset[]
  capi: MetaCAPIStatus
  warnings?: string[]
}

export interface MetaFacebookComplete {
  state: string
  code: string
  /** narrow to these granted pages (empty = all granted) */
  page_ids?: string[]
  instagram_ids?: string[]
}

export interface MetaWhatsAppComplete {
  state: string
  code: string
  waba_id: string
  phone_number_id: string
  business_id?: string
  /** 6-digit two-step verification PIN (empty: owletly chooses one and keeps it sealed) */
  pin?: string
}

export interface MetaDisconnect {
  asset_id?: ID
  login_id?: ID
  all?: boolean
  reason?: string
}

export interface MetaSimulatedInbound {
  asset_id: ID
  text: string
  kind?: 'message' | 'comment'
  sender_id?: string
  sender_name?: string
  /** a click-to-message ad referral */
  ad_id?: string
}

export interface MetaSimulatedResult {
  status: string
  stored: number
  duplicates: number
  ignored: number
  conversation_id?: ID
  provider_message_id: string
}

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
