import type { Invoice, InvoiceLine, InvoiceTax } from '@owletly/sdk/modules/billing'

/**
 * Tax on owletly's own invoices (billing 0.2, country-locked to the issuing entity): the Bangladeshi rail issues Bangladeshi VAT
 * tax invoices (Mushak-6.3) on the bKash rail, Lumetrix Australian GST tax invoices on the Stripe rail. Pure helpers
 * for the invoice document and list. Not tax advice: the snapshot says whether an adviser verified it.
 */

/** 1500 → "15%", 750 → "7.5%". */
export function pct(bps: number | undefined | null): string {
  if (bps === undefined || bps === null) return ''
  const v = bps / 100
  return `${Number.isInteger(v) ? v : v.toFixed(2).replace(/0+$/, '').replace(/\.$/, '')}%`
}

export interface InvoiceTaxView {
  /** "Tax Invoice" (BD), "Tax invoice" (AU), "Invoice". */
  title: string
  titleLocal?: string
  form?: string
  /** "VAT", "GST" or "" (no tax). */
  taxName: string
  /** "VAT 15%", "GST-free export 0%", "" for legacy / untaxed. */
  rateText: string
  code?: string
  net: number
  tax: number
  total: number
  /** What the payer pays through the rail (total − VAT withheld at source). */
  due: number
  withheld: number
  refunded: number
  legacy: boolean
  inclusive: boolean
  /** The issuing entity's registration ("BIN 000…", "ABN 51 …") or null when none is recorded. */
  issuerId: { label: string; value: string } | null
  buyer: { name: string; address?: string; idLabel?: string; id?: string; missing: string[]; required: boolean } | null
  verified: boolean
  notes: string[]
}

/** Everything the invoice document prints about tax, with safe fallbacks for pre-0.2 invoices. */
export function invoiceTax(inv: Invoice): InvoiceTaxView {
  const t: InvoiceTax | undefined = inv.tax
  const legacy = !t || inv.tax_status === 'legacy' || t.status === 'legacy'
  const tax = inv.tax_minor ?? 0
  const net = inv.net_minor ?? inv.amount_minor - tax
  const withheld = inv.vds_withheld_minor ?? 0
  const issuerIdValue = t?.issuer?.id || inv.legal_issuer.registration_id || inv.legal_issuer.tax_id || ''
  const issuerIdLabel = t?.issuer?.id_label || (inv.legal_issuer.country === 'BD' ? 'BIN' : inv.legal_issuer.country === 'AU' ? 'ABN' : 'Tax ID')
  const taxName = legacy ? '' : t?.tax_name || (t?.regime === 'BD_VAT' ? 'VAT' : t?.regime === 'AU_GST' ? 'GST' : '')
  const notes: string[] = []
  if (legacy) notes.push('Issued before Owletly computed tax on its invoices: no tax is shown on it.')
  if (t?.footer) notes.push(t.footer)
  if (t?.rule_reason) notes.push(t.rule_reason)
  return {
    title: legacy ? 'Invoice' : t?.title || 'Invoice',
    titleLocal: legacy ? undefined : t?.title_local,
    form: legacy ? undefined : t?.form,
    taxName,
    rateText: legacy || !t ? '' : `${t.code_name || [taxName, pct(t.rate_bps)].filter(Boolean).join(' ')}`,
    code: legacy ? undefined : t?.code,
    net,
    tax,
    total: inv.amount_minor,
    due: inv.amount_due_minor ?? inv.amount_minor - withheld,
    withheld,
    refunded: inv.refunded_minor ?? 0,
    legacy,
    inclusive: Boolean(t?.inclusive),
    issuerId: issuerIdValue ? { label: issuerIdLabel, value: issuerIdValue } : null,
    buyer: t?.buyer
      ? {
          name: t.buyer.name,
          address: t.buyer.address,
          idLabel: t.buyer.id_label,
          id: t.buyer.id,
          missing: t.buyer_details_missing ?? [],
          required: t.buyer_details_required,
        }
      : null,
    verified: Boolean(t?.verified_by_adviser),
    notes,
  }
}

/** A line's net / tax / gross, falling back to the gross amount for pre-0.2 lines. */
export function lineTax(l: InvoiceLine): { net: number; tax: number; gross: number; rate: string } {
  const gross = l.gross_minor ?? l.amount_minor
  const tax = l.tax_minor ?? 0
  return { net: l.net_minor ?? gross - tax, tax, gross, rate: l.tax_rate_bps !== undefined && l.tax_code ? pct(l.tax_rate_bps) : '' }
}

/** "legal_name" → "legal name": the buyer details a tax invoice still lacks, in words. */
export function missingText(fields: readonly string[]): string {
  const words: Record<string, string> = { legal_name: 'legal name', address: 'address', tax_id: 'tax ID (BIN / ABN)' }
  return fields.map((f) => words[f] ?? f.replace(/_/g, ' ')).join(', ')
}
