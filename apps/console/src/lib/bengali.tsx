import { cn } from '@owletly/ui'

/** Bengali script block (U+0980–U+09FF). */
const BENGALI = /[ঀ-৿]/

/** True when the text carries Bengali script (it then needs lang="bn" and ≥ 14 px). */
export function hasBengali(s: string | null | undefined): boolean {
  return Boolean(s && BENGALI.test(s))
}

/**
 * Text that may be Bengali: lang="bn" so the Bengali font stack (Hind Siliguri) applies, at the 14 px floor with a
 * 1.6 line height for conjuncts and no tracking (brand guidelines §5). Nothing for no text.
 */
export function Bn({ children, className, as: As = 'span' }: { children: string | null | undefined; className?: string; as?: 'span' | 'p' | 'div' }) {
  if (!children) return null
  const bn = hasBengali(children)
  return (
    <As lang={bn ? 'bn' : undefined} className={cn(bn && 'text-[14px] leading-[1.6] tracking-normal', className)}>
      {children}
    </As>
  )
}
