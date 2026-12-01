import type { HTMLAttributes, ReactNode } from 'react'
import { cn } from '../lib/cn'

export function Kbd({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <kbd
      className={cn(
        'inline-flex h-5 min-w-5 items-center justify-center rounded-xs border border-line-strong bg-surface px-1 font-sans text-2xs font-medium text-fg-subtle shadow-xs',
        className,
      )}
    >
      {children}
    </kbd>
  )
}

const AVATAR_TINTS = ['#0E8C7E', '#4D7C0F', '#F26B0F', '#2563EB', '#D9363E', '#BE185D', '#6E56CF', '#CA8A04']

export function initials(name: string): string {
  const parts = name.trim().split(/[\s@._-]+/).filter(Boolean)
  return ((parts[0]?.[0] ?? '') + (parts[1]?.[0] ?? '')).toUpperCase() || '·'
}

/** Initials avatar with a stable tint from the name. */
export function Avatar({ name, size = 28, className }: { name: string; size?: number; className?: string }) {
  let h = 0
  for (const ch of name) h = (h * 31 + ch.charCodeAt(0)) >>> 0
  const tint = AVATAR_TINTS[h % AVATAR_TINTS.length]
  return (
    <span
      aria-hidden="true"
      className={cn('inline-flex shrink-0 items-center justify-center rounded-full font-medium text-white', className)}
      style={{ width: size, height: size, fontSize: Math.round(size * 0.4), background: tint }}
    >
      {initials(name)}
    </span>
  )
}

export function Divider({ className, ...rest }: HTMLAttributes<HTMLHRElement>) {
  return <hr className={cn('border-0 border-t border-line', className)} {...rest} />
}

export function VisuallyHidden({ children }: { children: ReactNode }) {
  return <span className="sr-only">{children}</span>
}
