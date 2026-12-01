import { useEffect, useRef, type CSSProperties, type ReactNode } from 'react'
import { Link, useLocation } from 'react-router'
import { ListChecks, Radio, type LucideIcon } from 'lucide-react'
import { PageContainer, PageHeader, PRODUCTS, cn } from '@sola/ui'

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
  '--product': PRODUCTS.live.color,
  '--color-product': PRODUCTS.live.color,
  '--color-product-soft': `color-mix(in oklab, ${PRODUCTS.live.color} 12%, transparent)`,
  '--live-ink': 'color-mix(in oklab, var(--color-product) 75%, var(--color-fg))',
  '--live-mark': 'var(--color-product)',
  '--live-fill': 'color-mix(in oklab, var(--color-p-live) 80%, var(--color-ink))',
  /** Shared names for components used by both live and play screens (ProductSearch). */
  '--area-ink': 'var(--live-ink)',
} as CSSProperties

/** Classes for the one product-coloured primary action on a live screen (Go live). */
export const LIVE_BUTTON = 'bg-[var(--live-fill)]! text-white! hover:brightness-110 active:brightness-95 dark:text-white!'

interface NavItem {
  to: string
  label: string
  icon: LucideIcon
  match: (path: string) => boolean
}

const ITEMS: NavItem[] = [
  { to: '/live', label: 'Sessions', icon: Radio, match: (p) => p === '/live' || p.startsWith('/live/sessions') || p.startsWith('/live/new') },
  { to: '/live/claims', label: 'Held stock', icon: ListChecks, match: (p) => p.startsWith('/live/claims') },
]

export function LiveNav({ className }: { className?: string }) {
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
      aria-label="sola live"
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
              'focus-visible:rounded-t-sm focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-[var(--live-ink)]',
              active ? 'border-product font-medium text-fg' : 'border-transparent text-fg-subtle hover:text-fg',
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

export interface LivePageProps {
  title: ReactNode
  description?: ReactNode
  actions?: ReactNode
  crumbs?: ReactNode
  meta?: ReactNode
  nav?: boolean
  width?: 'default' | 'wide' | 'narrow'
  children: ReactNode
}

/**
 * The one orchestrated motion on live screens: a new comment or hold arrives with a short product-tinted wash
 * that fades to the surface. Off under reduced motion (the row is simply there).
 */
const LIVE_CSS = `
@keyframes sola-live-arrive {
  from { background-color: color-mix(in oklab, var(--color-product) 16%, transparent); }
  to { background-color: transparent; }
}
.live-arrive { animation: sola-live-arrive 2.4s cubic-bezier(0.2, 0, 0, 1); }
@media (prefers-reduced-motion: reduce) { .live-arrive { animation: none; } }
`

export function LiveStyles() {
  return <style>{LIVE_CSS}</style>
}

/** Page frame for every live screen: product colour, header, area tabs. */
export function LivePage({ title, description, actions, crumbs, meta, nav = true, width = 'wide', children }: LivePageProps) {
  return (
    <div style={LIVE_STYLE} className="min-h-full [&_.sola-scroll]:relative">
      <LiveStyles />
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
          {nav ? <LiveNav /> : null}
        </PageHeader>
        <div className="flex flex-col gap-6">{children}</div>
      </PageContainer>
    </div>
  )
}

/** Breadcrumb back to the sessions list. */
export function SessionsCrumb({ children }: { children?: ReactNode }) {
  return (
    <>
      <Link to="/live" className="rounded-sm hover:text-fg focus-visible:outline-2 focus-visible:outline-offset-2">
        Live sessions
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
