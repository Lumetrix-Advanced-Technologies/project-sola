import type { BillingOverview, EventRecord, IntegrationsView, MaskedSecret, OpsPaymentProvider, TenantBilling } from '@owletly/sdk/modules/ops'
import type { Tone } from '@owletly/ui'

/**
 * Platform billing (ADR-0021 Flow A: a workspace pays owletly) and payment providers (Flow B: shoppers pay the
 * workspace) as the control plane shows them. Pure helpers: the pages wire them to ops.* calls.
 */

// ── subscription ─────────────────────────────────────────────────────────────────────────────

export const SUBSCRIPTION_STATUS: Record<string, { label: string; tone: Tone; meaning: string }> = {
  trialing: { label: 'Trial', tone: 'info', meaning: 'In the free trial.' },
  active: { label: 'Active', tone: 'ok', meaning: 'Paid up.' },
  past_due: { label: 'Past due', tone: 'degraded', meaning: 'An invoice is overdue; reminders are going out.' },
  grace: { label: 'Grace', tone: 'degraded', meaning: 'The last reminder went out; the workspace is suspended when grace ends.' },
  suspended: { label: 'Suspended', tone: 'down', meaning: 'Dunning ran out; the workspace answers 403 tenant_suspended.' },
  cancelled: { label: 'Cancelled', tone: 'neutral', meaning: 'Ended; the workspace is on the free plan.' },
  none: { label: 'No subscription', tone: 'neutral', meaning: 'Internal or comped workspace, or billing has not started it yet.' },
}

export function subscriptionStatus(status: string): { label: string; tone: Tone; meaning: string } {
  return SUBSCRIPTION_STATUS[status] ?? { label: status, tone: 'neutral', meaning: '' }
}

/** `bkash` in Bangladesh, `stripe` elsewhere (country pack); also Nagad and SSLCommerz (the Bangladesh card contingency). Plain names only: no provider logos in ops. */
export function railLabel(rail: string): string {
  if (rail === 'bkash') return 'bKash'
  if (rail === 'nagad') return 'Nagad'
  if (rail === 'stripe') return 'Stripe'
  if (rail === 'sslcommerz') return 'SSLCommerz'
  return rail || 'None'
}

export function collectionLabel(c: string): string {
  if (c === 'owletly_managed') return 'Owletly invoices with a pay link, Owletly runs reminders'
  if (c === 'provider_managed') return 'Stripe Billing renews and retries'
  return c || '—'
}

/** True while billing is chasing an unpaid invoice (dunning or suspended for non-payment). */
export function isUnpaid(status: string): boolean {
  return status === 'past_due' || status === 'grace' || status === 'suspended'
}

/**
 * A subscription's contribution to MRR, the way ops' overview counts it: its price per month while it is paid up
 * or in dunning (trials, cancelled and suspended workspaces add nothing; yearly prices / 12, rounded down).
 */
export function monthlyRevenueMinor(sub: Pick<TenantBilling['subscription'], 'status' | 'amount' | 'interval' | 'currency'>): { minor: number; currency: string } {
  const currency = (sub.amount.currency || sub.currency || '').toUpperCase()
  if (sub.status !== 'active' && sub.status !== 'past_due' && sub.status !== 'grace') return { minor: 0, currency }
  const minor = sub.interval === 'year' ? Math.trunc(sub.amount.minor / 12) : sub.amount.minor
  return { minor, currency }
}

// ── overview tiles ───────────────────────────────────────────────────────────────────────────

export interface BillingTiles {
  active: number
  trialing: number
  /** past_due + grace: being chased */
  pastDue: number
  grace: number
  suspended: number
  /** currency → minor per month, largest first */
  mrr: Array<[string, number]>
  complete: boolean
  scanned?: number
}

export function billingTiles(b: BillingOverview): BillingTiles {
  const n = (k: string) => b.subscriptions[k] ?? 0
  return {
    active: n('active'),
    trialing: n('trialing'),
    pastDue: n('past_due') + n('grace'),
    grace: n('grace'),
    suspended: n('suspended'),
    mrr: Object.entries(b.mrr_minor)
      .filter(([, v]) => v > 0)
      .sort((a, b2) => b2[1] - a[1]),
    complete: b.complete,
    scanned: b.tenants_scanned,
  }
}

