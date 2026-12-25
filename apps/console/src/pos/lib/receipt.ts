/**
 * The till's receipt (track B4; pos.md §3, D-1680, D-1689, D-1081). One model for a receipt printed from the server's
 * (GET /v1/pos/sales/{id}/receipt) and one composed on the till for a sale not synced yet (offline: a provisional
 * number until the server gives the real one). It carries the fields of a Mushak-6.3 VAT invoice whenever the branch has
 * a BIN — the seller's name, address and BIN, the number and time, each item with its quantity, price, VAT rate and
 * VAT, the VAT split and the total — and "Owletly" only as the register's optional footer.
 */
import type { PosMethod, Receipt, ReceiptSeller, Register } from '@owletly/sdk/modules/pos'
import type { Branch } from '@owletly/sdk/modules/stock'
import type { Pricing } from './pricing'

export interface ReceiptLine {
  name: string
  sku: string
  qty: string
  unitPriceMinor: number
  discountMinor: number
  /** What the customer pays for the line (VAT included when prices include it). */
  amountMinor: number
  taxRateBp: number
  taxMinor: number
}

export interface LocalReceipt {
  /**
   * true: composed on the till before the server answered; `number` is then the provisional one
   * (`<code>-P<device>-00001`), which the sale keeps (provisional_number) and its real receipt prints too.
   */
  provisional: boolean
  number: string
  /** On the server's receipt of a sale first printed offline: the provisional number it replaces. */
  replaces?: string
  soldAt: string
  header: string
  footer: string
  seller: { name: string; branch: string; address: string[]; bin: string; tradeLicence: string; phone: string }
  register: string
  cashier: string
  customer: string
  currency: string
  vatInclusive: boolean
  lines: ReceiptLine[]
  itemsTotalMinor: number
  discountMinor: number
  taxMinor: number
  totalMinor: number
  taxes: { rateBp: number; baseMinor: number; taxMinor: number }[]
  payments: { method: PosMethod; amountMinor: number; reference: string }[]
  tenderedMinor: number
  changeMinor: number
  /** A VAT invoice (Mushak-6.3): the branch has a BIN. */
  mushak: boolean
  widthMm: 58 | 80
  owletlyFooter: boolean
}

/** The address of a branch as receipt lines. */
export function addressLines(a: { line1?: string; area?: string; upazila?: string; district?: string; post_code?: string } | undefined): string[] {
  if (!a) return []
  const second = [a.area, a.upazila, [a.district, a.post_code].filter(Boolean).join(' ')].filter(Boolean).join(', ')
  return [a.line1 ?? '', second].filter(Boolean)
}

/** The receipt of a synced sale, from the server's. */
export function receiptFromServer(r: Receipt, reg: Pick<Register, 'receipt_width_mm' | 'receipt_owletly_footer'>, vatInclusive: boolean): LocalReceipt {
  const lines = r.lines.map((l) => ({
    name: l.name,
    sku: l.sku,
    qty: l.qty,
    unitPriceMinor: l.unit_price_minor,
    discountMinor: l.discount_minor,
    amountMinor: vatInclusive ? l.line_total_minor + l.tax_minor : l.line_total_minor,
    taxRateBp: l.tax_rate_bp,
    taxMinor: l.tax_minor,
  }))
  return {
    provisional: false,
    number: r.number,
    replaces: r.provisional_number || undefined,
    soldAt: r.sold_at,
    header: r.header,
    footer: r.footer,
    seller: { name: r.seller.name, branch: r.seller.branch, address: addressLines(r.seller.address), bin: r.seller.bin, tradeLicence: r.seller.trade_licence,
      phone: r.seller.phone },
    register: r.register,
    cashier: r.cashier,
    customer: r.customer,
    currency: r.currency,
    vatInclusive,
    lines,
    itemsTotalMinor: lines.reduce((n, l) => n + l.amountMinor, 0), // before the order discount, as the till showed it
    discountMinor: r.discount_minor,
    taxMinor: r.tax_minor,
    totalMinor: r.total_minor,
    taxes: r.taxes.map((t) => ({ rateBp: t.rate_bp, baseMinor: t.base.minor, taxMinor: t.amount.minor })),
    payments: r.payments.map((p) => ({ method: p.method, amountMinor: p.amount_minor, reference: p.reference })),
    tenderedMinor: r.tendered_minor,
    changeMinor: r.change_minor,
    mushak: r.mushak_6_3,
    widthMm: reg.receipt_width_mm === 58 ? 58 : 80,
    owletlyFooter: reg.receipt_owletly_footer,
  }
}

