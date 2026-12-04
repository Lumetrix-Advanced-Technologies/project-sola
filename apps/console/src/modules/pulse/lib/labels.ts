import type { AlertKind, CogsSource, FunnelStep, ProfitTiles, ShippingSource, Tiles } from '@owletly/sdk/modules/pulse'
import { formatMoney, formatMoneyCompact } from '@owletly/ui'

/** Basis points → "30.2%" (10000 = 100 %). */
export function bpPct(bp: number | null | undefined, digits = 1): string {
  if (bp === null || bp === undefined || !Number.isFinite(bp)) return '—'
  const v = (bp / 100).toFixed(digits).replace(/\.0+$/, '')
  // a tiny negative share rounds to "-0": show it as 0
  return `${/^-0(\.0+)?$/.test(v) ? '0' : v}%`
}

/** ROAS as "৳5.50 back per ৳1": shown as "5.5×". 0 means nothing was spent. */
export function ratio(x: number | null | undefined, digits = 1): string {
  if (x === null || x === undefined || !Number.isFinite(x)) return '—'
  return `${x.toFixed(digits).replace(/\.0+$/, '')}×`
}

export function count(n: number | null | undefined): string {
  if (n === null || n === undefined) return '—'
  return n.toLocaleString('en-IN')
}

export function money(minor: number, currency = 'BDT'): string {
  return formatMoney(minor, { currency, fraction: 'auto' })
}

export function moneyCompact(minor: number, currency = 'BDT'): string {
  return formatMoneyCompact(minor, { currency })
}

/** Fractional change for a StatTile delta, or undefined when there is no base to compare with. */
export function change(current: number, previous: number): number | undefined {
  if (!Number.isFinite(current) || !Number.isFinite(previous) || previous === 0) return undefined
  return (current - previous) / Math.abs(previous)
}

const CHANNEL: Record<string, string> = {
  messenger: 'Messenger',
  instagram: 'Instagram',
  whatsapp: 'WhatsApp',
  web: 'Web checkout',
  live_stream: 'Live stream',
  live: 'Live stream',
  manual: 'Manual entry',
  pos: 'Shop counter',
  phone: 'Phone',
  organic: 'Organic',
}

export function channelLabel(c: string | null | undefined): string {
  if (!c) return 'Unknown'
  return CHANNEL[c] ?? c.replace(/_/g, ' ').replace(/^./, (s) => s.toUpperCase())
}

export const COGS_SOURCE: Record<CogsSource, { label: string; detail: string; estimate: boolean }> = {
  stock: { label: 'From stock moves', detail: 'Cost of the units Stock shipped for this order.', estimate: false },
  order_lines: { label: 'From the order', detail: 'Unit costs saved on the order lines when it was placed.', estimate: false },
  catalog: { label: 'From the catalogue', detail: 'Today’s catalogue unit cost × quantity. Stock has not reported the shipment.', estimate: true },
  none: { label: 'Not known yet', detail: 'No cost reached pulse for these goods yet.', estimate: true },
}

export const SHIPPING_SOURCE: Record<ShippingSource, { label: string; detail: string; estimate: boolean }> = {
  settled: { label: 'Courier invoice', detail: 'The courier settled this parcel; the fee is final.', estimate: false },
  delivered: { label: 'Courier report', detail: 'Reported by the courier at delivery or return.', estimate: false },
  booked: { label: 'Booking quote', detail: 'The fee quoted when the parcel was booked.', estimate: true },
  estimate: { label: 'Zone estimate', detail: 'The courier has not reported a fee yet; pulse uses your inside / outside Dhaka setting.', estimate: true },
  none: { label: 'No parcel', detail: 'Nothing was dispatched.', estimate: false },
}

export const ALERT_KIND: Record<AlertKind, { title: string; action: string }> = {
  roas_below_threshold: { title: 'ROAS below your threshold', action: 'Check the campaign before it spends more.' },
  spend_spike: { title: 'Ad spend spiked', action: 'Yesterday’s spend jumped against the week before.' },
  negative_profit: { title: 'A day lost money', action: 'Spend and courier costs were higher than delivered revenue.' },
}

export const ATTRIBUTION_MODEL: Record<string, string> = {
  ref_code: 'Ad reference on the order',
  last_touch: 'Last ad the customer tapped',
  first_touch: 'First ad the customer tapped',
}

/** One step of the profit bridge: where delivered revenue went on its way to net realised profit. */
export interface BridgeStep {
  key: string
  label: string
  /** What the line is, for people who ask. */
  hint: string
  /** Positive adds, negative takes away; `total` rows are absolute levels. */
  amount: number
  total?: boolean
}

/**
 * Revenue → net realised profit for a range (kb pulse §3.1). The steps always add up to the reported net profit:
 * a rounding or model difference becomes an explicit "Other" line instead of a silent gap.
 */
export function buildBridge(totals: Pick<Tiles, 'ad_spend_minor'>, p: ProfitTiles): BridgeStep[] {
  const steps: BridgeStep[] = [
    { key: 'revenue', label: 'Delivered revenue', hint: 'What customers paid for delivered parcels, VAT taken out. Placed orders do not count until they arrive.', amount: p.net_revenue_minor, total: true },
    { key: 'cogs', label: 'Cost of goods', hint: 'What the delivered goods cost you.', amount: -p.cogs_minor },
    { key: 'ads', label: 'Ad spend', hint: 'Everything Meta billed in the range, whether or not it brought an order.', amount: -totals.ad_spend_minor },
    { key: 'shipping', label: 'Courier fees', hint: 'Forward courier fee of every parcel sent out: delivered, refused or still on the way.', amount: -p.shipping_minor },
    { key: 'rto', label: 'Return courier (RTO)', hint: 'The fee to bring refused and returned parcels back.', amount: -p.rto_cost_minor },
    { key: 'fees', label: 'COD and wallet fees', hint: 'Courier cash-collection fee and bKash / Nagad fees on prepaid money.', amount: -p.fees_minor },
    { key: 'packaging', label: 'Packaging', hint: 'Your packaging cost per parcel sent out.', amount: -p.packaging_minor },
  ]
  const sum = steps.reduce((n, s) => n + s.amount, 0)
  const gap = p.net_profit_minor - sum
  if (gap !== 0) steps.push({ key: 'other', label: 'Other', hint: 'Adjustments pulse could not place on one line (rounding, currency conversion).', amount: gap })
  steps.push({ key: 'net', label: 'Net realised profit', hint: 'What you kept after everything above.', amount: p.net_profit_minor, total: true })
  return steps
}

/** The step with the most people lost, measured against the one before it. */
export function biggestDrop(steps: FunnelStep[]): { from: FunnelStep; to: FunnelStep; lost: number } | null {
  let best: { from: FunnelStep; to: FunnelStep; lost: number } | null = null
  for (let i = 1; i < steps.length; i++) {
    const from = steps[i - 1]!
    const to = steps[i]!
    const lost = from.count - to.count
    if (lost > 0 && (!best || lost > best.lost)) best = { from, to, lost }
  }
  return best
}