// ── invoices from billing's events ───────────────────────────────────────────────────────────

/**
 * An invoice as the control plane can see it: served by billing in the tenant billing read (`invoices`, BUG-0453), or,
 * when billing cannot list them, folded from billing.invoice.{issued,paid,voided} events (about 7 days).
 */
export interface InvoiceRow {
  id: string
  number: string
  kind: string
  plan: string
  rail: string
  status: string
  currency: string
  amount_minor: number
  period_start?: string
  period_end?: string
  due_at?: string
  paid_at?: string
  reason?: string
  /** When the last event about it happened. */
  updated_at: string
}

interface InvoiceEventData {
  invoice_id?: string
  number?: string
  kind?: string
  plan?: string
  rail?: string
  status?: string
  currency?: string
  amount_minor?: number
  period_start?: string
  period_end?: string
  due_at?: string
  paid_at?: string
  reason?: string
}

const STATUS_OF_EVENT: Record<string, string> = {
  'billing.invoice.issued': 'open',
  'billing.invoice.paid': 'paid',
  'billing.invoice.voided': 'void',
}

/**
 * Fold billing's invoice events into one row per invoice (the latest event wins; events may arrive in any order).
 * Newest invoice first. Events of other types are ignored.
 */
export function foldInvoiceEvents(events: readonly EventRecord[]): InvoiceRow[] {
  const byId = new Map<string, InvoiceRow>()
  const sorted = [...events].filter((e) => e.type in STATUS_OF_EVENT).sort((a, b) => a.occurred_at.localeCompare(b.occurred_at))
  for (const e of sorted) {
    const d = (e.data ?? {}) as InvoiceEventData
    const id = d.invoice_id ?? e.subject
    if (!id) continue
    const prev = byId.get(id)
    byId.set(id, {
      id,
      number: d.number ?? prev?.number ?? '',
      kind: d.kind ?? prev?.kind ?? '',
      plan: d.plan ?? prev?.plan ?? '',
      rail: d.rail ?? prev?.rail ?? '',
      status: d.status || STATUS_OF_EVENT[e.type] || prev?.status || '',
      currency: d.currency ?? prev?.currency ?? '',
      amount_minor: d.amount_minor ?? prev?.amount_minor ?? 0,
      period_start: d.period_start ?? prev?.period_start,
      period_end: d.period_end ?? prev?.period_end,
      due_at: d.due_at ?? prev?.due_at,
      paid_at: d.paid_at ?? prev?.paid_at,
      reason: d.reason ?? prev?.reason,
      updated_at: e.occurred_at,
    })
  }
  return [...byId.values()].sort((a, b) => (b.period_start ?? b.updated_at).localeCompare(a.period_start ?? a.updated_at) || b.number.localeCompare(a.number))
}

export const INVOICE_STATUS: Record<string, { label: string; tone: Tone }> = {
  open: { label: 'Open', tone: 'degraded' },
  paid: { label: 'Paid', tone: 'ok' },
  void: { label: 'Void', tone: 'neutral' },
  draft: { label: 'Draft', tone: 'neutral' },
  uncollectible: { label: 'Uncollectible', tone: 'down' },
}

// ── plans catalog (billing settings) ─────────────────────────────────────────────────────────

export interface CatalogPlan {
  code: string
  name: string
  prices: Record<string, { amount_minor: number; interval?: string; placeholder?: boolean }>
}

/** The `plans` setting, tolerating a missing or malformed catalog (ops must still render). */
export function catalogPlans(effective: Record<string, unknown> | null | undefined): CatalogPlan[] {
  const raw = effective?.plans
  if (!Array.isArray(raw)) return []
  return raw.flatMap((p): CatalogPlan[] => {
    if (!p || typeof p !== 'object') return []
    const o = p as Record<string, unknown>
    if (typeof o.code !== 'string') return []
    const prices = o.prices && typeof o.prices === 'object' ? (o.prices as CatalogPlan['prices']) : {}
    return [{ code: o.code, name: typeof o.name === 'string' ? o.name : o.code, prices }]
  })
}

// ── payment providers ────────────────────────────────────────────────────────────────────────

