import { useEffect, useRef, type CSSProperties, type ReactNode } from 'react'
import { Link, useLocation } from 'react-router'
import { FlaskConical, Gauge, ListChecks, PhoneCall, ShieldAlert, Target, Truck, type LucideIcon } from 'lucide-react'
import { PageContainer, PageHeader, cn } from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import { useWorkspaceFigures } from './WorkspaceFigures'

/**
 * Product colour for every shield screen. `--color-product` is re-declared here as well as `--product`: the
 * theme variable is computed on :root, so setting only `--product` on a descendant would not reach the
 * `*-product` utilities. `--shield-ink` is a text-safe, theme-aware shield blue built from tokens
 * (product mixed toward the text colour: 7.6:1 on cream, 5.1:1 on the darkest dark surface).
 */
export const SHIELD_STYLE = {
  // theme-aware owletly product accent (owl / mark colour, text-safe ink), shell/productStyle.ts
  ...productStyle('erp'),
  '--shield-ink': 'var(--color-p-erp-text)',
  '--shield-mark': 'color-mix(in oklab, var(--color-product) 85%, var(--color-fg))',
} as CSSProperties

interface NavItem {
  to: string
  label: string
  icon: LucideIcon
  match: (path: string) => boolean
  /** Only for members who reach every branch: the tab shows workspace-wide figures (BUG-1502). */
  workspace?: boolean
}

const ITEMS: NavItem[] = [
  { to: '/shield', label: 'Overview', icon: Gauge, match: (p) => p === '/shield' },
  { to: '/shield/assessments', label: 'Assessments', icon: ListChecks, match: (p) => p.startsWith('/shield/assessments') || p.startsWith('/shield/orders') },
  { to: '/shield/verification', label: 'Verification', icon: PhoneCall, match: (p) => p.startsWith('/shield/verification') },
  { to: '/shield/dispatch', label: 'Dispatch', icon: Truck, match: (p) => p.startsWith('/shield/dispatch') },
  { to: '/shield/reports', label: 'Reports', icon: ShieldAlert, match: (p) => p.startsWith('/shield/reports') },
  { to: '/shield/simulate', label: 'What-if', icon: FlaskConical, match: (p) => p.startsWith('/shield/simulate') },
  { to: '/shield/calibration', label: 'Calibration', icon: Target, match: (p) => p.startsWith('/shield/calibration'), workspace: true },
]

/** The shield area's own tabs (the sidebar lists one "Order risk" entry, like the other product areas). */
export function ShieldNav({ className }: { className?: string }) {
  const { pathname } = useLocation()
  const figures = useWorkspaceFigures()
  const items = ITEMS.filter((it) => !it.workspace || figures.allowed || !figures.ready)
  const ref = useRef<HTMLElement>(null)
  // phones show three or four tabs at a time: keep the current one in view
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
      aria-label="Order risk"
      className={cn('-mb-px flex min-w-0 gap-3 overflow-x-auto border-b border-line [scrollbar-width:none] [&::-webkit-scrollbar]:hidden', className)}
    >
      {items.map((it) => {
        const Icon = it.icon
        const active = it.match(pathname)
        return (
          <Link
            key={it.to}
            to={it.to}
            aria-current={active ? 'page' : undefined}
            className={cn(
              'flex h-11 shrink-0 items-center gap-1.5 border-b-2 px-1 text-sm outline-none transition-colors duration-150',
              'focus-visible:rounded-t-sm focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-[var(--shield-ink)]',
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

export interface ShieldPageProps {
  title: ReactNode
  description?: ReactNode
  actions?: ReactNode
  crumbs?: ReactNode
  meta?: ReactNode
  /** Hide the area tabs (focused detail pages keep them; nothing else does). */
  nav?: boolean
  width?: 'default' | 'wide' | 'narrow'
  children: ReactNode
}

/**
 * Page frame for every shield screen: product colour, header, area tabs. Wide tables position their own scroller (DataTable does; hand-made tables add `relative`), so `sr-only` text stays
 * clipped by it on phones without a frame-wide `.owletly-scroll` rule, which used to pull Menu and picker popups into the flow (BUG-0717).
 */
export function ShieldPage({ title, description, actions, crumbs, meta, nav = true, width = 'wide', children }: ShieldPageProps) {
  return (
    <div style={SHIELD_STYLE} className="min-h-full">
      <PageContainer width={width}>
        <PageHeader title={title} description={description} actions={actions} crumbs={crumbs} meta={meta} className="pb-4">
          {nav ? <ShieldNav /> : null}
        </PageHeader>
        <div className="flex flex-col gap-6">{children}</div>
      </PageContainer>
    </div>
  )
}
