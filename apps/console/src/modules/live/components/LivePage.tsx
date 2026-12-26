import type { CSSProperties, ReactNode } from 'react'
import { ListChecks, Radio } from 'lucide-react'
import { AreaCrumb, AreaFrame, AreaTabs, type AreaPageProps, type AreaTab } from '../../../shell/AreaFrame'
import { productStyle } from '../../../shell/productStyle'

/**
 * Product colour for every live screen. `--color-product` is re-declared with `--product` (the theme variable is
 * computed on :root, so setting only `--product` on a descendant would not reach the `*-product` utilities).
 *
 *  - `--live-ink`  text-safe live red in both themes (product mixed toward the text colour: 5.7:1 on cream and
 *                  ≥ 5.0:1 on the darkest dark surface). Short emphasis only, never paragraphs.
 *  - `--live-mark` meaningful graphics (rings, meters): the master red, ≥ 3.3:1 on every surface.
 *  - `--live-fill` the product button fill: the `-text` variant (§4.5 fill rule), white label 5.9:1, fixed in
 *                  both themes because the label is white.
 */
export const LIVE_STYLE = {
  // theme-aware owletly product accent (owl / mark colour, text-safe ink), shell/productStyle.ts
  ...productStyle('live'),
  '--live-ink': 'var(--color-p-live-text)',
  '--live-mark': 'var(--color-product)',
  '--live-fill': 'color-mix(in oklab, var(--color-p-live) 80%, var(--color-ink))',
  /** Shared names for components used by both live and play screens (ProductSearch). */
  '--area-ink': 'var(--live-ink)',
} as CSSProperties

/** Classes for the one product-coloured primary action on a live screen (Go live). */
export const LIVE_BUTTON = 'bg-[var(--live-fill)]! text-white! hover:brightness-110 active:brightness-95 dark:text-white!'

const ITEMS: AreaTab[] = [
  { to: '/live', label: 'Sessions', icon: Radio, match: (p) => p === '/live' || p.startsWith('/live/sessions') || p.startsWith('/live/new') },
  { to: '/live/claims', label: 'Held stock', icon: ListChecks, match: (p) => p.startsWith('/live/claims') },
]

/**
 * The one orchestrated motion on live screens: a new comment or hold arrives with a short product-tinted wash
 * that fades to the surface. Off under reduced motion (the row is simply there).
 */
const LIVE_CSS = `
@keyframes live-arrive-kf {
  from { background-color: color-mix(in oklab, var(--color-product) 16%, transparent); }
  to { background-color: transparent; }
}
.live-arrive { animation: live-arrive-kf 2.4s cubic-bezier(0.2, 0, 0, 1); }
@media (prefers-reduced-motion: reduce) { .live-arrive { animation: none; } }
`

/** Page frame for every live screen: product colour, header, area tabs. */
export function LivePage({ nav = true, ...page }: AreaPageProps) {
  const tabs = nav ? <AreaTabs items={ITEMS} label="owlLIVE" ring="focus-visible:ring-[var(--live-ink)]" underline="border-product" /> : null
  return <AreaFrame style={LIVE_STYLE} tabs={tabs} wrapActions before={<style>{LIVE_CSS}</style>} {...page} />
}

/** Breadcrumb back to the sessions list. */
export const SessionsCrumb = ({ children }: { children?: ReactNode }) => (
  <AreaCrumb to="/live" label="Live sessions">
    {children}
  </AreaCrumb>
)
