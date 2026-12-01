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
