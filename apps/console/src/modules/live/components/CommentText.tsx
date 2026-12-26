import type { LiveParsed } from '@owletly/sdk/modules/live'
import { cn } from '@owletly/ui'
import { hasBengali } from '../../../lib/bengali'
import { highlightComment, parsedChips, type TokenKind } from '../lib/parse'

/** How each recognised run is marked inside the comment. Underlines and weight, not paint. */
const MARK: Record<TokenKind, string> = {
  code: 'rounded-xs bg-product-soft px-0.5 font-mono text-[0.92em] font-semibold text-[var(--live-ink)]',
  qty: 'font-semibold text-fg underline decoration-fg-faint decoration-2 underline-offset-[3px]',
  size: 'font-semibold text-fg underline decoration-fg-faint decoration-2 underline-offset-[3px]',
  color: 'font-semibold text-fg underline decoration-fg-faint decoration-dotted decoration-2 underline-offset-[3px]',
  keyword: 'text-fg underline decoration-line-strong decoration-1 underline-offset-[3px]',
  question: 'font-semibold text-fg underline decoration-dashed decoration-fg-faint decoration-1 underline-offset-[3px]',
  negation: 'font-semibold text-fg-muted line-through decoration-1',
}

const MARK_LABEL: Record<TokenKind, string> = {
  code: 'code',
  qty: 'quantity',
  size: 'size',
  color: 'colour',
  keyword: 'claim word',
  question: 'question',
  negation: 'negation',
}

/** The viewer's comment with what the parser read marked in place. */
export function CommentText({ text, parsed, className }: { text: string; parsed: LiveParsed | null | undefined; className?: string }) {
  const segments = highlightComment(text, parsed)
  const bn = hasBengali(text)
  return (
    <p lang={bn ? 'bn' : undefined} className={cn('break-words text-fg', bn ? 'text-[15px] leading-[1.6]' : 'text-[15px] leading-6', className)}>
      {segments.map((s, i) =>
        s.kind ? (
          <mark key={i} className={cn('bg-transparent', MARK[s.kind])} title={MARK_LABEL[s.kind]}>
            {s.text}
          </mark>
        ) : (
          <span key={i}>{s.text}</span>
        ),
      )}
    </p>
  )
}

/** The parse result as compact chips: code, ×qty, size, colour. */
export function ParsedChips({ parsed, className }: { parsed: LiveParsed | null | undefined; className?: string }) {
  const chips = parsedChips(parsed)
  if (!chips.length) return null
  return (
    <span className={cn('inline-flex flex-wrap items-center gap-1', className)}>
      {chips.map((c, i) => (
        <span
          key={`${c.kind}-${i}`}
          className={cn(
            'inline-flex h-5 items-center rounded-xs border px-1.5 text-2xs',
            c.kind === 'code' ? 'border-product/40 font-mono font-semibold text-fg' : 'border-line-strong font-medium text-fg-muted',
          )}
        >
          <span className="sr-only">{MARK_LABEL[c.kind]} </span>
          {c.label}
        </span>
      ))}
    </span>
  )
}
