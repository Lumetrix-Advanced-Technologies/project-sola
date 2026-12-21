/**
 * Action tokens in ops (ADR-0027 §9 and §11, founders D-1124): one workspace's ledger, grants and adjustments, the
 * grants waiting for a second operator, and the token part of Owletly's own revenue report (deferred revenue, usage,
 * breakage, promotional tokens). Every lever is one of billing's manifest actions (POST
 * /ops/v1/modules/billing/actions/{key}): validated, confirmed and audited by the platform.
 *
 * Tokens are a prepayment for Owletly's own services only: never money, never a refund or a payment to anyone (D-587).
 * A grant carries no value and is never invoiced; a paid pack is corrected by refunding its invoice, not by adjusting.
 */
import { conversationLabel, type TokenBalance, type TokenBucket, type TokenLedgerRow } from '@owletly/sdk/modules/billing'

export const TOKEN_ACTION = {
  statement: 'billing.token_statement',
  grant: 'billing.grant_tokens',
  approve: 'billing.approve_token_grant',
  listGrants: 'billing.list_token_grants',
  adjust: 'billing.adjust_tokens',
  setTiers: 'billing.set_tiers',
} as const

export const GRANT_KINDS = ['goodwill', 'compensation', 'alpha', 'pilot', 'correction'] as const
export type GrantKind = (typeof GRANT_KINDS)[number]

export const GRANT_KIND_LABEL: Record<GrantKind, string> = {
  goodwill: 'Goodwill',
  compensation: 'Compensation for a fault',
  alpha: 'Alpha testing',
  pilot: 'Pilot',
  correction: 'Correction',
}

/** The default second-approver threshold (pricing.ops.grant.second_approver_above_tokens). */
export const SECOND_APPROVER_ABOVE = 50_000

/** A tier the workspace holds (billing TierHeld). */
export interface TierHeldRow {
  product: string
  product_name?: string
  tier: string
  tier_name?: string
  kind: string
  quantity: number
  source: string
  tokens_per_period: number
}

/** billing.token_statement: the balance and ledger rows, with the tiers and buckets. */
export interface TokenStatementResult {
  statement: { from: string; to: string; balance: TokenBalance; rows: TokenLedgerRow[] }
  tiers: TierHeldRow[]
  buckets: (TokenBucket & { created_by?: string; holder?: string; account?: string })[]
}

/** A grant above the threshold, waiting for (or decided by) a second operator. */
export interface GrantRequest {
  id: string
  tenant_id: string
  tokens: number
  kind: string
  reason: string
  expires_at?: string
  status: 'pending' | 'approved' | 'rejected'
  requested_by: string
  requested_at: string
  decided_by?: string
  decided_at?: string
  note?: string
  bucket_id?: string
}

/** billing.grant_tokens / billing.approve_token_grant. */
export interface GrantResult {
  status: 'granted' | 'pending_approval' | 'rejected'
  bucket?: TokenBucket
  request?: GrantRequest
}

/** The token part of a revenue report (contracts.TokenRevenue), minor units net of tax. */
export interface TokenRevenueRow {
  holder: string
  account: string
  currency: string
  deferred_in_minor: number
  usage_revenue_minor: number
  breakage_minor: number
  refunded_minor: number
  liability_minor: number
  tokens_sold: number
  tokens_used: number
  tokens_expired: number
}

export interface TokenRevenue {
  rows: TokenRevenueRow[]
  promotional: { source: string; grant_kind?: string; buckets: number; tokens: number }[]
  notes: string[]
}

/** The report's token part, or null when the server predates it. */
export function tokenRevenueOf(report: unknown): TokenRevenue | null {
  const t = (report as { tokens?: unknown } | null)?.tokens as Partial<TokenRevenue> | undefined
  if (!t || typeof t !== 'object') return null
  return { rows: Array.isArray(t.rows) ? t.rows : [], promotional: Array.isArray(t.promotional) ? t.promotional : [], notes: Array.isArray(t.notes) ? t.notes : [] }
}

/** Sums of the token rows per currency (the liability is per currency; currencies are never added together). */
export function tokenTotals(rows: readonly TokenRevenueRow[]): (Omit<TokenRevenueRow, 'holder' | 'account'> & { accounts: number })[] {
  const by = new Map<string, Omit<TokenRevenueRow, 'holder' | 'account'> & { accounts: number }>()
  for (const r of rows) {
    const t = by.get(r.currency) ?? {
      currency: r.currency,
      deferred_in_minor: 0,
      usage_revenue_minor: 0,
      breakage_minor: 0,
      refunded_minor: 0,
      liability_minor: 0,
      tokens_sold: 0,
      tokens_used: 0,
      tokens_expired: 0,
      accounts: 0,
    }
    t.deferred_in_minor += r.deferred_in_minor
    t.usage_revenue_minor += r.usage_revenue_minor
    t.breakage_minor += r.breakage_minor
    t.refunded_minor += r.refunded_minor
    t.liability_minor += r.liability_minor
    t.tokens_sold += r.tokens_sold
    t.tokens_used += r.tokens_used
    t.tokens_expired += r.tokens_expired
    t.accounts += 1
    by.set(r.currency, t)
  }
  return [...by.values()].sort((a, b) => a.currency.localeCompare(b.currency))
}

