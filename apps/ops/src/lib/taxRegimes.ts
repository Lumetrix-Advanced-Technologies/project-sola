import { holderOf } from './revenue'
import type { BillingRail } from '@owletly/sdk/modules/billing'
import { RAIL_ACCOUNTS, type RevenueHolder, type SettingsView, type SettlementAccount, type TaxSummaryRow } from '@owletly/sdk/modules/ops'

/**
 * Tax per market as the control plane shows it (founders' request 2026-12-02: country-locked tax). A workspace's
 * regime is chosen by its country only; operators edit rates through the books global setting
 * `tax_rate_overrides`, whose schema lists each country's own codes (the lock). Nothing here is tax advice:
 * every figure carries its source and whether an adviser verified it.
 */

export const COUNTRY_NAME: Record<string, string> = { BD: 'Bangladesh', AU: 'Australia' }
export const countryName = (cc: string) => COUNTRY_NAME[cc] ?? cc

export type Confidence = 'high' | 'medium' | 'low'

export interface RateOverride {
  rate_bps?: number
  effective_from?: string
  source_url?: string
  source_ref?: string
  verified_at?: string
  confidence?: Confidence
  verified_by_adviser?: boolean
  note?: string
}

export interface RegimeRateRow {
  code: string
  name: string
  treatment: string
  scope?: string
  /** The built-in research rate (null when unknown). */
  builtinBps: number | null
  /** What applies now (override from its effective date on, else built-in). */
  rateBps: number | null
  overridden: boolean
  effectiveFrom?: string
  sourceUrl?: string
  sourceRef?: string
  verifiedAt?: string
  confidence?: string
  verifiedByAdviser: boolean
  note?: string
  /** Where the provenance comes from: an operator override, or only the setting schema (built-in research). */
  provenance: 'override' | 'schema'
}

export interface RegimeView {
  country: string
  /** BD_VAT, AU_GST … */
  code: string
  taxName?: string
  status?: string
  version?: string
  rates: RegimeRateRow[]
  /** settings = derived from the override schema (the effective registry is not exposed to ops yet). */
  source: 'settings'
  invoiceTitle?: string
  invoiceForm?: string
  requiredFields?: string[]
  warnings: string[]
  sourceUrl?: string
  verifiedAt?: string
  confidence?: string
  verifiedByAdviser: boolean
}

/** "GST 10% (taxable, built-in 10%). Research, …" → name, treatment, built-in rate in basis points. */
export function parseCodeDescription(desc: string | undefined): { name: string; treatment: string; builtinBps: number | null } {
  const d = (desc ?? '').trim()
  const m = /^(.*) \(([a-z_]+), built-in ([0-9]+(?:\.[0-9]+)?) ?%\)/.exec(d)
  if (!m) return { name: d.split('. ')[0] ?? d, treatment: '', builtinBps: null }
  return { name: m[1] ?? '', treatment: m[2] ?? '', builtinBps: Math.round(Number(m[3]) * 100) }
}

/** "BD_VAT rate overrides (country-locked: only BD codes)" → "BD_VAT". */
export function regimeCodeFromDescription(desc: string | undefined, country: string): string {
  const first = (desc ?? '').trim().split(/\s+/)[0] ?? ''
  return /^[A-Z]{2}_[A-Z]+$/.test(first) ? first : `${country}_TAX`
}

type SchemaNode = { description?: string; properties?: Record<string, SchemaNode> }

/** Today in UTC as YYYY-MM-DD (override effective dates are calendar dates). */
const today = () => new Date().toISOString().slice(0, 10)

/**
 * Regimes from the books settings (the setting schema is generated from the registry, so its countries and codes
 * ARE the country lock) plus the operator overrides in force. Built-in provenance is not in the schema: those rows
 * say so and point at the research document.
 */
export function regimesFromSettings(view: Pick<SettingsView, 'schema' | 'effective'> | undefined, now: string = today()): RegimeView[] {
  const root = (view?.schema as SchemaNode | undefined)?.properties?.tax_rate_overrides
  const countries = root?.properties ?? {}
  const overrides = ((view?.effective?.tax_rate_overrides ?? {}) as Record<string, Record<string, RateOverride>>) || {}
  return Object.keys(countries)
    .sort(countryOrder)
    .map((cc) => {
      const node = countries[cc] ?? {}
      const codes = node.properties ?? {}
      const rates = Object.keys(codes)
        .map((code): RegimeRateRow => {
          const parsed = parseCodeDescription(codes[code]?.description)
          const o = overrides[cc]?.[code]
          const active = o?.rate_bps !== undefined && (!o.effective_from || o.effective_from <= now)
          return {
            code,
            name: parsed.name,
            treatment: parsed.treatment,
            builtinBps: parsed.builtinBps,
            rateBps: active ? (o?.rate_bps ?? null) : parsed.builtinBps,
            overridden: Boolean(o && Object.keys(o).length),
            effectiveFrom: o?.effective_from,
            sourceUrl: o?.source_url,
            sourceRef: o?.source_ref,
            verifiedAt: o?.verified_at,
            confidence: o?.confidence,
            verifiedByAdviser: Boolean(o?.verified_by_adviser),
            note: o?.note,
            provenance: o && Object.keys(o).length ? 'override' : 'schema',
          }
        })
        .sort(rateOrder)
      return { country: cc, code: regimeCodeFromDescription(node.description, cc), rates, source: 'settings' as const, warnings: [], verifiedByAdviser: false }
    })
}

