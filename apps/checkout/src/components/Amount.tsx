import { Money, cn } from '@owletly/ui'
import type { Lang } from '../lib/lang'

/** Money in the shopper's numerals: ৳1,450 / ৳১,৪৫০ (lakh grouping, paisa only when non-zero). */
export function Amount({ minor, currency = 'BDT', lang, className, strike }: { minor: number; currency?: string; lang: Lang; className?: string; strike?: boolean }) {
  return (
    <Money
      minor={minor}
      currency={currency}
      fraction="auto"
      numerals={lang === 'bn' ? 'beng' : 'latn'}
      className={cn(strike && 'line-through decoration-1', className)}
    />
  )
}
