import { lazy, Suspense, type CSSProperties, type ReactNode } from 'react'
import { cn, type WordmarkProduct } from '@sola/ui'
import { labelOn } from '../lib/contrast'
import { SHARED } from '../lib/copy'
import { langIntent, type Lang } from '../lib/lang'

const BrandMark = lazy(() => import('./BrandMark'))
const FooterBits = lazy(() => import('./FooterBits'))

export interface Merchant {
  name: string
  initials?: string
  /** Avatar fill; the label colour is chosen for contrast. */
  color?: string
  /** https logo, when the shop has one. */
  logoUrl?: string
}

interface ShellProps {
  merchant: Merchant | null
  lang: Lang
  onLang: (l: Lang) => void
  /** Product whose wordmark closes the page ("protected by sola shield", "sola try"…). */
  product?: WordmarkProduct
  /** Product accent for this page (sets --product). */
  accent?: string
  /** Wider canvas for desktop two-column layouts. */
  wide?: boolean
  /** Space reserved at the bottom for a fixed action bar. */
  barSpace?: boolean
  footerLead?: ReactNode
  children: ReactNode
}

/** The frame every public page shares: the shop's identity on top, the language switch, a quiet footer. */
export function Shell({ merchant, lang, onLang, product = 'platform', accent, wide, barSpace, footerLead, children }: ShellProps) {
  const t = SHARED[lang]
  return (
    <div className="min-h-dvh" style={accent ? productVars(accent) : undefined}>
      <header className={cn('mx-auto flex h-16 w-full items-center justify-between gap-3 px-4', wide ? 'max-w-[1040px] lg:px-8' : 'max-w-[520px]')}>
        {merchant ? (
          <MerchantMark merchant={merchant} />
        ) : (
          <Suspense fallback={<span className="h-4 w-12" />}>
            <BrandMark size="sm" />
          </Suspense>
        )}
        <LangToggle lang={lang} onLang={onLang} />
      </header>
      <main className={cn('mx-auto w-full px-4', wide ? 'max-w-[1040px] lg:px-8' : 'max-w-[520px]')}>{children}</main>
      <footer className={cn('mx-auto flex w-full items-center gap-2 px-4 pt-6 text-xs text-fg-subtle', wide ? 'max-w-[1040px] lg:px-8' : 'max-w-[520px]', barSpace ? 'pb-36 lg:pb-10' : 'pb-10')}>
        {footerLead ?? <span>{t.poweredBy}</span>}
        <Suspense fallback={<span className="h-11" />}>
          <FooterBits product={product} lang={lang} />
        </Suspense>
      </footer>
    </div>
  )
}

/**
 * The product accent for a subtree. @sola/ui declares `--color-product: var(--product, …)` on :root, where it is
 * resolved once, so setting `--product` lower down does not reach `bg-product`; set the resolved tokens too.
 */
export function productVars(color: string): CSSProperties {
  return {
    '--product': color,
    '--color-product': color,
    '--color-product-soft': `color-mix(in oklab, ${color} 12%, transparent)`,
  } as CSSProperties
}

export function MerchantMark({ merchant }: { merchant: Merchant }) {
  const fill = merchant.color && labelOn(merchant.color) ? merchant.color : undefined
  const label = fill ? labelOn(fill) : null
  const initials = (merchant.initials || initialsOf(merchant.name)).slice(0, 2)
  return (
    <div className="flex min-w-0 items-center gap-2.5">
      {merchant.logoUrl ? (
        <img src={merchant.logoUrl} alt="" className="size-9 shrink-0 rounded-lg border border-line bg-surface object-contain" referrerPolicy="no-referrer" />
      ) : (
        <span
          aria-hidden="true"
          className={cn(
            'flex size-9 shrink-0 items-center justify-center rounded-lg font-display text-xs font-semibold',
            !fill && 'bg-inverse text-on-inverse',
            label?.on === 'ink' && 'text-ink',
            label?.on === 'white' && 'text-white',
          )}
          style={fill ? { background: fill } : undefined}
        >
          {initials}
        </span>
      )}
      <span className="truncate font-display text-md font-medium text-fg">{merchant.name}</span>
    </div>
  )
}

export function initialsOf(name: string): string {
  const parts = name.trim().split(/\s+/).filter(Boolean)
  return ((parts[0]?.[0] ?? '') + (parts[1]?.[0] ?? '')).toUpperCase() || '•'
}

export function LangToggle({ lang, onLang }: { lang: Lang; onLang: (l: Lang) => void }) {
  return (
    <div role="group" aria-label={`${SHARED.en.langGroup} / ${SHARED.bn.langGroup}`} className="flex shrink-0 rounded-full border border-line bg-surface p-0.5 text-xs font-medium">
      {(['en', 'bn'] as const).map((l) => (
        <button
          key={l}
          type="button"
          lang={l}
          aria-pressed={lang === l}
          onClick={() => onLang(l)}
          onPointerEnter={() => langIntent(l)}
          onFocus={() => langIntent(l)}
          className={cn(
            'h-10 min-w-12 rounded-full px-3.5 transition-colors duration-150',
            lang === l ? 'bg-inverse text-on-inverse' : 'text-fg-muted hover:text-fg',
            l === 'bn' && 'font-bengali text-sm',
          )}
        >
          {SHARED[l].langName}
        </button>
      ))}
    </div>
  )
}
