import type { HTMLAttributes, ReactNode } from 'react'
import {
  Ban,
  CircleCheck,
  CircleDashed,
  CircleX,
  FilePen,
  Info,
  PackageCheck,
  PhoneCall,
  ShieldQuestion,
  TriangleAlert,
  Truck,
  Undo2,
  Wallet,
  type LucideIcon,
} from 'lucide-react'
import { cn } from '../lib/cn'

export type Tone = 'neutral' | 'accent' | 'ok' | 'degraded' | 'down' | 'info' | 'product'

const TONE: Record<Tone, string> = {
  neutral: 'bg-fg/6 text-fg-muted',
  accent: 'bg-accent-soft text-accent-strong',
  ok: 'bg-ok/12 text-ok',
  degraded: 'bg-degraded/12 text-degraded',
  down: 'bg-down/12 text-down',
  info: 'bg-info/12 text-info',
  product: 'bg-product-soft text-fg',
}

export interface BadgeProps extends HTMLAttributes<HTMLSpanElement> {
  tone?: Tone
  icon?: ReactNode
  /**
   * Added after the badge's own classes, never merged with them (see `cn`): the badge is always `inline-flex`, so hide
   * it with a wrapper (`<span className="hidden sm:inline-flex">`), not with `hidden` here (BUG-0270).
   */
  className?: string
}

export function Badge({ tone = 'neutral', icon, className, children, ...rest }: BadgeProps) {
  return (
    <span
      className={cn(
        'inline-flex h-5 shrink-0 items-center gap-1 whitespace-nowrap rounded-sm px-1.5 text-2xs font-medium [&_svg]:size-3',
        TONE[tone],
        className,
      )}
      {...rest}
    >
      {icon}
      {children}
    </span>
  )
}

// ───────────────────────── Health status ─────────────────────────

export type HealthStatus = 'ok' | 'degraded' | 'down' | 'neutral' | 'info' | 'unknown'

const HEALTH: Record<HealthStatus, { tone: Tone; icon: LucideIcon; label: string }> = {
  ok: { tone: 'ok', icon: CircleCheck, label: 'Healthy' },
  degraded: { tone: 'degraded', icon: TriangleAlert, label: 'Degraded' },
  down: { tone: 'down', icon: CircleX, label: 'Down' },
  neutral: { tone: 'neutral', icon: CircleDashed, label: 'Idle' },
  info: { tone: 'info', icon: Info, label: 'Info' },
  unknown: { tone: 'neutral', icon: CircleDashed, label: 'Unknown' },
}

export interface StatusPillProps extends Omit<HTMLAttributes<HTMLSpanElement>, 'children'> {
  status: HealthStatus
  /** Override the default label ("Healthy", "Degraded", …). */
  label?: ReactNode
}

/** Status with icon + label — never colour alone. */
export function StatusPill({ status, label, ...rest }: StatusPillProps) {
  const s = HEALTH[status] ?? HEALTH.unknown
  const Icon = s.icon
  return (
    <Badge tone={s.tone} icon={<Icon aria-hidden="true" />} {...rest}>
      {label ?? s.label}
    </Badge>
  )
}

// ───────────────────────── Order status (contract §7) ─────────────────────────

export type OrderStatus =
  | 'draft'
  | 'pending_verification'
  | 'voice_confirming'
  | 'advance_required'
  | 'ready_for_dispatch'
  | 'dispatched'
  | 'delivered'
  | 'refused'
  | 'returned'
  | 'cancelled'

export const ORDER_STATUS: Record<OrderStatus, { tone: Tone; icon: LucideIcon; label: string }> = {
  draft: { tone: 'neutral', icon: FilePen, label: 'Draft' },
  pending_verification: { tone: 'info', icon: ShieldQuestion, label: 'Verifying' },
  voice_confirming: { tone: 'info', icon: PhoneCall, label: 'Confirming by call' },
  advance_required: { tone: 'degraded', icon: Wallet, label: 'Advance required' },
  ready_for_dispatch: { tone: 'accent', icon: PackageCheck, label: 'Ready to ship' },
  dispatched: { tone: 'info', icon: Truck, label: 'Dispatched' },
  delivered: { tone: 'ok', icon: CircleCheck, label: 'Delivered' },
  refused: { tone: 'down', icon: Ban, label: 'Refused' },
  returned: { tone: 'degraded', icon: Undo2, label: 'Returned' },
  cancelled: { tone: 'neutral', icon: CircleX, label: 'Cancelled' },
}

export interface OrderStatusPillProps extends Omit<HTMLAttributes<HTMLSpanElement>, 'children'> {
  status: OrderStatus | (string & {})
}

export function OrderStatusPill({ status, ...rest }: OrderStatusPillProps) {
  const s = ORDER_STATUS[status as OrderStatus]
  if (!s) return <Badge {...rest}>{status.replace(/_/g, ' ')}</Badge>
  const Icon = s.icon
  return (
    <Badge tone={s.tone} icon={<Icon aria-hidden="true" />} {...rest}>
      {s.label}
    </Badge>
  )
}