/** Bangladesh first (Bangladesh-first product), then alphabetical. */
function countryOrder(a: string, b: string): number {
  if (a === b) return 0
  if (a === 'BD') return -1
  if (b === 'BD') return 1
  return a.localeCompare(b)
}

/** Sales codes before purchase codes (…P), then by rate descending, then code. */
function rateOrder(a: RegimeRateRow, b: RegimeRateRow): number {
  const pa = isPurchaseCode(a) ? 1 : 0
  const pb = isPurchaseCode(b) ? 1 : 0
  if (pa !== pb) return pa - pb
  return (b.builtinBps ?? 0) - (a.builtinBps ?? 0) || a.code.localeCompare(b.code)
}

function isPurchaseCode(r: RegimeRateRow): boolean {
  if (r.scope) return r.scope === 'purchase'
  return /P$/.test(r.code) || /_P$/.test(r.code) || r.treatment === 'non_creditable' || /_CAP$/.test(r.code) || /purchase/i.test(r.name)
}

/** 1500 → "15%", 750 → "7.5%", null → "—". */
export function bpsLabel(bps: number | null | undefined): string {
  if (bps === null || bps === undefined || Number.isNaN(bps)) return '—'
  const v = bps / 100
  return `${Number.isInteger(v) ? v : v.toFixed(2).replace(/0+$/, '').replace(/\.$/, '')}%`
}

export const TREATMENT_LABEL: Record<string, string> = {
  taxable: 'Taxable',
  zero_rated: 'Zero-rated',
  exempt: 'Exempt',
  gst_free: 'GST-free',
  non_creditable: 'Not creditable',
  reverse_charge: 'Reverse charge',
}

export const CONFIDENCE_LABEL: Record<string, { label: string; tone: 'ok' | 'degraded' | 'down' | 'neutral' }> = {
  high: { label: 'High', tone: 'ok' },
  medium: { label: 'Medium', tone: 'degraded' },
  low: { label: 'Low', tone: 'down' },
}

// ── owletly's own invoice rails (billing settings issuer_bd / issuer_intl) ──────────────────────

export interface IssuerTax {
  /** The rail's invoice profile: `bkash` (Bangladesh rail: bKash and Nagad, BD VAT) or `stripe` (international rail, AU GST). */
  rail: BillingRail
  /** The holder: Lumetrix issues every rail (ADR-0028). */
  holder: RevenueHolder
  /** The settlement accounts that settle the rail (Bangladesh rail: bKash and Nagad; international rail: Stripe). */
  accounts: SettlementAccount[]
  name: string
  country: string
  registrationId: string
  taxRegistered: boolean
  accountLabel?: string
  /** billing tax.rules.<country> */
  rule?: {
    domestic_code?: string
    foreign_code?: string
    foreign_fallback_code?: string
    withholding_at_source?: boolean
    decision_required?: boolean
    verified_by_adviser?: boolean
    note?: string
  }
}

type Issuer = { name?: string; country?: string; registration_id?: string; tax_id?: string; tax_registered?: boolean; account_label?: string }

export function issuersFromBilling(effective: Record<string, unknown> | undefined): IssuerTax[] {
  if (!effective) return []
  const rules = ((effective.tax as { rules?: Record<string, IssuerTax['rule']> } | undefined)?.rules ?? {}) as Record<string, IssuerTax['rule']>
  const one = (rail: BillingRail, key: string): IssuerTax | null => {
    const i = effective[key] as Issuer | undefined
    if (!i) return null
    const country = (i.country ?? '').toUpperCase()
    return {
      rail,
      holder: 'lumetrix',
      accounts: RAIL_ACCOUNTS[rail],
      name: i.name ?? '',
      country,
      registrationId: i.registration_id || i.tax_id || '',
      taxRegistered: Boolean(i.tax_registered),
      accountLabel: i.account_label,
      rule: rules[country],
    }
  }
  return [one('bkash', 'issuer_bd'), one('stripe', 'issuer_intl')].filter((x): x is IssuerTax => x !== null)
}

