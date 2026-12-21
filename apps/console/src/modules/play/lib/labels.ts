import {
  Ban,
  CalendarClock,
  CircleCheck,
  CircleDot,
  Clock,
  FilePen,
  Gift,
  PauseCircle,
  Percent,
  RotateCcw,
  Ticket,
  Truck,
  Banknote,
  type LucideIcon,
} from 'lucide-react'
import type { Tone } from '@owletly/ui'
import type { CampaignKind, CampaignPhase, ExclusionReason, PrizeType, VoucherStatus } from '@owletly/sdk/modules/play'

export interface StateMeta {
  label: string
  tone: Tone
  icon: LucideIcon
  hint?: string
}

/** The time-aware phase is what merchants care about ("is it running right now?"). */
export const PHASE: Record<CampaignPhase, StateMeta> = {
  draft: { label: 'Draft', tone: 'neutral', icon: FilePen, hint: 'Not started. Nobody can play yet.' },
  scheduled: { label: 'Scheduled', tone: 'info', icon: CalendarClock, hint: 'Started, but its window has not opened yet.' },
  live: { label: 'Running', tone: 'product', icon: CircleDot, hint: 'Customers with a link can play now.' },
  paused: { label: 'Paused', tone: 'degraded', icon: PauseCircle, hint: 'Nobody can play. Vouchers already won keep working.' },
  ended: { label: 'Ended', tone: 'neutral', icon: CircleCheck, hint: 'Finished. Vouchers already won keep working until they expire.' },
}

export const KIND: Record<CampaignKind, { label: string; short: string }> = {
  spin_wheel: { label: 'Spin the wheel', short: 'Wheel' },
  scratch_card: { label: 'Scratch card', short: 'Scratch card' },
}

export const PRIZE_TYPE: Record<PrizeType, { label: string; icon: LucideIcon; help: string }> = {
  percent_off: { label: 'Percent off', icon: Percent, help: 'A share of the order, with an optional cap.' },
  amount_off: { label: 'Amount off', icon: Banknote, help: 'A fixed amount off the order.' },
  free_delivery: { label: 'Free delivery', icon: Truck, help: 'The delivery charge is waived.' },
  gift_product: { label: 'Gift product', icon: Gift, help: 'A product added to the order at no charge.' },
  nothing: { label: 'Try again', icon: RotateCcw, help: 'No prize. Keeps the game honest and the budget safe.' },
}

export const VOUCHER_STATUS: Record<VoucherStatus, StateMeta> = {
  active: { label: 'Unused', tone: 'info', icon: Ticket, hint: 'Won and waiting to be used on an order.' },
  redeemed: { label: 'Used', tone: 'ok', icon: CircleCheck, hint: 'Applied to an order.' },
  expired: { label: 'Expired', tone: 'neutral', icon: Clock, hint: 'Not used before its expiry date.' },
  voided: { label: 'Cancelled', tone: 'neutral', icon: Ban, hint: 'Cancelled by staff or because the customer asked to be forgotten.' },
}

export const EXCLUSION: Record<ExclusionReason, string> = {
  zero_weight: 'chance set to zero',
  stock: 'none left',
  budget: 'over the campaign budget',
  daily_budget: 'over today’s budget',
}
