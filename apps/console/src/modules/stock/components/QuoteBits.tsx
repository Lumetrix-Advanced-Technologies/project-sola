import { CalendarClock, EyeOff, Leaf, Snowflake, Tag, type LucideIcon } from 'lucide-react'
import { Badge, Money, Skeleton, cn, type Tone } from '@owletly/ui'
import type { Quote } from '@owletly/sdk/modules/stock'
import { useQuote } from '../lib/hooks'

export interface RuleMeta {
  label: string
  tone: Tone
  icon: LucideIcon
}

/** What the quote's rule means, in a word or two (the full sentence is `quote.detail`). */
export function ruleMeta(q: Pick<Quote, 'rule' | 'available' | 'pre_order' | 'event_name'>): RuleMeta {
  if (q.rule.startsWith('event:')) return { label: q.event_name ?? 'Price event', tone: 'product', icon: Tag }
  if (!q.available) return { label: 'Not sold now', tone: 'neutral', icon: EyeOff }
  if (q.pre_order || q.rule === 'pre_order') return { label: 'Pre-order', tone: 'info', icon: CalendarClock }
  if (q.rule === 'off_season') return { label: 'Off season', tone: 'neutral', icon: Snowflake }
  if (q.rule === 'season') return { label: 'In season', tone: 'ok', icon: Leaf }
  return { label: 'Regular price', tone: 'neutral', icon: Tag }
}

export function sentenceCase(s: string | undefined): string {
  if (!s) return ''
  return s.charAt(0).toUpperCase() + s.slice(1)
}

export function RuleBadge({ quote, className }: { quote: Quote; className?: string }) {
  const m = ruleMeta(quote)
  const Icon = m.icon
  return (
    <Badge tone={m.tone} icon={<Icon aria-hidden="true" />} className={cn('max-w-full', className)}>
      <span className="truncate">{m.label}</span>
    </Badge>
  )
}

/** Price now with the regular price struck through when an overlay changed it. */
export function QuotePrice({ quote, size = 'md', className }: { quote: Quote; size?: 'sm' | 'md' | 'lg'; className?: string }) {
  const changed = quote.price.minor !== quote.list_price.minor
  const text = { sm: 'text-sm', md: 'text-md font-semibold', lg: 'text-3xl font-semibold tracking-[-0.02em]' }[size]
  return (
    <span className={cn('inline-flex flex-wrap items-baseline gap-x-1.5', className)}>
      <Money minor={quote.price.minor} currency={quote.price.currency} fraction="auto" tabular={size !== 'lg'} className={cn('text-fg', text, !quote.available && 'text-fg-subtle')} />
      {changed ? (
        <span className="text-xs text-fg-subtle">
          <span className="sr-only">was </span>
          <Money minor={quote.list_price.minor} currency={quote.list_price.currency} fraction="auto" className="line-through decoration-fg-faint" />
        </span>
      ) : null}
    </span>
  )
}

/** Quote for one product, fetched lazily by the cell that shows it. */
export function LiveQuote({ productId, layout = 'stack', fallbackMinor, currency }: { productId: string; layout?: 'stack' | 'inline'; fallbackMinor: number; currency: string }) {
  const q = useQuote(productId)
  if (q.isPending) return <Skeleton className="h-5 w-24" />
  if (q.error || !q.data)
    return (
      <span className="text-sm text-fg-muted" title="Live price unavailable; showing the list price">
        <Money minor={fallbackMinor} currency={currency} fraction="auto" />
      </span>
    )
  return (
    <span className={cn('flex min-w-0', layout === 'stack' ? 'flex-col items-start gap-1' : 'flex-wrap items-center gap-2')}>
      <QuotePrice quote={q.data} size={layout === 'stack' ? 'md' : 'sm'} />
      <RuleBadge quote={q.data} />
    </span>
  )
}