const REASON: Record<string, string> = {
  not_in_country_pack: 'Not offered in this country',
  disabled_for_tenant: 'Turned off for this tenant',
  provider_killed: 'Kill switch engaged',
  credentials_missing: 'Credentials missing',
  onboarding_incomplete: 'Onboarding not finished',
  live_mode_gated: 'Live mode gated',
  platform_not_configured: 'Platform account not configured',
  disconnected: 'Disconnected',
  not_ready: 'Not ready',
  unavailable: 'Status unavailable',
  // 2026-12-03: the Bangladesh card contingency is off for the workspace (SSLCommerz); a connected Stripe account that
  // is not the merchant's own full account (D-587)
  contingency_off: 'Contingency dormant',
  reconnect_required: 'Reconnect required',
  // 2026-12-18 (BUG-0481): the pack offers it, an operator's provider override withholds it for this tenant
  operator_override: 'Withheld by an operator override',
}

export function providerReasonLabel(reason: string | undefined): string {
  if (!reason) return ''
  return REASON[reason] ?? reason.replace(/_/g, ' ')
}

/** One provider's state in a word and a tone: Ready (mode), or why it cannot take a payment. */
export function providerState(p: Pick<OpsPaymentProvider, 'available' | 'enabled' | 'ready' | 'reason' | 'mode'>): { label: string; tone: Tone } {
  if (p.available && p.enabled && p.ready) return { label: `Ready, ${p.mode}`, tone: p.mode === 'live' ? 'ok' : 'info' }
  if (!p.available) return { label: providerReasonLabel(p.reason || 'not_in_country_pack'), tone: 'neutral' }
  if (!p.enabled) return { label: providerReasonLabel(p.reason || 'disabled_for_tenant'), tone: 'neutral' }
  return { label: providerReasonLabel(p.reason || 'not_ready'), tone: 'degraded' }
}

/**
 * A cell of the all-tenants integrations matrix: "ready (simulator)" or a reason code, as GET /ops/v1/integrations
 * returns it per tenant.
 */
export function paymentCell(v: string | undefined): { label: string; tone: Tone } | null {
  if (!v) return null
  const m = /^ready \((.+)\)$/.exec(v)
  if (m) return { label: `Ready, ${m[1]}`, tone: m[1] === 'live' ? 'ok' : 'info' }
  return { label: providerReasonLabel(v), tone: v === 'not_in_country_pack' || v === 'disabled_for_tenant' ? 'neutral' : 'degraded' }
}

/** Provider names in words ("bKash and SSLCommerz"), or `none` for an empty list. */
export function providerList(names: readonly string[] | undefined, none: string): string {
  const labels = (names ?? []).map(railLabel)
  if (!labels.length) return none
  return labels.length === 1 ? labels[0]! : `${labels.slice(0, -1).join(', ')} and ${labels.at(-1)}`
}

/**
 * The providers an operator override keeps (BUG-0481): the chosen ones in the pack's order, and only ones the pack
 * allows now (an override narrows the country pack, never adds to it; the server refuses anything else too).
 */
export function overrideProviders(allowed: readonly string[], chosen: ReadonlySet<string>): string[] {
  return allowed.filter((p) => chosen.has(p))
}

/** What the override would withhold from the pack's providers (shown before the operator confirms). */
export function overrideWithheld(allowed: readonly string[], chosen: ReadonlySet<string>): string[] {
  return allowed.filter((p) => !chosen.has(p))
}

/**
 * The merchant's own credentials for a provider (Flow B), as masked presence. Read from the payments module's
 * entry of the integrations view: billing holds the TEAM's platform credentials for the same provider names
 * (Flow A), and those must not be shown as the tenant's. Duplicate paths are folded.
 */
export function merchantCredentials(view: Pick<IntegrationsView, 'modules'> | undefined, provider: string): MaskedSecret[] {
  const mod = view?.modules.find((m) => m.module_id === 'payments')
  const seen = new Map<string, MaskedSecret>()
  for (const p of mod?.providers ?? []) {
    if (p.kind !== 'payment' || p.name !== provider) continue
    for (const c of p.credentials) {
      const prev = seen.get(c.path)
      if (!prev || (!prev.configured && c.configured)) seen.set(c.path, c)
    }
  }
  return [...seen.values()].sort((a, b) => a.path.localeCompare(b.path))
}
