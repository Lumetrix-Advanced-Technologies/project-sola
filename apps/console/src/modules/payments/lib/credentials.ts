import type { PaymentSettings, PaymentSettingsPatch } from '@owletly/sdk/modules/payments'
import { formatDateTime } from '@owletly/ui'

export interface BkashDraft {
  app_key: string
  app_secret: string
  username: string
  password: string
  mode: 'test' | 'live'
}

type Stored = PaymentSettings['credentials']['bkash']

/**
 * The settings patch for the credentials form, or null when nothing changed. Only boxes the merchant typed in are
 * sent (trimmed); empty boxes keep the stored secret (the server keeps a value it is not sent).
 */
export function bkashPatch(draft: BkashDraft, stored: Stored): PaymentSettingsPatch | null {
  const bkash: NonNullable<NonNullable<PaymentSettingsPatch['credentials']>['bkash']> = {}
  for (const k of ['app_key', 'app_secret', 'username', 'password'] as const) {
    const v = draft[k].trim()
    if (v) bkash[k] = v
  }
  if (draft.mode !== stored.mode) bkash.mode = draft.mode
  return Object.keys(bkash).length ? { credentials: { bkash } } : null
}

export interface CredentialRow {
  key: 'app_key' | 'app_secret' | 'username' | 'password'
  label: string
  /** Masked value from the server ("••••••••1234"), or null when not set. */
  masked: string | null
}

/** The four credentials with their masked state, for the provider card. */
export function credentialRows(stored: Stored | undefined): CredentialRow[] {
  const rows: [CredentialRow['key'], string][] = [
    ['app_key', 'App key'],
    ['app_secret', 'App secret'],
    ['username', 'Username'],
    ['password', 'Password'],
  ]
  return rows.map(([key, label]) => ({ key, label, masked: stored?.[key] ? stored[key] : null }))
}

// ── Nagad (first-class next to bKash since 2026-12-02) ──────────────────────────────────────────

export type WalletProvider = 'bkash' | 'nagad'

export interface CredentialField {
  key: string
  label: string
  /** Typed into a password box; the server only ever answers with a mask. */
  secret: boolean
  /** Long PEM-like keys get a textarea. */
  multiline?: boolean
  help?: string
}

/** The credentials each wallet's merchant portal issues, in the order the portal shows them. */
export const WALLET_FIELDS: Record<WalletProvider, CredentialField[]> = {
  bkash: [
    { key: 'app_key', label: 'App key', secret: false },
    { key: 'app_secret', label: 'App secret', secret: true },
    { key: 'username', label: 'Username', secret: false },
    { key: 'password', label: 'Password', secret: true },
  ],
  nagad: [
    { key: 'merchant_id', label: 'Merchant ID', secret: false },
    { key: 'merchant_number', label: 'Merchant number', secret: false, help: 'The Nagad account number payments settle to.' },
    { key: 'merchant_private_key', label: 'Merchant private key', secret: true, multiline: true, help: 'The private key you generated for Nagad (PEM).' },
    { key: 'pg_public_key', label: 'Nagad public key', secret: false, multiline: true, help: 'The payment gateway public key Nagad gave you (PEM).' },
  ],
}

type StoredWallet = { mode: 'test' | 'live'; complete: boolean } & Record<string, unknown>

/** The stored (masked) credentials of a wallet, if the server sent them. */
export function storedWallet(settings: PaymentSettings | undefined, provider: WalletProvider): StoredWallet | undefined {
  return settings?.credentials[provider] as StoredWallet | undefined
}

/** Masked rows for any wallet's card. */
export function walletRows(provider: WalletProvider, stored: StoredWallet | undefined): Array<{ key: string; label: string; masked: string | null }> {
  return WALLET_FIELDS[provider].map((f) => {
    const v = stored?.[f.key]
    return { key: f.key, label: f.label, masked: typeof v === 'string' && v ? v : null }
  })
}

