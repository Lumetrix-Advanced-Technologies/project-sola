import { useEffect, useRef, type CSSProperties, type ReactNode } from 'react'
import { Link, useLocation } from 'react-router'
import { ArrowLeft, type LucideIcon } from 'lucide-react'
import { PageContainer, PageHeader, cn } from '@owletly/ui'

/**
 * The frame the product areas share (play, live, stock, shield, payments, pulse and try; kb/architecture/compaction.md
 * §8.6): the area's tabs under the page header, in the area's colour, and the page body. Each area keeps its colour
 * tokens and its tabs; the classes that paint them are given here as literals, so Tailwind sees them.
 */

export interface AreaTab {
  to: string
  label: string
  icon: LucideIcon
  /** Active when the path matches; default: the tab's path or one under it. */
  match?: (path: string) => boolean
}

const isActive = (tab: AreaTab, pathname: string) => (tab.match ? tab.match(pathname) : pathname === tab.to || pathname.startsWith(`${tab.to}/`))

interface AreaTabsProps {
  items: AreaTab[]
  /** The nav landmark's name. */
  label: string
  /** The focus ring of a tab (`focus-visible:ring-[var(--play-ink)]`). */
  ring: string
  /** The active tab's underline (`border-product`). */
  underline: string
  /** Wider gaps and tighter tabs (stock, pulse, try), with the active tab's icon in this colour (`text-[var(--stock-ink)]`). */
  iconTone?: string
  /** Query string the tabs carry (pulse's shared date range). */
  search?: string
  className?: string
}

/** An area's own tabs (the sidebar lists one entry per area). Phones show three or four at a time: the current one is kept in view. */
export function AreaTabs({ items, label, ring, underline, iconTone, search = '', className }: AreaTabsProps) {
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
      aria-label={label}
      className={cn('-mb-px flex min-w-0 overflow-x-auto border-b border-line [scrollbar-width:none] [&::-webkit-scrollbar]:hidden', iconTone ? 'gap-4' : 'gap-3', className)}
    >
      {items.map((it) => {
        const Icon = it.icon
        const active = isActive(it, pathname)
        return (
          <Link
            key={it.to}
            to={`${it.to}${search}`}
            aria-current={active ? 'page' : undefined}
            className={cn(
              'flex h-11 shrink-0 items-center gap-1.5 border-b-2 text-sm outline-none transition-colors duration-150',
              iconTone ? 'px-0.5' : 'px-1',
              'focus-visible:rounded-t-sm focus-visible:ring-2 focus-visible:ring-inset',
              ring,
              active ? cn(underline, 'font-medium text-fg') : 'border-transparent text-fg-subtle hover:text-fg',
            )}
          >
            <Icon className={cn('size-4', active && iconTone)} aria-hidden="true" strokeWidth={1.75} />
            {it.label}
          </Link>
        )
      })}
    </nav>
  )
}

/**
 * An area's tabs as a bar of their own under the page header (crm, sales, books, developer), with room for controls
 * at its end. Underline in the product colour.
 */
export function AreaNav({ items, label, aside, className, linkClassName }: { items: AreaTab[]; label: string; aside?: ReactNode; className?: string; linkClassName?: string }) {
  const { pathname } = useLocation()
  return (
    <div className={cn('mb-6 flex min-w-0 items-center justify-between gap-3 border-b border-line', className)}>
      <nav aria-label={label} className="owletly-scroll -mb-px flex min-w-0 gap-5 overflow-x-auto">
        {items.map((it) => {
          const Icon = it.icon
          const active = isActive(it, pathname)
          return (
            <Link
              key={it.to}
              to={it.to}
              aria-current={active ? 'page' : undefined}
              className={cn(
                'flex h-11 shrink-0 items-center gap-1.5 border-b-2 text-sm outline-none transition-colors duration-150 focus-visible:text-fg',
                linkClassName,
                active ? 'border-product font-medium text-fg' : 'border-transparent text-fg-subtle hover:text-fg',
              )}
            >
              <Icon className="size-4" aria-hidden="true" />
              {it.label}
            </Link>
          )
        })}
      </nav>
      {aside ? <div className="flex shrink-0 items-center gap-2 pb-1">{aside}</div> : null}
    </div>
  )
}

/** A breadcrumb back to an area's list, then the page's own name. */
export function AreaCrumb({ to, label, children }: { to: string; label: string; children?: ReactNode }) {
  return (
    <>
      <Link to={to} className="rounded-sm hover:text-fg focus-visible:outline-2 focus-visible:outline-offset-2">
        {label}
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

/** The console's three back links: in a page header's crumbs, under connect's header, above a record page. */
const BACK_LOOK = {
  crumb: ['inline-flex items-center gap-1 rounded-sm outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-focus', 'size-3.5'],
  quiet: ['inline-flex items-center gap-1 text-sm text-fg-subtle outline-none hover:text-fg focus-visible:rounded-xs focus-visible:ring-2 focus-visible:ring-focus', 'size-3.5'],
  record: ['inline-flex items-center gap-1.5 rounded-sm text-sm text-fg-subtle outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-focus', 'size-4'],
} as const

/** "← Orders": the link back to where a page belongs. */
export function BackLink({ to, look = 'crumb', children }: { to: string; look?: keyof typeof BACK_LOOK; children: ReactNode }) {
  const [className, icon] = BACK_LOOK[look]
  return (
    <Link to={to} className={className}>
      <ArrowLeft className={icon} aria-hidden="true" />
      {children}
    </Link>
  )
}

/** What a page of an area gives its frame. */
export interface AreaPageProps {
  title: ReactNode
  description?: ReactNode
  actions?: ReactNode
  crumbs?: ReactNode
  meta?: ReactNode
  /** Hide the area tabs (focused detail pages). */
  nav?: boolean
  width?: 'default' | 'wide' | 'narrow'
  children: ReactNode
}

interface AreaFrameProps extends Omit<AreaPageProps, 'nav'> {
  /** The area's colour tokens (shell/productStyle.ts and its own). */
  style: CSSProperties
  className?: string
  /** The area's tabs, or null. */
  tabs: ReactNode
  /** Wrap the actions so a long row wraps on phones (the header keeps them on one unshrinkable row). */
  wrapActions?: boolean
  /** A filter row directly under the tabs (scopes everything below it). */
  filters?: ReactNode
  /** Rendered before the page (an area's own <style>). */
  before?: ReactNode
}

/**
 * Page frame of an area screen: product colour, header, tabs, the filter row and the body. Wide tables position their
 * own scroller (DataTable does; hand-made tables add `relative`), so `sr-only` text stays clipped by it on phones
 * without a frame-wide `.owletly-scroll` rule, which used to pull Menu and picker popups into the flow (BUG-0717).
 */
export function AreaFrame({ style, className, tabs, wrapActions, filters, before, width = 'wide', actions, children, ...header }: AreaFrameProps) {
  return (
    <div style={style} className={cn('min-h-full', className)}>
      {before}
      <PageContainer width={width}>
        <PageHeader
          {...header}
          actions={actions && wrapActions ? <div className="flex max-w-[calc(100vw-2rem)] flex-wrap items-center gap-2">{actions}</div> : actions}
          className="pb-4"
        >
          {tabs}
        </PageHeader>
        {filters ? <div className="-mt-1 mb-5 flex flex-wrap items-center gap-x-3 gap-y-2">{filters}</div> : null}
        <div className="flex flex-col gap-6">{children}</div>
      </PageContainer>
    </div>
  )
}
