import type { HTMLAttributes } from 'react'
import { cn } from '../lib/cn'
import { formatMoney, formatMoneyCompact, toMinorBigInt, type MoneyFormatOptions } from '../lib/format'

export interface MoneyProps extends Omit<HTMLAttributes<HTMLSpanElement>, 'children'>, Pick<MoneyFormatOptions, 'fraction' | 'numerals' | 'signDisplay'> {
  /** Integer minor units (paisa). Never floats. */
  minor: number | bigint | string
  currency?: string
  /** ৳4.2 lakh style. The full amount is available on hover. */
  compact?: boolean
  /** Colour negatives red and positives green (ledgers, deltas). */
  colored?: boolean
  /** Use tabular figures (default true; set false for large standalone figures). */
  tabular?: boolean
}

export function Money({ minor, currency = 'BDT', compact, colored, tabular = true, fraction, numerals, signDisplay, className, ...rest }: MoneyProps) {
  let n: bigint
  try {
    n = toMinorBigInt(minor)
  } catch {
    // Bad data must not take the page down; show a dash and keep the raw value inspectable.
    return (
      <span className={cn('text-fg-faint', className)} title={`Invalid amount: ${String(minor)}`} {...rest}>
        —
      </span>
    )
  }
  const full = formatMoney(n, { currency, numerals, signDisplay })
  const text = compact ? formatMoneyCompact(n, { currency, numerals }) : formatMoney(n, { currency, fraction, numerals, signDisplay })
  return (
    <span
      title={compact ? full : undefined}
      className={cn('whitespace-nowrap', tabular && 'tabular-nums', colored && (n < 0n ? 'text-down' : n > 0n ? 'text-ok' : ''), className)}
      {...rest}
    >
      {text}
    </span>
  )
}
