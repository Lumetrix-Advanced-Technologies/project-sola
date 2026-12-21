import { useEffect, useRef, type CSSProperties, type ReactNode } from 'react'
import { Link, useLocation } from 'react-router'
import { ArrowLeftRight, Gauge, Landmark, PlugZap, Scale, type LucideIcon } from 'lucide-react'
import { PageContainer, PageHeader, cn } from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'

/**
 * payments belongs to the parent owletly family (brand §8.4: platform screens use the parent orange through the
 * accent tokens). `--product` is set so `*-product` utilities and the empty-state dot follow it.
 */
export const PAYMENTS_STYLE = {
  // theme-aware owletly product accent (owl / mark colour, text-safe ink), shell/productStyle.ts
  ...productStyle('platform'),
} as CSSProperties

interface NavItem {
  to: string
  label: string
  icon: LucideIcon
  match: (path: string) => boolean
}

const ITEMS: NavItem[] = [
  { to: '/payments', label: 'Overview', icon: Gauge, match: (p) => p === '/payments' },
  { to: '/payments/transactions', label: 'Transactions', icon: ArrowLeftRight, match: (p) => p.startsWith('/payments/transactions') },
  { to: '/payments/providers', label: 'Providers', icon: PlugZap, match: (p) => p.startsWith('/payments/providers') },
  { to: '/payments/settlements', label: 'Settlements', icon: Landmark, match: (p) => p.startsWith('/payments/settlements') },
  { to: '/payments/disputes', label: 'Disputes', icon: Scale, match: (p) => p.startsWith('/payments/disputes') },
]

/** The payments area's own tabs (the sidebar lists one "Payments" entry). */
export function PaymentsNav() {
  const { pathname } = useLocation()
  const ref = useRef<HTMLElement>(null)
  // phones show three tabs at a time: keep the current one in view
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
      aria-label="Online payments"
      className="-mb-px flex min-w-0 gap-3 overflow-x-auto border-b border-line [scrollbar-width:none] [&::-webkit-scrollbar]:hidden"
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
              'focus-visible:rounded-t-sm focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-focus',
              active ? 'border-accent font-medium text-fg' : 'border-transparent text-fg-subtle hover:text-fg',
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

export interface PaymentsPageProps {
  title: ReactNode
  description?: ReactNode
  actions?: ReactNode
  crumbs?: ReactNode
  meta?: ReactNode
  nav?: boolean
  width?: 'default' | 'wide' | 'narrow'
  children: ReactNode
}

/** Page frame for every payments screen: header, area tabs, a positioned scroller (sr-only text stays clipped). */
export function PaymentsPage({ title, description, actions, crumbs, meta, nav = true, width = 'default', children }: PaymentsPageProps) {
  return (
    <div style={PAYMENTS_STYLE} className="min-h-full [&_.owletly-scroll]:relative">
      <PageContainer width={width}>
        <PageHeader title={title} description={description} actions={actions} crumbs={crumbs} meta={meta} className="pb-4">
          {nav ? <PaymentsNav /> : null}
        </PageHeader>
        <div className="flex flex-col gap-6">{children}</div>
      </PageContainer>
    </div>
  )
}
