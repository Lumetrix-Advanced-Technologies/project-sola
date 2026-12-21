import {
  Ban,
  CalendarClock,
  CircleCheck,
  CircleDashed,
  CircleSlash,
  CircleX,
  Clock,
  Copy,
  EyeOff,
  Hourglass,
  Lock,
  MessageCircle,
  PackageX,
  Radio,
  Ruler,
  SearchX,
  ShoppingBag,
  Undo2,
  type LucideIcon,
} from 'lucide-react'
import type { Tone } from '@owletly/ui'
import type { LiveClaimStatus, LiveCommentAction, LivePlatform, LiveReplyStatus, LiveSessionStatus } from '@owletly/sdk/modules/live'

export interface StateMeta {
  label: string
  tone: Tone
  icon: LucideIcon
  /** One sentence for tooltips and screen readers. */
  hint?: string
}

export const SESSION_STATUS: Record<LiveSessionStatus, StateMeta> = {
  scheduled: { label: 'Scheduled', tone: 'neutral', icon: CalendarClock, hint: 'Not started. Comments are not processed until you go live.' },
  live: { label: 'Live', tone: 'product', icon: Radio, hint: 'Comments are parsed and stock is held as they arrive.' },
  ended: { label: 'Ended', tone: 'neutral', icon: CircleCheck, hint: 'Finished. The numbers are frozen as a record.' },
}

/** What live did with a comment. Words first; the tone only supports them. */
export const COMMENT_ACTION: Record<LiveCommentAction, StateMeta> = {
  pending: { label: 'Reading', tone: 'neutral', icon: Hourglass, hint: 'Waiting for the worker to parse this comment.' },
  none: { label: 'No action', tone: 'neutral', icon: MessageCircle, hint: 'Not a claim. Nothing was held.' },
  claimed: { label: 'Held', tone: 'ok', icon: Lock, hint: 'Stock is held and a private checkout link was sent.' },
  duplicate: { label: 'Already held', tone: 'info', icon: Copy, hint: 'This viewer already holds this product. The link was sent again.' },
  out_of_stock: { label: 'Sold out', tone: 'degraded', icon: PackageX, hint: 'Not enough stock to hold.' },
  unknown_code: { label: 'Unknown code', tone: 'degraded', icon: SearchX, hint: 'The code is not featured and not in the catalog.' },
  needs_variant: { label: 'Needs size', tone: 'degraded', icon: Ruler, hint: 'The product has sizes or colours and the comment did not pick one.' },
  ignored: { label: 'Ignored', tone: 'neutral', icon: EyeOff, hint: 'Not processed (see the reason).' },
}

export const CLAIM_STATUS: Record<LiveClaimStatus, StateMeta> = {
  locked: { label: 'Held', tone: 'info', icon: Lock, hint: 'Stock is held until the timer runs out.' },
  ordered: { label: 'Ordered', tone: 'ok', icon: ShoppingBag, hint: 'The viewer placed the order. The stock stays with it.' },
  expired: { label: 'Expired', tone: 'neutral', icon: Clock, hint: 'The timer ran out. The stock went back on sale.' },
  released: { label: 'Released', tone: 'neutral', icon: Undo2, hint: 'Released early. The stock went back on sale.' },
  cancelled: { label: 'Cancelled', tone: 'neutral', icon: CircleX, hint: 'The order was cancelled.' },
}

export const REPLY_STATUS: Record<LiveReplyStatus, StateMeta> = {
  none: { label: 'No reply', tone: 'neutral', icon: CircleDashed },
  pending: { label: 'Reply queued', tone: 'neutral', icon: Hourglass },
  sent: { label: 'Replied', tone: 'ok', icon: CircleCheck },
  failed: { label: 'Reply failed', tone: 'down', icon: CircleX },
  skipped: { label: 'Reply skipped', tone: 'neutral', icon: CircleSlash },
  unsupported: { label: 'Reply unsupported', tone: 'neutral', icon: Ban },
}

export const PLATFORM_LABEL: Record<LivePlatform, string> = { facebook: 'Facebook', instagram: 'Instagram' }

/** action_reason / release_reason codes → plain words (claims.go). Unknown codes are humanised. */
const REASON: Record<string, string> = {
  not_a_claim: 'Just chatting',
  price_question: 'Price question, answered',
  price_question_no_product: 'Price question, no product on screen',
  price_question_unknown_code: 'Price question about an unknown code',
  session_not_live: 'Session was not live',
  auto_claim_off: 'Auto-hold is off: hold it by hand',
  contact_blocked: 'Blocked customer',
  no_current_product: 'No code and no product on screen',
  code_not_found: 'Code not found',
  inactive: 'Product is not for sale',
  all_variants_sold_out: 'Every size is sold out',
  variant_ambiguous: 'Several sizes match',
  variant_not_found: 'That size or colour does not exist',
  pre_order: 'Pre-order only',
  not_sellable: 'Not sellable now',
  insufficient_stock: 'Not enough stock',
  max_per_customer: 'Per-customer limit reached',
  qty_capped: 'Fewer units than asked (limit)',
  partial: 'Fewer units than asked (stock)',
  already_locked: 'Already held by this viewer',
  already_ordered: 'Already ordered by this viewer',
  ttl_elapsed: 'Timer ran out',
  released_by_staff: 'Released by staff',
  session_ended: 'Session ended',
  stock: 'Released by Stock',
}

export function reasonLabel(code: string | null | undefined): string {
  if (!code) return ''
  if (REASON[code]) return REASON[code]!
  const s = code.replace(/_/g, ' ')
  return s.charAt(0).toUpperCase() + s.slice(1)
}
