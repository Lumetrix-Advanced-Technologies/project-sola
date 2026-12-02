import type { PaymentSettings, PaymentSettingsPatch } from '@sola/sdk/modules/payments'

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