export const SOURCE_LABEL: Record<string, string> = {
  free_start: 'Free start',
  grant: 'Ops grant',
  plan: 'Plan',
  pack: 'Pack',
}

export const LEDGER_LABEL: Record<string, string> = {
  grant: 'Added',
  consume: 'Used',
  reserve: 'Held',
  settle: 'Settled',
  release: 'Released',
  expire: 'Expired',
  adjust: 'Adjusted',
  refund: 'Refunded',
  debt: 'Overdraft repaid',
  would_refuse: 'Would refuse (shadow)',
}

/**
 * What a customer conversation's ledger row says about its conversation (founders, 2026-12-12): the type it is billed as
 * ("Auto-reply" or "AI chat", the labels the seller sees) and whether the row charged only an upgrade's difference
 * (3 + 12 = 15, never 18). Null for every other row.
 */
export function conversationOf(r: Pick<TokenLedgerRow, 'billed' | 'upgrade' | 'action' | 'reason'>): { label: string; upgrade: boolean } | null {
  const label = conversationLabel(r.billed)
  const upgrade = r.upgrade === true || (r.action === 'ai_chat' && r.reason === 'upgrade from auto_reply')
  if (!label && !upgrade) return null
  return { label: label ?? 'AI chat', upgrade }
}

/** "Ops grant · alpha", "Plan · keeper", "Pack · pack_10k", "Free start · keeper". */
export function bucketLabel(b: Pick<TokenBucket, 'source' | 'grant_kind' | 'tier' | 'pack' | 'product'>): string {
  const what = b.source === 'grant' ? b.grant_kind : b.source === 'plan' ? b.tier : b.source === 'pack' ? b.pack : b.product
  return `${SOURCE_LABEL[b.source] ?? b.source}${what ? ` · ${what}` : ''}`
}

/**
 * Whether a bucket can be adjusted (billing.adjust_tokens): an open bucket without value. A paid pack is corrected by
 * refunding its invoice; a closed one cannot change.
 */
export function adjustable(b: Pick<TokenBucket, 'state' | 'value_minor'>): boolean {
  return b.state === 'open' && !(b.value_minor > 0)
}

export interface GrantDraft {
  tokens: string
  kind: GrantKind | ''
  reason: string
  /** YYYY-MM-DD, optional (default: grant_expiry_days). */
  expires: string
}

/** The grant input, or the first problem with the draft. `today` is YYYY-MM-DD. */
export function grantInput(d: GrantDraft, today: string): { input: { tokens: number; kind: GrantKind; reason: string; expires_at?: string } } | { error: string } {
  const tokens = Number(d.tokens.replace(/[,\s]/g, ''))
  if (!Number.isSafeInteger(tokens) || tokens < 1) return { error: 'Tokens: a whole number of at least 1.' }
  if (tokens > 10_000_000) return { error: 'Tokens: at most 10,000,000 in one grant.' }
  if (!d.kind) return { error: 'Choose why the tokens are granted.' }
  if (d.reason.trim().length < 3) return { error: 'Give a reason: it is recorded with the grant and in the audit log.' }
  if (d.expires) {
    if (!/^\d{4}-\d{2}-\d{2}$/.test(d.expires) || Number.isNaN(Date.parse(`${d.expires}T00:00:00Z`))) return { error: 'The expiry date is YYYY-MM-DD.' }
    if (d.expires <= today) return { error: 'The expiry date is in the future.' }
  }
  return {
    input: { tokens, kind: d.kind, reason: d.reason.trim(), ...(d.expires ? { expires_at: `${d.expires}T23:59:59Z` } : {}) },
  }
}

/** The adjustment input (a signed whole number, never taking the bucket below zero), or the first problem. */
export function adjustInput(tokensText: string, reason: string, left: number): { input: { tokens: number; reason: string } } | { error: string } {
  const t = tokensText.replace(/[,\s]/g, '')
  if (!/^[+-]?\d+$/.test(t)) return { error: 'Tokens: a whole number, negative to remove (e.g. -500).' }
  const tokens = Number(t)
  if (tokens === 0) return { error: 'A correction changes the balance: not zero.' }
  if (left + tokens < 0) return { error: `A correction never takes a bucket below zero (it has ${left.toLocaleString('en-IN')} left).` }
  if (reason.trim().length < 3) return { error: 'Give a reason: it is recorded in the ledger and the audit log.' }
  return { input: { tokens, reason: reason.trim() } }
}