/**
 * The seller block the till prints from its copy of the branch, as the sale sends it (`seller`, B9): the server keeps it
 * with the sale, so a reprint shows what the customer was given even when the branch changed before the sale synced.
 */
export function printedSeller(branch: Pick<Branch, 'name' | 'address' | 'bin' | 'trade_licence' | 'phone'> | undefined, sellerName: string): ReceiptSeller {
  return {
    name: sellerName,
    branch: branch?.name ?? '',
    address: { ...(branch?.address ?? {}) },
    bin: branch?.bin ?? '',
    trade_licence: branch?.trade_licence ?? '',
    phone: branch?.phone ?? '',
  }
}

export interface CartLineInfo {
  productId: string
  name: string
  sku: string
}

/** The receipt of a sale rung up on the till, before (or without) the server's answer. */
export function receiptFromCart(opts: {
  number: string
  soldAt: string
  register: Pick<Register, 'name' | 'receipt_header' | 'receipt_footer' | 'receipt_width_mm' | 'receipt_owletly_footer'>
  branch: Pick<Branch, 'name' | 'address' | 'bin' | 'trade_licence' | 'phone'> | undefined
  sellerName: string
  cashier: string
  customer: string
  currency: string
  vatInclusive: boolean
  pricing: Pricing
  info: readonly CartLineInfo[]
  payments: { method: PosMethod; amount_minor: number; reference?: string }[]
  applied: number[]
  tenderedMinor: number
  changeMinor: number
}): LocalReceipt {
  const p = opts.pricing
  const bin = opts.branch?.bin ?? ''
  return {
    provisional: true,
    number: opts.number,
    soldAt: opts.soldAt,
    header: opts.register.receipt_header,
    footer: opts.register.receipt_footer,
    seller: { name: opts.sellerName, branch: opts.branch?.name ?? '', address: addressLines(opts.branch?.address), bin, tradeLicence: opts.branch?.trade_licence ?? '',
      phone: opts.branch?.phone ?? '' },
    register: opts.register.name,
    cashier: opts.cashier,
    customer: opts.customer,
    currency: opts.currency,
    vatInclusive: opts.vatInclusive,
    lines: p.lines.map((l, i) => ({
      name: opts.info[i]?.name ?? '',
      sku: opts.info[i]?.sku ?? '',
      qty: l.qty,
      unitPriceMinor: l.unitPriceMinor,
      discountMinor: l.discountMinor,
      amountMinor: l.amountMinor,
      taxRateBp: l.taxRateBp,
      taxMinor: l.taxMinor,
    })),
    itemsTotalMinor: p.itemsTotalMinor,
    discountMinor: p.discountMinor,
    taxMinor: p.taxMinor,
    totalMinor: p.totalMinor,
    taxes: bin ? p.taxes : [],
    payments: opts.payments.map((x, i) => ({ method: x.method, amountMinor: opts.applied[i] ?? x.amount_minor, reference: x.reference ?? '' })).filter((x) => x.amountMinor > 0),
    tenderedMinor: opts.tenderedMinor,
    changeMinor: opts.changeMinor,
    mushak: bin !== '',
    widthMm: opts.register.receipt_width_mm === 58 ? 58 : 80,
    owletlyFooter: opts.register.receipt_owletly_footer,
  }
}
