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

// owletly hues at text-safe strength: white initials reach ≥ 5.4:1 on every tint (brand §4.3)
const AVATAR_TINTS = ['#19756B', '#9A5B0B', '#2450D3', '#1F783D', '#5048E0', '#B4472A', '#166EA4', '#B03E86']

// a word boundary: anything but a letter, a combining mark, a digit or an invisible in-word format character (the
// ZWJ goes first: between two characters no-misleading-character-class reads it as a joined emoji sequence)
const NOT_IN_WORD = /[^\u200D\p{L}\p{M}\p{N}\u00AD\u200C\u2060]+/u

/**
 * Up to two letters from the first two words, never punctuation (BUG-0301: "Shuvo (prank orders)" gave "S("). A note in
 * parentheses is not part of the name and an apostrophe stays inside its word ("O'Brien", "রিনা'স"); words split on
 * anything else that is not part of a word (NOT_IN_WORD), so an email gives its first two parts and Bengali vowel signs
 * stay inside their word ("রহিম উদ্দিন" → "রউ"). So do the zero-width joiner and non-joiner, which Bengali spells inside
 * words (the র‍্য of BRAC is র + ZWJ + ্ + য: "ব্র‍্যাক ব্যাংক" → "বব", not "বয"), the soft hyphen and the word joiner.
 */
export function initials(name: string): string {
  const words = name
    .replace(/\([^)]*(\)|$)/g, ' ')
    .replace(/['’ʼ]/g, '')
    .split(NOT_IN_WORD)
    .map((w) => w.match(/[\p{L}\p{N}]/u)?.[0])
    .filter(Boolean)
  return words.slice(0, 2).join('').toUpperCase() || '·'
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
