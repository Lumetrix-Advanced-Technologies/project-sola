import type { Tax, TaxRegime, TaxRegimeRate, TaxRegistrationStatus, TaxScope, WorkspaceTaxView } from '@owletly/sdk/modules/books'

/**
 * Country-locked tax as the merchant sees it (books §3.9): the workspace's country picks its regime (Bangladesh
 * VAT, Australian GST, none elsewhere); the books can only hold that regime's codes. Pure helpers for the Taxes
 * page and the invoice's tax document. Nothing here is tax advice.
 */

export const COUNTRY_NAME: Record<string, string> = { BD: 'Bangladesh', AU: 'Australia', IN: 'India', PK: 'Pakistan', LK: 'Sri Lanka', NP: 'Nepal', US: 'the United States', GB: 'the United Kingdom' }

export function countryName(cc: string | undefined): string {
  if (!cc) return 'your country'
  return COUNTRY_NAME[cc] ?? cc
}

/** "Bangladesh VAT", "Australian GST", "No tax regime". */
export function regimeTitle(view: Pick<WorkspaceTaxView, 'configured' | 'country'> & { regime: Pick<TaxRegime, 'tax_name'> }): string {
  if (!view.configured) return 'No tax regime'
  const adj: Record<string, string> = { BD: 'Bangladesh', AU: 'Australian' }
  return `${adj[view.country] ?? countryName(view.country)} ${view.regime.tax_name || 'tax'}`
}

/** Short names for the declared registration statuses (the regime carries the full meaning). */
export const REGISTRATION_LABEL: Record<TaxRegistrationStatus, string> = {
  below_enlistment: 'Below the enlistment threshold',
  enlisted_turnover_tax: 'Enlisted for turnover tax',
  registered_vat: 'VAT registered',
  registered_startup_exempt: 'Registered startup (VAT-exempt)',
  not_registered: 'Not registered for GST',
  registered_gst: 'Registered for GST',
}

export function registrationLabel(code: string): string {
  if (!code) return 'Not declared'
  return REGISTRATION_LABEL[code as TaxRegistrationStatus] ?? code.replace(/_/g, ' ')
}

/** The statuses a workspace may declare: only its own regime's (another country's status is refused). */
export function registrationOptions(regime: Pick<TaxRegime, 'registration'> | undefined): Array<{ value: string; label: string; meaning: string }> {
  const statuses = regime?.registration?.statuses ?? []
  return statuses.map((s) => ({ value: s.code, label: registrationLabel(s.code), meaning: s.meaning }))
}

export const TREATMENT_LABEL: Record<string, string> = {
  taxable: 'Taxable',
  zero_rated: 'Zero-rated',
  exempt: 'Exempt',
  gst_free: 'GST-free',
  non_creditable: 'Not creditable',
  reverse_charge: 'Reverse charge',
}

export type CodeRow = WorkspaceTaxView['codes'][number]

/** A code's state against the regime: in it at its rate, drifted (operator changed the regime's rate), or outside it. */
export function codeState(c: Pick<CodeRow, 'in_regime' | 'rate_bps' | 'regime_rate_bps' | 'locked'>): 'ok' | 'drift' | 'outside' | 'locked' {
  if (c.locked) return 'locked'
  if (!c.in_regime) return 'outside'
  if (c.regime_rate_bps !== null && c.regime_rate_bps !== c.rate_bps) return 'drift'
  return 'ok'
}

/** Codes of a scope, highest rate first (archived ones only when asked). */
export function codesOf<T extends Pick<Tax, 'scope' | 'rate_bps' | 'code' | 'archived_at'>>(codes: readonly T[], scope: TaxScope, showArchived: boolean): T[] {
  return codes.filter((t) => t.scope === scope && (showArchived || !t.archived_at)).sort((a, b) => b.rate_bps - a.rate_bps || a.code.localeCompare(b.code))
}

/** The regime's codes the books do not hold yet: the only ones a merchant can add. */
export function addableRates(regime: Pick<TaxRegime, 'rates'> | undefined, existing: readonly Pick<Tax, 'code'>[]): TaxRegimeRate[] {
  const have = new Set(existing.map((t) => t.code.toUpperCase()))
  return (regime?.rates ?? []).filter((r) => !have.has(r.code.toUpperCase())).sort((a, b) => (a.scope === b.scope ? b.rate_bps - a.rate_bps : a.scope === 'sales' ? -1 : 1))
}

/** "Return label" per regime: Mushak-9.1 notes in Bangladesh, BAS labels in Australia. */
export function returnLabel(country: string, code: string): string {
  if (!code) return '—'
  if (country === 'BD') {
    const m = /note-(\d+)/i.exec(code)
    return m ? `Note ${m[1]}` : code
  }
  return code
}

export function returnLabelTitle(country: string): string {
  if (country === 'BD') return 'Mushak-9.1'
  if (country === 'AU') return 'BAS label'
  return 'Return label'
}

/** 1500 → "15%", 750 → "7.5%". */
export function rateLabel(bps: number | null | undefined): string {
  if (bps === null || bps === undefined) return '—'
  const v = bps / 100
  return `${Number.isInteger(v) ? v : v.toFixed(2).replace(/0+$/, '').replace(/\.$/, '')}%`
}

/** The tax name a document uses ("VAT", "GST"), from its regime or country. */
export function taxNameFor(regimeOrCountry: string | undefined, fallback = 'VAT'): string {
  const v = (regimeOrCountry ?? '').toUpperCase()
  if (v === 'AU' || v === 'AU_GST') return 'GST'
  if (v === 'BD' || v === 'BD_VAT') return 'VAT'
  if (v === 'UNCONFIGURED') return 'Tax'
  return fallback
}

export const CONFIDENCE_LABEL: Record<string, string> = { high: 'High confidence', medium: 'Medium confidence', low: 'Low confidence' }
