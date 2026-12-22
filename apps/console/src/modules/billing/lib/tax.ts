import type { Invoice, InvoiceLine, InvoiceTax, TaxParty } from '@owletly/sdk/modules/billing'

/**
 * Tax on Owletly's own invoices (billing 0.2, country-locked per rail): Bangladeshi VAT tax invoices (Mushak-6.3) on the
 * Bangladesh rail, Australian GST tax invoices on the Stripe rail, every one issued by Lumetrix (ADR-0028: the seller line
 * carries its legal name, address, email and ABN, and a Bangladesh invoice may carry the collection agent's legal line).
 * Pure helpers for the invoice document and list. Not tax advice: the snapshot says whether an adviser verified it.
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
  /** The issuing entity's registration under the regime's label ("BIN 000…", "ABN 51 …") or null when none is recorded. */
  issuerId: { label: string; value: string } | null
  /** The seller's ABN when it is not already the registration above (a Bangladesh invoice: BIN first, ABN as a second line); null otherwise. */
  issuerAbn: string | null
  /** The seller's registered company name (ADR-0028: Lumetrix) when the snapshot carries one that differs from the public line; null otherwise. */
  issuerLegalName: string | null
  /** The seller's billing contact, when recorded. */
  issuerEmail: string | null
  /** The Bangladesh collection agent's legal line (ADR-0028), on Bangladesh invoices only and only once recorded; null otherwise. */
  collectionAgent: CollectionAgentLine | null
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
  const issuerAbn = t?.issuer?.abn && !(issuerIdLabel === 'ABN' && issuerIdValue === t.issuer.abn) ? t.issuer.abn : null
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
    issuerAbn,
    issuerLegalName: legalNameOf(t?.issuer, inv.legal_issuer.name),
    issuerEmail: t?.issuer?.email?.trim() || null,
    collectionAgent: collectionAgentLine(t?.collection_agent),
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

/** The collection agent's legal line as printed (ADR-0028), with its address when recorded. */
export interface CollectionAgentLine {
  /** "Collected on behalf of the seller by Test Collections Ltd, BIN 123456789". */
  text: string
  address?: string
}

/**
 * The seller's registered name behind the public line, or null when the snapshot has none (invoices issued before
 * 2026-12-22) or when it is the public line itself (nothing to add under "Billed by …").
 */
export function legalNameOf(seller: TaxParty | undefined, publicName: string): string | null {
  const legal = seller?.legal_name?.trim()
  return legal && legal !== publicName.trim() ? legal : null
}

/**
 * The Bangladesh collection agent's legal line (ADR-0028: "Collected on behalf of the seller by <legal name>, BIN <bin>"):
 * null when the snapshot carries no agent, which is every international invoice and every Bangladesh invoice issued
 * before the operators recorded one.
 */
export function collectionAgentLine(agent: TaxParty | undefined): CollectionAgentLine | null {
  const name = agent?.name?.trim()
  if (!name) return null
  const id = agent?.id?.trim()
  const text = `Collected on behalf of the seller by ${name}${id ? `, ${agent?.id_label?.trim() || 'BIN'} ${id}` : ''}`
  const address = agent?.address?.trim()
  return address ? { text, address } : { text }
}

/**
 * A credit note's seller as one line ("Lumetrix Pty Ltd, BIN 000123456-0101", plus the agent line when carried): the same
 * seller as its invoice (ADR-0028); empty for credit notes recorded before 2026-12-22, which have no seller line.
 */
export function creditNoteSeller(tax: { issuer?: TaxParty; collection_agent?: TaxParty }): string[] {
  const seller = tax.issuer
  if (!seller?.name?.trim()) return []
  const id = seller.id?.trim()
  const lines = [`Issued by ${seller.legal_name?.trim() || seller.name.trim()}${id ? `, ${seller.id_label?.trim() || 'Tax ID'} ${id}` : ''}`]
  const agent = collectionAgentLine(tax.collection_agent)
  if (agent) lines.push(agent.text)
  return lines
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
