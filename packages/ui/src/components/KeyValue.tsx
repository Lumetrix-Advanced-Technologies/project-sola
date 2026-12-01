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

export function KeyValue({ items, className, columns = 1 }: { items: KeyValueItem[]; className?: string; columns?: 1 | 2 }) {
  return (
    <dl className={cn('grid gap-x-8 gap-y-3 text-sm', columns === 2 ? 'sm:grid-cols-2' : '', className)}>
      {items.map((it, i) => (
        <div key={i} className="grid min-w-0 grid-cols-[minmax(112px,40%)_1fr] items-baseline gap-4">
          <dt className="truncate text-fg-subtle">{it.label}</dt>
          <dd className={cn('flex min-w-0 items-center gap-1.5 text-fg', it.mono && 'font-mono text-xs')}>
            <span className="min-w-0 break-words">{it.value ?? <span className="text-fg-faint">—</span>}</span>
            {it.copy ? <CopyButton text={it.copy} size="xs" /> : null}
          </dd>
        </div>
      ))}
    </dl>
  )
}
