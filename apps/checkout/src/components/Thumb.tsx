import { useState } from 'react'
import { cn } from '@owletly/ui'

/**
 * A product picture that degrades to a typeset tile when the image is missing or fails to load
 * (merchant CDNs go down; seeded demo products point at files nothing serves).
 */
export function Thumb({ src, name, className }: { src?: string | null; name: string; className?: string }) {
  const [failed, setFailed] = useState(false)
  if (src && !failed) {
    return (
      <img
        src={src}
        alt=""
        loading="lazy"
        decoding="async"
        referrerPolicy="no-referrer"
        onError={() => setFailed(true)}
        className={cn('shrink-0 rounded-lg bg-sunken object-cover shadow-[inset_0_0_0_1px_var(--color-line)]', className)}
      />
    )
  }
  const letters = name
    .replace(/\(.*?\)/g, '')
    .trim()
    .split(/\s+/)
    .slice(0, 2)
    .map((w) => w[0] ?? '')
    .join('')
  return (
    <span
      aria-hidden="true"
      className={cn(
        'flex shrink-0 items-center justify-center rounded-lg border border-line font-display text-md font-medium text-fg-subtle',
        'bg-[repeating-linear-gradient(135deg,var(--color-surface-2)_0_6px,var(--color-sunken)_6px_12px)]',
        className,
      )}
    >
      {letters.toUpperCase()}
    </span>
  )
}
