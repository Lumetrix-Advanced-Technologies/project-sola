import { formatMoney, parseMoneyInput } from '@owletly/ui'
import type { MoneyValue } from '@owletly/sdk'
import type { ProviderStats } from '@owletly/sdk/modules/payments'

// ── refunds ───────────────────────────────────────────────────────────────────────────────────

export type RefundMode = 'full' | 'partial'

export interface RefundCheck {
  /** What to send: undefined = everything still refundable (full refund). */
  amount?: MoneyValue
  /** The amount that will go back to the shopper (for the confirmation line). */
  preview?: MoneyValue
  error?: string
}

/**
 * Validates the refund dialog. Amounts are typed in major units ("250" or "250.50") and become integer minor
 * units; never floats. A partial amount must be above zero and at most what is still refundable.
 */
export function checkRefund(mode: RefundMode, typed: string, refundable: MoneyValue, partialAllowed: boolean): RefundCheck {
  if (refundable.minor <= 0) return { error: 'Nothing is left to refund on this payment.' }
  if (mode === 'full') return { amount: undefined, preview: refundable }
  if (!partialAllowed) return { error: 'This provider only refunds the full amount.' }
  const text = typed.trim()
  if (!text) return { error: 'Enter the amount to refund.' }
  const minor = parseMoneyInput(text, refundable.currency)
  if (minor === null) return { error: `Enter an amount like 250 or 250.50.` }
  if (minor <= 0n) return { error: 'The amount must be more than zero.' }
  if (minor > BigInt(refundable.minor)) {
    return { error: `At most ${formatMoney(refundable.minor, { currency: refundable.currency, fraction: 'auto' })} can be refunded.` }
  }
  const amount = { minor: Number(minor), currency: refundable.currency }
  return { amount, preview: amount }
}

// ── stats ─────────────────────────────────────────────────────────────────────────────────────

export interface CurrencyTotals {
  currency: string
  attempts: number
  paid: number
  failed: number
  volume: number
  fees: number
  applicationFees: number
  refunded: number
  disputeLost: number
  net: number
  providers: ProviderStats[]
}

/** Sums provider rows per currency (amounts in different currencies are never added together). */
export function totalsByCurrency(rows: readonly ProviderStats[]): CurrencyTotals[] {
  const by = new Map<string, CurrencyTotals>()
  for (const r of rows) {
    const t =
      by.get(r.currency) ??
      ({ currency: r.currency, attempts: 0, paid: 0, failed: 0, volume: 0, fees: 0, applicationFees: 0, refunded: 0, disputeLost: 0, net: 0, providers: [] } as CurrencyTotals)
    t.attempts += r.attempts
    t.paid += r.paid
    t.failed += r.failed
    t.volume += r.volume.minor
    t.fees += r.fees.minor
    t.applicationFees += r.application_fees.minor
    t.refunded += r.refunded.minor
    t.disputeLost += r.dispute_lost.minor
    t.net += r.net.minor
    t.providers.push(r)
    by.set(r.currency, t)
  }
  return [...by.values()]
}

/** The workspace currency first, then by volume. */
export function orderCurrencies(totals: CurrencyTotals[], home: string): CurrencyTotals[] {
  return [...totals].sort((a, b) => (a.currency === home ? -1 : b.currency === home ? 1 : b.volume - a.volume))
}

export interface SplitPart {
  key: 'net' | 'fees' | 'refunded' | 'disputeLost'
  label: string
  minor: number
  /** 0..1 of the volume. */
  share: number
}

/**
 * Where the captured volume went: kept (net), provider fees, refunds, lost disputes. The server's net is
 * volume − refunded − lost − fees, so the parts add up to the volume. Empty parts are dropped.
 */
export function moneySplit(t: Pick<CurrencyTotals, 'volume' | 'net' | 'fees' | 'refunded' | 'disputeLost'>): SplitPart[] {
  if (t.volume <= 0) return []
  const parts: SplitPart[] = [
    { key: 'net', label: 'Kept', minor: Math.max(0, t.net), share: 0 },
    { key: 'fees', label: 'Provider fees', minor: t.fees, share: 0 },
    { key: 'refunded', label: 'Refunded', minor: t.refunded, share: 0 },
    { key: 'disputeLost', label: 'Lost disputes', minor: t.disputeLost, share: 0 },
  ]
  const total = parts.reduce((n, p) => n + p.minor, 0) || 1
  return parts.filter((p) => p.minor > 0).map((p) => ({ ...p, share: p.minor / total }))
}

/** 0.873 → "87%" (one decimal under 10%). */
export function pctText(fraction: number): string {
  if (!Number.isFinite(fraction)) return '—'
  const v = fraction * 100
  if (v > 0 && v < 10) return `${v.toFixed(1).replace(/\.0$/, '')}%`
  return `${Math.round(v)}%`
}