// ── tax collected per country and period (GET /ops/v1/billing/tax-summary) ───────────────────

export interface TaxPeriodRow {
  country: string
  regime: string
  taxName: string
  currency: string
  period: string
  invoices: number
  taxable_minor: number
  tax_minor: number
  tax_paid_minor: number
  vat_withheld_minor: number
  certificates_pending: number
  credit_notes: number
  credit_note_tax_minor: number
  /** Voids of invoices counted in an earlier month (a decreasing adjustment; BUG-0990). */
  voids: number
  voided_tax_minor: number
  net_tax_minor: number
  holders: string[]
  codes: string[]
  /** True only when every row behind it was verified by an adviser. */
  verified: boolean
}

/**
 * Rolls the summary up to country × regime × currency × period (codes and holders listed, never netted across
 * countries or currencies). Newest period first, Bangladesh first within a period.
 */
export function taxByCountryPeriod(rows: readonly TaxSummaryRow[]): TaxPeriodRow[] {
  const m = new Map<string, TaxPeriodRow>()
  for (const r of rows) {
    const k = [r.country, r.regime, r.currency, r.period].join('|')
    const x =
      m.get(k) ??
      ({
        country: r.country,
        regime: r.regime,
        taxName: r.tax_name,
        currency: r.currency,
        period: r.period,
        invoices: 0,
        taxable_minor: 0,
        tax_minor: 0,
        tax_paid_minor: 0,
        vat_withheld_minor: 0,
        certificates_pending: 0,
        credit_notes: 0,
        credit_note_tax_minor: 0,
        voids: 0,
        voided_tax_minor: 0,
        net_tax_minor: 0,
        holders: [],
        codes: [],
        verified: true,
      } satisfies TaxPeriodRow)
    x.invoices += r.invoices
    x.taxable_minor += r.taxable_minor
    x.tax_minor += r.tax_minor
    x.tax_paid_minor += r.tax_paid_minor
    x.vat_withheld_minor += r.vat_withheld_minor
    x.certificates_pending += r.certificates_pending
    x.credit_notes += r.credit_notes
    x.credit_note_tax_minor += r.credit_note_tax_minor
    // older servers send no voids (they left a later-voided invoice out of its month instead)
    x.voids += r.voids ?? 0
    x.voided_tax_minor += r.voided_tax_minor ?? 0
    x.net_tax_minor += r.net_tax_minor
    // holder entity ids since 2026-12-02 (older servers sent the account id: read as its holder)
    const holder = holderOf(r.holder)
    if (!x.holders.includes(holder)) x.holders.push(holder)
    const code = `${r.code} ${bpsLabel(r.rate_bps)}`
    if (!x.codes.includes(code)) x.codes.push(code)
    x.verified = x.verified && r.verified_by_adviser
    if (!x.taxName && r.tax_name) x.taxName = r.tax_name
    m.set(k, x)
  }
  return [...m.values()].sort((a, b) => b.period.localeCompare(a.period) || countryOrder(a.country, b.country) || a.currency.localeCompare(b.currency))
}

/** Per country and currency over the whole period. */
export function taxTotals(rows: readonly TaxPeriodRow[]): Array<{ country: string; currency: string; taxName: string; tax_minor: number; net_tax_minor: number; vat_withheld_minor: number; certificates_pending: number }> {
  const m = new Map<string, { country: string; currency: string; taxName: string; tax_minor: number; net_tax_minor: number; vat_withheld_minor: number; certificates_pending: number }>()
  for (const r of rows) {
    const k = `${r.country}|${r.currency}`
    const x = m.get(k) ?? { country: r.country, currency: r.currency, taxName: r.taxName, tax_minor: 0, net_tax_minor: 0, vat_withheld_minor: 0, certificates_pending: 0 }
    x.tax_minor += r.tax_minor
    x.net_tax_minor += r.net_tax_minor
    x.vat_withheld_minor += r.vat_withheld_minor
    x.certificates_pending += r.certificates_pending
    m.set(k, x)
  }
  return [...m.values()].sort((a, b) => countryOrder(a.country, b.country) || a.currency.localeCompare(b.currency))
}

/** The schema of the books setting narrowed to `tax_rate_overrides` (the generic settings form edits only it). */
export function overridesSchema(view: Pick<SettingsView, 'schema'> | undefined): Record<string, unknown> | null {
  const node = (view?.schema as { properties?: Record<string, unknown> } | undefined)?.properties?.tax_rate_overrides
  if (!node) return null
  return { type: 'object', additionalProperties: false, properties: { tax_rate_overrides: node } }
}
