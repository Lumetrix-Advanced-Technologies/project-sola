import type { LinkChannel, LinkPurpose, LinkState, PaymentMethod } from '@owletly/sdk/modules/checkout'
import type { Tone } from '@owletly/ui'
import { humanize } from '../../closer/lib/labels'

export const PURPOSE_LABEL: Record<LinkPurpose, string> = {
  checkout: 'Order link',
  live_checkout: 'Live order link',
  advance_fee: 'Advance delivery charge',
  order_status: 'Order tracking',
}

export function purposeLabel(p: string): string {
  return PURPOSE_LABEL[p as LinkPurpose] ?? humanize(p)
}

export const STATE: Record<LinkState, { label: string; tone: Tone; help: string }> = {
  open: { label: 'Open', tone: 'accent', help: 'Waiting for the customer' },
  submitted: { label: 'Used', tone: 'ok', help: 'The customer placed the order or paid' },
  expired: { label: 'Expired', tone: 'neutral', help: 'Ran out of time unused' },
  revoked: { label: 'Revoked', tone: 'down', help: 'Switched off before use' },
}

export const LINK_CHANNEL_LABEL: Record<LinkChannel, string> = {
  messenger: 'Messenger',
  instagram: 'Instagram',
  whatsapp: 'WhatsApp',
  live_stream: 'Live stream',
  web: 'Web',
  pos: 'Shop counter',
  manual: 'Sent by hand',
}

export function channelLabel(c: string): string {
  return LINK_CHANNEL_LABEL[c as LinkChannel] ?? humanize(c)
}

export const PAYMENT_LABEL: Record<PaymentMethod, string> = {
  cod: 'Cash on delivery',
  bkash: 'bKash',
  nagad: 'Nagad',
  card: 'Card',
}

export function paymentLabel(m: string | null | undefined): string {
  if (!m) return '—'
  return PAYMENT_LABEL[m as PaymentMethod] ?? humanize(m)
}

const REJECT: Record<string, string> = {
  insufficient_stock: 'Out of stock',
  price_changed: 'Price changed',
  product_unavailable: 'Product unavailable',
  variant_required: 'Size or colour not chosen',
  validation_failed: 'Details incomplete',
  voucher_not_found: 'Voucher not found',
  voucher_not_applicable: 'Voucher did not apply',
  qty_edit_disabled: 'Quantity change not allowed',
  link_used: 'Link already used',
  rate_limited: 'Too many attempts',
}

export function rejectLabel(code: string | null | undefined): string {
  if (!code) return '—'
  return REJECT[code] ?? humanize(code)
}

/** "user:<id> (Nusrat Jahan)" · "system:closer" → who, in words. */
export function creatorLabel(createdBy: string): string {
  if (createdBy.startsWith('system:closer')) return 'AI agent'
  if (createdBy.startsWith('system:job:shield')) return 'Order risk'
  if (createdBy.startsWith('system:live')) return 'owlLIVE'
  if (createdBy.startsWith('system:')) return 'Owletly'
  const m = /\(([^)]+)\)/.exec(createdBy)
  return m?.[1] ?? 'A teammate'
}

/** Ratio in [0,1] or null → "71%" / "—". */
export function pct(v: number | null | undefined, digits = 0): string {
  if (v === null || v === undefined || !Number.isFinite(v)) return '—'
  return `${(v * 100).toFixed(digits)}%`
}
