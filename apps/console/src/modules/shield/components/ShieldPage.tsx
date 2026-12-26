import type { CSSProperties } from 'react'
import { FlaskConical, Gauge, ListChecks, PhoneCall, ShieldAlert, Target, Truck } from 'lucide-react'
import { AreaFrame, AreaTabs, type AreaPageProps, type AreaTab } from '../../../shell/AreaFrame'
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

/** `workspace`: only for members who reach every branch, the tab shows workspace-wide figures (BUG-1502). */
const ITEMS: (AreaTab & { workspace?: boolean })[] = [
  { to: '/shield', label: 'Overview', icon: Gauge, match: (p) => p === '/shield' },
  { to: '/shield/assessments', label: 'Assessments', icon: ListChecks, match: (p) => p.startsWith('/shield/assessments') || p.startsWith('/shield/orders') },
  { to: '/shield/verification', label: 'Verification', icon: PhoneCall, match: (p) => p.startsWith('/shield/verification') },
  { to: '/shield/dispatch', label: 'Dispatch', icon: Truck, match: (p) => p.startsWith('/shield/dispatch') },
  { to: '/shield/reports', label: 'Reports', icon: ShieldAlert, match: (p) => p.startsWith('/shield/reports') },
  { to: '/shield/simulate', label: 'What-if', icon: FlaskConical, match: (p) => p.startsWith('/shield/simulate') },
  { to: '/shield/calibration', label: 'Calibration', icon: Target, match: (p) => p.startsWith('/shield/calibration'), workspace: true },
]

/** The shield area's own tabs (the sidebar lists one "Order risk" entry, like the other product areas). */
function ShieldNav() {
  const figures = useWorkspaceFigures()
  const items = ITEMS.filter((it) => !it.workspace || figures.allowed || !figures.ready)
  return <AreaTabs items={items} label="Order risk" ring="focus-visible:ring-[var(--shield-ink)]" underline="border-product" />
}

/** Page frame for every shield screen: product colour, header, area tabs (`nav={false}`: focused detail pages). */
export function ShieldPage({ nav = true, ...page }: AreaPageProps) {
  return <AreaFrame style={SHIELD_STYLE} tabs={nav ? <ShieldNav /> : null} {...page} />
}
