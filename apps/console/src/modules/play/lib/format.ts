import { formatMoney } from '@owletly/ui'
import type { PrizeType } from '@owletly/sdk/modules/play'

/** Basis points → "12.5%" (trailing zeros dropped). */
export function bp(v: number | null | undefined, digits = 1): string {
  if (v === null || v === undefined || !Number.isFinite(v)) return '—'
  return `${(v / 100).toFixed(digits).replace(/\.0+$/, '').replace(/(\.\d*?)0+$/, '$1')}%`
}

/** Probability 0..1 → "12.5%". */
export function pct(p: number, digits = 1): string {
  if (!Number.isFinite(p)) return '—'
  return `${(p * 100).toFixed(digits).replace(/\.0+$/, '')}%`
}

const money = (minor: number, currency: string) => formatMoney(minor, { currency, fraction: 'auto' })

/** What the customer wins, in words: "10% off (up to ৳500)", "৳100 off", "Free delivery". */
export function prizeValue(
  p: { type: PrizeType; value: number; max_discount_minor?: number | null; min_order_minor?: number },
  currency = 'BDT',
  opts: { withMinimum?: boolean } = {},
): string {
  let s: string
  switch (p.type) {
    case 'percent_off':
      s = `${bp(p.value)} off${p.max_discount_minor ? ` (up to ${money(p.max_discount_minor, currency)})` : ''}`
      break
    case 'amount_off':
      s = `${money(p.value, currency)} off`
      break
    case 'free_delivery':
      s = 'Free delivery'
      break
    case 'gift_product':
      s = 'Free gift'
      break
    default:
      s = 'No prize'
  }
  if (opts.withMinimum && p.min_order_minor && p.type !== 'nothing') s += `, orders from ${money(p.min_order_minor, currency)}`
  return s
}

/** RFC 3339 → <input type="datetime-local"> value in Asia/Dhaka (UTC+6, no DST). */
export function toDhakaLocalInput(iso: string | null | undefined): string {
  if (!iso) return ''
  const t = Date.parse(iso)
  if (!Number.isFinite(t)) return ''
  return new Date(t + 6 * 3600_000).toISOString().slice(0, 16)
}

/** <input type="datetime-local"> value read as Dhaka time → RFC 3339 UTC, or null when empty or invalid. */
export function fromDhakaLocalInput(v: string): string | null {
  if (!v) return null
  const t = Date.parse(`${v}:00+06:00`)
  return Number.isFinite(t) ? new Date(t).toISOString() : null
}

/** Minor units → plain major-unit input text ("150000" → "1500", "12345" → "123.45"). */
export function minorToInput(minor: number | null | undefined): string {
  if (minor === null || minor === undefined) return ''
  const whole = Math.trunc(minor / 100)
  const frac = Math.abs(minor % 100)
  return frac ? `${whole}.${String(frac).padStart(2, '0')}` : String(whole)
}

/** Has the text any Bengali script? */
export function hasBengali(s: string | null | undefined): boolean {
  return Boolean(s && /[ঀ-৿]/.test(s))
}

/** "a3dfe371-cfd5-…" → "a3dfe371" for compact id display. */
export function shortId(id: string | null | undefined): string {
  return id ? id.slice(0, 8) : '—'
}
