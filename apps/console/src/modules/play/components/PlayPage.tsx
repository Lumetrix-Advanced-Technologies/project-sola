import type { CSSProperties, ReactNode } from 'react'
import { Dices, Gift, Ticket } from 'lucide-react'
import { AreaCrumb, AreaFrame, AreaTabs, type AreaPageProps, type AreaTab } from '../../../shell/AreaFrame'
import { productStyle } from '../../../shell/productStyle'

/**
 * Product colour for every play screen. Gold fails contrast as text and as a graphic on light surfaces (2.77:1 on
 * cream), so play never paints text or meaningful marks in the master colour on light:
 *
 *  - `--play-ink`  text-safe gold in both themes (62% gold toward the text colour: 5.0:1 on the darkest light
 *                  surface, 7.9:1 on dark). Also used for meaningful marks (bars, meters).
 *  - `--play-fill` the product button fill (§4.5): gold toward ink, white label 5.6:1 in both themes.
 *  - the master gold stays for the soft wash and the sidebar dot.
 */
export const PLAY_STYLE = {
  // theme-aware owletly product accent (owl / mark colour, text-safe ink), shell/productStyle.ts
  ...productStyle('keeper'),
  '--play-ink': 'var(--color-p-keeper-text)',
  '--play-fill': 'color-mix(in oklab, var(--color-p-play) 65%, var(--color-ink))',
  '--area-ink': 'var(--play-ink)',
} as CSSProperties

/** The one product-coloured primary action on a play screen. */
export const PLAY_BUTTON = 'bg-[var(--play-fill)]! text-white! hover:brightness-110 active:brightness-95 dark:text-white!'

const ITEMS: AreaTab[] = [
  { to: '/play', label: 'Campaigns', icon: Gift, match: (p) => p === '/play' || p.startsWith('/play/campaigns') || p.startsWith('/play/new') },
  { to: '/play/plays', label: 'Plays', icon: Dices, match: (p) => p.startsWith('/play/plays') },
  { to: '/play/vouchers', label: 'Vouchers', icon: Ticket, match: (p) => p.startsWith('/play/vouchers') },
]

/** Page frame for every play screen: product colour, header, area tabs. */
export function PlayPage({ nav = true, ...page }: AreaPageProps) {
  const tabs = nav ? <AreaTabs items={ITEMS} label="Games" ring="focus-visible:ring-[var(--play-ink)]" underline="border-[var(--play-ink)]" /> : null
  return <AreaFrame style={PLAY_STYLE} tabs={tabs} wrapActions {...page} />
}

/** Breadcrumb back to the campaigns list. */
export const CampaignsCrumb = ({ children }: { children?: ReactNode }) => (
  <AreaCrumb to="/play" label="Games">
    {children}
  </AreaCrumb>
)
