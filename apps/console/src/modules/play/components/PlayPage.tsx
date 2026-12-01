import { useEffect, useRef, type CSSProperties, type ReactNode } from 'react'
import { Link, useLocation } from 'react-router'
import { Dices, Gift, Ticket, type LucideIcon } from 'lucide-react'
import { PageContainer, PageHeader, PRODUCTS, cn } from '@sola/ui'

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
  '--product': PRODUCTS.play.color,
  '--color-product': PRODUCTS.play.color,
  '--color-product-soft': `color-mix(in oklab, ${PRODUCTS.play.color} 13%, transparent)`,
  '--play-ink': 'color-mix(in oklab, var(--color-product) 62%, var(--color-fg))',
  '--play-fill': 'color-mix(in oklab, var(--color-p-play) 65%, var(--color-ink))',
  '--area-ink': 'var(--play-ink)',
} as CSSProperties

/** The one product-coloured primary action on a play screen. */
export const PLAY_BUTTON = 'bg-[var(--play-fill)]! text-white! hover:brightness-110 active:brightness-95 dark:text-white!'

interface NavItem {
  to: string
  label: string
  icon: LucideIcon
  match: (path: string) => boolean
}

const ITEMS: NavItem[] = [
  { to: '/play', label: 'Campaigns', icon: Gift, match: (p) => p === '/play' || p.startsWith('/play/campaigns') || p.startsWith('/play/new') },
  { to: '/play/plays', label: 'Plays', icon: Dices, match: (p) => p.startsWith('/play/plays') },
  { to: '/play/vouchers', label: 'Vouchers', icon: Ticket, match: (p) => p.startsWith('/play/vouchers') },
]

export function PlayNav({ className }: { className?: string }) {
  const { pathname } = useLocation()
  const ref = useRef<HTMLElement>(null)
  useEffect(() => {
    const nav = ref.current
    const active = nav?.querySelector<HTMLElement>('[aria-current="page"]')
    if (!nav || !active) return
    const left = active.offsetLeft - nav.offsetLeft
    if (left < nav.scrollLeft || left + active.offsetWidth > nav.scrollLeft + nav.clientWidth) nav.scrollLeft = Math.max(0, left - 16)
  }, [pathname])
  return (
    <nav
      ref={ref}
      aria-label="sola play"
      className={cn('-mb-px flex min-w-0 gap-3 overflow-x-auto border-b border-line [scrollbar-width:none] [&::-webkit-scrollbar]:hidden', className)}
    >
      {ITEMS.map((it) => {
        const Icon = it.icon
        const active = it.match(pathname)
        return (
          <Link
            key={it.to}
            to={it.to}
            aria-current={active ? 'page' : undefined}
            className={cn(
              'flex h-11 shrink-0 items-center gap-1.5 border-b-2 px-1 text-sm outline-none transition-colors duration-150',
              'focus-visible:rounded-t-sm focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-[var(--play-ink)]',
              active ? 'border-[var(--play-ink)] font-medium text-fg' : 'border-transparent text-fg-subtle hover:text-fg',
            )}
          >
            <Icon className="size-4" aria-hidden="true" strokeWidth={1.75} />
            {it.label}
          </Link>
        )
      })}
    </nav>
  )
}

export interface PlayPageProps {
  title: ReactNode
  description?: ReactNode
  actions?: ReactNode
  crumbs?: ReactNode
  meta?: ReactNode
  nav?: boolean
  width?: 'default' | 'wide' | 'narrow'
  children: ReactNode
}

/** Page frame for every play screen: product colour, header, area tabs. */
export function PlayPage({ title, description, actions, crumbs, meta, nav = true, width = 'wide', children }: PlayPageProps) {
  return (
    <div style={PLAY_STYLE} className="min-h-full">
      <PageContainer width={width}>
        <PageHeader
          title={title}
          description={description}
          // the header keeps actions on one unshrinkable row; cap it at the screen so buttons wrap on phones
          actions={actions ? <div className="flex max-w-[calc(100vw-2rem)] flex-wrap items-center gap-2">{actions}</div> : undefined}
          crumbs={crumbs}
          meta={meta}
          className="pb-4"
        >
          {nav ? <PlayNav /> : null}
        </PageHeader>
        <div className="flex flex-col gap-6">{children}</div>
      </PageContainer>
    </div>
  )
}

/** Breadcrumb back to the campaigns list. */
export function CampaignsCrumb({ children }: { children?: ReactNode }) {
  return (
    <>
      <Link to="/play" className="rounded-sm hover:text-fg focus-visible:outline-2 focus-visible:outline-offset-2">
        Games
      </Link>
      {children ? (
        <>
          <span aria-hidden="true">/</span>
          <span className="truncate text-fg-muted">{children}</span>
        </>
      ) : null}
    </>
  )
}