/** The patch for a wallet's credentials form (only typed boxes are sent, trimmed), or null when nothing changed. */
export function walletPatch(provider: WalletProvider, draft: Record<string, string>, mode: 'test' | 'live', stored: StoredWallet | undefined): PaymentSettingsPatch | null {
  const out: Record<string, string> = {}
  for (const f of WALLET_FIELDS[provider]) {
    const v = (draft[f.key] ?? '').trim()
    if (v) out[f.key] = v
  }
  const body: Record<string, unknown> = { ...out }
  if (mode !== (stored?.mode ?? 'test')) body.mode = mode
  return Object.keys(body).length ? ({ credentials: { [provider]: body } } as PaymentSettingsPatch) : null
}

// ── bKash API and Instant Payment Notification (BUG-0501, from 2026-12-18) ─────────────────────────

/** AWS SNS topic ARNs, as the server accepts them (credentials.bkash.ipn_topic_arn). */
export const SNS_TOPIC_RE = /^arn:aws(-cn)?:sns:[a-z0-9-]+:[0-9]{12}:[A-Za-z0-9_-]{1,256}$/

/** What the card says about the bKash API in use (an operator setting the merchant cannot change). */
export function bkashAPIText(stored: PaymentSettings['credentials']['bkash'] | undefined): { label: string; note: string | null } {
  const v = stored?.api_version ?? 'v1.2.0-beta'
  if (v === 'v2') {
    return {
      label: 'bKash API v2',
      note: stored?.api_validated ? null : 'Preview: Owletly has not yet run API v2 against bKash’s sandbox. Test payments before you take real ones.',
    }
  }
  return { label: 'bKash API v1.2.0-beta', note: null }
}

/**
 * Adds the IPN topic to a bKash credentials patch when it changed: trimmed, and null (IPN off) when the box was
 * emptied. An unchanged topic is sent too while a subscription confirmation for it waits to be confirmed (held, or
 * failed): saving is what confirms it. Returns the patch unchanged otherwise (null stays null when nothing else changed
 * either).
 */
export function withIPNTopic(patch: PaymentSettingsPatch | null, topic: string, stored: PaymentSettings['credentials']['bkash'] | undefined): PaymentSettingsPatch | null {
  const next = topic.trim()
  const sub = stored?.ipn_subscription
  const waiting = !!next && sub?.topic_arn === next && (sub.status === 'held' || sub.status === 'failed')
  if (next === (stored?.ipn_topic_arn ?? '') && !waiting) return patch
  const bkash = { ...(patch?.credentials?.bkash ?? {}), ipn_topic_arn: next || null }
  return { ...(patch ?? {}), credentials: { ...(patch?.credentials ?? {}), bkash } }
}

/**
 * What the dialog says about the IPN subscription (review of BUG-0501): null when there is nothing to say (IPN off, or
 * simulator mode). `warn` asks the merchant to act: save the topic, check it, or ask bKash to send the confirmation again.
 */
export function ipnStatusText(stored: PaymentSettings['credentials']['bkash'] | undefined): { tone: 'ok' | 'info' | 'warn'; text: string } | null {
  const sub = stored?.ipn_subscription
  const when = (v: string | undefined) => (v ? formatDateTime(v, 'datetime') : '')
  switch (sub?.status) {
    case 'held':
      return sub.topic_arn && sub.topic_arn === stored?.ipn_topic_arn
        ? { tone: 'warn', text: `bKash’s IPN subscription confirmation for this topic is waiting: save to confirm it (before ${when(sub.expires_at)}).` }
        : {
            tone: 'warn',
            text: `bKash’s IPN subscription confirmation arrived on ${when(sub.received_at)} for topic ${sub.topic_arn ?? ''}. Enter the topic bKash gave you and save before ${when(sub.expires_at)} to confirm it; only use this one if it is the same.`,
          }
    case 'other_topic':
      return {
        tone: 'warn',
        text: `The IPN subscription confirmation that arrived is for another topic (${sub.topic_arn ?? ''}). Check the topic bKash gave you.`,
      }
    case 'awaiting_confirmation':
      return {
        tone: 'info',
        text: 'Waiting for bKash’s IPN subscription confirmation. If bKash has already set IPN up for this listener URL, ask bKash’s support to send the confirmation again.',
      }
    case 'confirmed':
      return { tone: 'ok', text: `IPN subscription confirmed on ${when(sub.confirmed_at)}.` }
    case 'failed':
      return {
        tone: 'warn',
        text: `Confirming the IPN subscription failed${sub.error ? ` (${sub.error})` : ''}. Save again to retry, or ask bKash’s support to send the confirmation again.`,
      }
    case 'expired':
      return {
        tone: 'warn',
        text: 'bKash’s IPN subscription confirmation is more than two days old and can no longer be confirmed. Ask bKash’s support to send it again.',
      }
  }
  return null
}

