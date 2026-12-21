import type { ReactNode } from 'react'
import { cn } from '../lib/cn'
import { CopyButton } from './CodeBlock'

export interface KeyValueItem {
  label: ReactNode
  value: ReactNode
  /** Render the value in mono (ids, hashes). */
  mono?: boolean
  /** Text to copy; shows a copy button. */
  copy?: string
}

/**
 * Label / value pairs. A row puts the label beside its value while the row has room for both (the label takes 40% of
 * the row, at least 112 px; the value at least 12rem) and the label above the value when it has not: on a phone, in a
 * narrow card, in each half of `columns={2}`. Every row of the same width decides the same way (the decision depends on
 * the row's width, never on its text), so the labels stay aligned. Labels wrap, never truncate: "Books clearing
 * account" is read whole at 375 px.
 */
export function KeyValue({ items, className, columns = 1 }: { items: KeyValueItem[]; className?: string; columns?: 1 | 2 }) {
  return (
    <dl className={cn('grid gap-x-8 gap-y-3 text-sm', columns === 2 ? 'sm:grid-cols-2' : '', className)}>
      {items.map((it, i) => (
        <div key={i} className="flex min-w-0 flex-wrap items-baseline gap-x-4 gap-y-0.5">
          <dt className="min-w-0 grow basis-[max(112px,40%)] break-words text-fg-subtle">{it.label}</dt>
          <dd className={cn('flex min-w-0 grow-[999] basis-48 items-center gap-1.5 text-fg', it.mono && 'font-mono text-xs')}>
            <span className="min-w-0 break-words">{it.value ?? <span className="text-fg-faint">—</span>}</span>
            {it.copy ? <CopyButton text={it.copy} size="xs" /> : null}
          </dd>
        </div>
      ))}
    </dl>
  )
}
