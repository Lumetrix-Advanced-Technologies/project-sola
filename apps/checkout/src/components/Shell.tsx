import { lazy, Suspense, useEffect, type ReactNode } from 'react'
import type { PublicSite } from '@owletly/sdk/modules/checkout'
import { cn } from '@owletly/ui'
import { labelOn } from '../lib/contrast'
import { SHARED } from '../lib/copy'
import { langIntent, type Lang } from '../lib/lang'
import { applyMerchantFavicon, initialsOf, merchantFavicon, merchantVars } from '../lib/merchant'
import { NetworkNotice } from './NetworkNotice'

const FooterBits = lazy(() => import('./FooterBits'))
const ShopFooter = lazy(() => import('./ShopFooter'))

/** The shop's own content for the footer (BUG-0600) with the link token its policies are read with. */
export type ShopSite = PublicSite & { token: string }

export interface Merchant {
  name: string
  initials?: string
  /** The shop's brand colour: the page accent and the avatar fill (labels chosen for contrast). */
  color?: string
  /** https logo, when the shop has one. */
  logoUrl?: string
  /**
   * The small "Powered by owletly" line (checkout setting `show_powered_by`, default on, D-587). false hides every
   * owletly name, logo, colour and owl on the page; undefined (a payload that does not carry the setting) hides it too.
   * The fraud-check notice (D-1686) is not branding: it names Owletly either way.
   */
  poweredBy?: boolean
  /**
   * The shop's details and published policies (checkout pages: `site` of the link, BUG-0600). Shown at the foot of the
   * page; absent on pages whose payload does not carry them (try, play).
   */
  site?: ShopSite
}

interface ShellProps {
  /** The seller. Unknown (null): an empty header corner, never owletly's mark. */
  merchant: Merchant | null
  /** The page is still loading: an unknown seller shows a placeholder in the page sheen instead of an empty corner. */
  pending?: boolean
  lang: Lang
  onLang: (l: Lang) => void
  /** Page accent when the page has its own theme colour (a game's or a viewer's primary); default the merchant's colour. */
  accent?: string
  /** Wider canvas for desktop two-column layouts. */
  wide?: boolean
  /** Space reserved at the bottom for a fixed action bar. */
  barSpace?: boolean
  children: ReactNode
}

/**
 * The frame every public page shares (D-587: the business owner is the seller): the shop's name and colour on top,
 * the language switch, and a quiet footer with the shop's own policies and details when it published them (BUG-0600),
 * the shopper fraud-check notice (D-1686), the theme switch and, only when the shop allows it, "Powered by owletly".
 */
export function Shell({ merchant, lang, onLang, pending, accent, wide, barSpace, children }: ShellProps) {
  const t = SHARED[lang]
  const color = accent ?? merchant?.color
  const icon = merchant?.name ? merchantFavicon(merchant.name, merchant.initials, merchant.color) : null
  useEffect(() => {
    if (icon) applyMerchantFavicon(icon)
  }, [icon])
  return (
    <div className="min-h-dvh" style={merchantVars(color)}>
      <header className={cn('mx-auto flex h-16 w-full items-center justify-between gap-3 px-4', wide ? 'max-w-[1040px] lg:px-8' : 'max-w-[520px]')}>
        {merchant?.name ? <MerchantMark merchant={merchant} /> : pending ? <MerchantPlaceholder label={t.loading} /> : <span />}
        <LangToggle lang={lang} onLang={onLang} />
      </header>
      {/* owl-page: each screen (form, status, payment) fades up 4 px as it arrives; a cross-fade under reduced motion */}
      <main className={cn('owl-page mx-auto w-full px-4', wide ? 'max-w-[1040px] lg:px-8' : 'max-w-[520px]')}>{children}</main>
      <footer className={cn('mx-auto w-full px-4 pt-6 text-xs text-fg-subtle', wide ? 'max-w-[1040px] lg:px-8' : 'max-w-[520px]', barSpace ? 'pb-36 lg:pb-10' : 'pb-10')}>
        {merchant?.site ? (
          <Suspense fallback={null}>
            <ShopFooter site={merchant.site} lang={lang} />
          </Suspense>
        ) : null}
        {/* the shopper fraud-check notice (D-1686): every page of a known shop, whatever its "Powered by" choice */}
        {merchant ? <NetworkNotice lang={lang} shop={merchant.name} /> : null}
        <div className="flex items-center gap-2">
          <Suspense fallback={<span className="h-11" />}>
            <FooterBits lang={lang} poweredBy={Boolean(merchant?.name && merchant.poweredBy)} />
          </Suspense>
        </div>
      </footer>
    </div>
  )
}

/** Before the shop is known: a quiet avatar-and-name placeholder in the page's own sheen. */
function MerchantPlaceholder({ label }: { label: string }) {
  return (
    <div className="flex items-center gap-2.5" role="status" aria-label={label}>
      <span className="owl-skeleton size-9 rounded-lg" aria-hidden="true" />
      <span className="owl-skeleton h-4 w-28 rounded-sm" aria-hidden="true" />
    </div>
  )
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

export { initialsOf }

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
            'owl-press h-10 min-w-12 rounded-full px-3.5',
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