/** A problem with the typed IPN topic, or null (empty is fine: IPN off). */
export function ipnTopicError(topic: string): string | null {
  const t = topic.trim()
  return !t || SNS_TOPIC_RE.test(t) ? null : 'An AWS SNS topic ARN, like arn:aws:sns:ap-southeast-1:123456789012:bpt_01…'
}

// ── SSLCommerz (the Bangladesh card contingency, D-585 / D-586, from 2026-12-03) ──────────────────

/** The SSLCommerz store's channels on its page: `auto` = cards only while bKash or Nagad direct still works. */
export type SSLCommerzChannels = 'auto' | 'cards' | 'all'

export const SSLCOMMERZ_FIELDS: CredentialField[] = [
  { key: 'store_id', label: 'Store ID', secret: false, help: 'From the e-mail SSLCommerz sends when your store is approved.' },
  { key: 'store_passwd', label: 'Store password', secret: true, help: 'The API password of the store (not your panel login).' },
]

export const CHANNEL_TEXT: Record<SSLCommerzChannels, { label: string; help: string }> = {
  auto: {
    label: 'Automatic',
    help: 'Cards only while Owletly’s own bKash or Nagad checkout works; every channel of your store (cards and the wallets SSLCommerz carries) once both are off.',
  },
  cards: { label: 'Cards only', help: 'Visa and Mastercard. Shoppers who want a wallet choose bKash or Nagad at checkout.' },
  all: { label: 'Everything your store takes', help: 'Cards and every wallet or bank channel SSLCommerz carries for your store.' },
}

export type StoredSSLCommerz = NonNullable<PaymentSettings['credentials']['sslcommerz']>

/** The SSLCommerz store's masked settings, if the server sent them (Bangladesh only). */
export function storedSSLCommerz(settings: PaymentSettings | undefined): StoredSSLCommerz | undefined {
  return settings?.credentials.sslcommerz
}

/** Masked rows for the SSLCommerz card (store password comes back masked; the store id is not a secret). */
export function sslcommerzRows(stored: StoredSSLCommerz | undefined): Array<{ key: string; label: string; masked: string | null }> {
  return SSLCOMMERZ_FIELDS.map((f) => {
    const v = stored?.[f.key as 'store_id' | 'store_passwd']
    return { key: f.key, label: f.label, masked: typeof v === 'string' && v ? v : null }
  })
}

/**
 * The patch for the SSLCommerz form: only typed boxes (trimmed), plus mode and channels when they changed; null when
 * nothing changed. The base URL is operator-only and never sent from here.
 */
export function sslcommerzPatch(
  draft: { store_id: string; store_passwd: string },
  mode: 'test' | 'live',
  channels: SSLCommerzChannels,
  stored: StoredSSLCommerz | undefined,
): PaymentSettingsPatch | null {
  const body: NonNullable<NonNullable<PaymentSettingsPatch['credentials']>['sslcommerz']> = {}
  const id = draft.store_id.trim()
  const pw = draft.store_passwd.trim()
  if (id) body.store_id = id
  if (pw) body.store_passwd = pw
  if (mode !== (stored?.mode ?? 'test')) body.mode = mode
  if (channels !== (stored?.channels ?? 'auto')) body.channels = channels
  return Object.keys(body).length ? { credentials: { sslcommerz: body } } : null
}
