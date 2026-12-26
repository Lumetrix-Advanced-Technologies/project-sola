import type { CSSProperties } from 'react'
import { ArrowLeftRight, Gauge, Landmark, PlugZap, Scale } from 'lucide-react'
import { AreaFrame, AreaTabs, type AreaPageProps, type AreaTab } from '../../../shell/AreaFrame'
import { productStyle } from '../../../shell/productStyle'

/**
 * payments belongs to the parent owletly family (brand §8.4: platform screens use the parent orange through the
 * accent tokens). `--product` is set so `*-product` utilities and the empty-state dot follow it.
 */
export const PAYMENTS_STYLE = {
  // theme-aware owletly product accent (owl / mark colour, text-safe ink), shell/productStyle.ts
  ...productStyle('platform'),
} as CSSProperties

const ITEMS: AreaTab[] = [
  { to: '/payments', label: 'Overview', icon: Gauge, match: (p) => p === '/payments' },
  { to: '/payments/transactions', label: 'Transactions', icon: ArrowLeftRight, match: (p) => p.startsWith('/payments/transactions') },
  { to: '/payments/providers', label: 'Providers', icon: PlugZap, match: (p) => p.startsWith('/payments/providers') },
  { to: '/payments/settlements', label: 'Settlements', icon: Landmark, match: (p) => p.startsWith('/payments/settlements') },
  { to: '/payments/disputes', label: 'Disputes', icon: Scale, match: (p) => p.startsWith('/payments/disputes') },
]

/** Page frame for every payments screen: header, the area's own tabs (the sidebar lists one "Payments" entry). */
export function PaymentsPage({ nav = true, width = 'default', ...page }: AreaPageProps) {
  const tabs = nav ? <AreaTabs items={ITEMS} label="Online payments" ring="focus-visible:ring-focus" underline="border-accent" /> : null
  return <AreaFrame style={PAYMENTS_STYLE} tabs={tabs} width={width} {...page} />
}
