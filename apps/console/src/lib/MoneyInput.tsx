import type { ComponentProps } from 'react'
import { Input } from '@owletly/ui'
import { currencyMark } from './money'

/** A major-unit money input with the currency's mark in front (৳, A$, ¥), never a fixed ৳ (BUG-1024). */
export function MoneyInput({ currency, ...rest }: { currency: string } & Omit<ComponentProps<typeof Input>, 'leading'>) {
  return <Input inputMode="decimal" leading={<span className="font-medium">{currencyMark(currency)}</span>} {...rest} />
}
