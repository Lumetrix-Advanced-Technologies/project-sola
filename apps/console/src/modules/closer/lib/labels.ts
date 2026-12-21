import { conversationLabel, type ConversationBilledType } from '@owletly/sdk/modules/billing'
import type {
  BroadcastStatus,
  CloserChannel,
  Conversation,
  ConversationOutcome,
  ConversationStage,
  HandoffReason,
  Intent,
  Message,
  MessageFlag,
  RecipientStatus,
} from '@owletly/sdk/modules/closer'
import type { Tone } from '@owletly/ui'

/** Merchant-facing names. Keep them short: they sit in dense list rows. */
export const CHANNEL_LABEL: Record<CloserChannel, string> = {
  messenger: 'Messenger',
  instagram: 'Instagram',
  whatsapp: 'WhatsApp',
}

/** The stage machine in the order a sale moves through it (support and handoff sit outside the line). */
export const SALE_PATH: ConversationStage[] = ['browsing', 'quoting', 'collecting_details', 'checkout_sent', 'ordered']

export const STAGE_LABEL: Record<ConversationStage, string> = {
  browsing: 'Browsing',
  quoting: 'Quoting',
  collecting_details: 'Collecting details',
  awaiting_confirmation: 'Awaiting confirmation',
  checkout_sent: 'Checkout sent',
  ordered: 'Ordered',
  support: 'After-sale support',
  handoff: 'Needs a human',
}

export const STAGE_TONE: Record<ConversationStage, Tone> = {
  browsing: 'neutral',
  quoting: 'neutral',
  collecting_details: 'info',
  awaiting_confirmation: 'info',
  checkout_sent: 'accent',
  ordered: 'ok',
  support: 'neutral',
  handoff: 'degraded',
}

export const INTENT_LABEL: Record<Intent, string> = {
  greeting: 'Greeting',
  product_inquiry: 'Product question',
  price_inquiry: 'Price question',
  availability: 'Stock question',
  order_intent: 'Wants to order',
  provide_phone: 'Gave phone',
  provide_address: 'Gave address',
  confirm_order: 'Confirmed order',
  cancel_order: 'Wants to cancel',
  order_status: 'Order status',
  complaint: 'Complaint',
  human_handoff: 'Asked for a person',
  smalltalk: 'Small talk',
  unknown: 'Not understood',
}

export function intentLabel(intent: string | null | undefined): string {
  if (!intent) return '—'
  return INTENT_LABEL[intent as Intent] ?? humanize(intent)
}

/** bn / en / banglish, plus whatever else the brain reports. */
export function languageLabel(lang: string | null | undefined): string {
  switch (lang) {
    case 'bn':
      return 'Bengali'
    case 'en':
      return 'English'
    case 'banglish':
      return 'Banglish'
    case '':
    case null:
    case undefined:
      return '—'
    default:
      return lang
  }
}

export const HANDOFF_LABEL: Record<HandoffReason, string> = {
  low_confidence: 'The agent was unsure',
  customer_request: 'Customer asked for a person',
  complaint: 'Complaint',
  policy: 'Store rule',
  manual: 'Taken over by the team',
}

export const OUTCOME_LABEL: Record<ConversationOutcome, string> = {
  ordered: 'Ordered',
  abandoned: 'Abandoned',
  resolved: 'Resolved',
  handed_off: 'Handed off',
}

const FLAG_LABEL: Record<string, string> = {
  stt_unavailable: 'Voice note not transcribed',
  transcribed: 'Voice note transcribed',
  image_unmatched: 'Photo not matched',
  guardrail_fallback: 'Safe template sent',
  brain_fallback: 'Local fallback reply',
  rate_limited: 'Rate limited',
  autopilot_off: 'AI was off',
  outside_business_hours: 'Outside business hours',
  reprocessed: 'Reprocessed',
  erased: 'Erased',
  auto_reply: 'Auto-reply conversation',
  ai_chat: 'AI chat conversation',
  ai_chat_upgrade: 'Upgraded to AI chat',
  tokens_exhausted: 'Holding reply: no tokens left',
}

export function flagLabel(flag: MessageFlag): string {
  return FLAG_LABEL[flag] ?? humanize(flag)
}

// ── what a customer conversation was charged as (founders, 2026-12-12) ────────────────────────────────────────────────
//
// A customer conversation is one customer, up to 24 hours or 20 replies. It is charged as an AUTO-REPLY when only rules
// and templates answered it and as an AI CHAT as soon as an AI model wrote a reply: the highest type used, never both.
// The inbox labels each conversation "Auto-reply" or "AI chat" (the SDK's labels, the same as the billing statement), so
// the seller sees what they paid for. No price here: the inbox is read by roles without billing.

/** The flags billing sets on the agent's replies: the reply that opened a conversation, an upgrade, a holding reply. */
export const BILLING_FLAGS: readonly string[] = ['auto_reply', 'ai_chat', 'ai_chat_upgrade', 'tokens_exhausted']

/** "Auto-reply" or "AI chat" for a conversation charged as one, else undefined (never metered). */
export function billedTypeLabel(c: Pick<Conversation, 'billed_type'>): string | undefined {
  return conversationLabel(c.billed_type)
}

/** Why a conversation carries its label, in a sentence (tooltips and screen readers). */
export function billedTypeHint(type: ConversationBilledType): string {
  return type === 'ai_chat'
    ? 'Charged as an AI chat: the AI wrote at least one reply in this customer conversation (one customer, up to 24 hours or 20 replies).'
    : 'Charged as an auto-reply: only rules and templates answered this customer conversation (one customer, up to 24 hours or 20 replies), no AI model.'
}

/** The billing flags of one of the agent's replies, in the order they are shown. */
export function billingFlags(m: Pick<Message, 'direction' | 'flags'>): MessageFlag[] {
  if (m.direction !== 'out') return []
  return (m.flags ?? []).filter((f) => BILLING_FLAGS.includes(f))
}

const BILLING_FLAG_HINT: Record<string, string> = {
  auto_reply: 'This reply opened a customer conversation answered by rules and templates: it is charged as an auto-reply.',
  ai_chat: 'This reply opened a customer conversation the AI answered: it is charged as an AI chat.',
  ai_chat_upgrade: 'The AI replied in a conversation that began as an auto-reply: it is now an AI chat, and only the difference is charged.',
  tokens_exhausted: 'Your action tokens ran out: the customer got a short holding reply and the chat waits for your team. Nothing was charged.',
}

export function billingFlagHint(flag: MessageFlag): string {
  return BILLING_FLAG_HINT[flag] ?? flagLabel(flag)
}

/** Why the agent did not answer a sandbox turn (TurnResult.skipped). */
export function skippedLabel(reason: string): string {
  switch (reason) {
    case 'autopilot_off':
      return 'The AI is off for this conversation (a person took over).'
    case 'autopilot_paused':
      return 'The AI is paused for the whole workspace.'
    case 'autopilot_flag_off':
      return 'The autopilot switch is off for this workspace.'
    case 'rate_limited':
      return 'Too many messages in a minute. The agent waits before answering again.'
    case 'already_answered':
    case 'duplicate':
      return 'This message was already answered.'
    case 'preempted':
      return 'A newer message arrived first; the agent answered that one.'
    default:
      return humanize(reason)
  }
}

export const BROADCAST_STATUS: Record<BroadcastStatus, { label: string; tone: Tone }> = {
  draft: { label: 'Draft', tone: 'neutral' },
  scheduled: { label: 'Scheduled', tone: 'info' },
  sending: { label: 'Sending', tone: 'accent' },
  sent: { label: 'Sent', tone: 'ok' },
  cancelled: { label: 'Cancelled', tone: 'neutral' },
  failed: { label: 'Failed', tone: 'down' },
}

export const RECIPIENT_STATUS: Record<RecipientStatus, { label: string; tone: Tone }> = {
  pending: { label: 'Waiting', tone: 'neutral' },
  sent: { label: 'Sent', tone: 'ok' },
  failed: { label: 'Failed', tone: 'down' },
  skipped: { label: 'Skipped', tone: 'degraded' },
}

const SKIP_REASON: Record<string, string> = {
  no_opt_in: 'Has not opted in to offers',
  blocked: 'Blocked by the store',
  no_identity: 'No chat account on file',
  outside_window: 'Last message older than 24 hours',
  contact_not_found: 'Contact no longer exists',
  no_template_for_channel: 'WhatsApp needs an approved template',
  crm_unavailable: 'Contacts were unavailable',
}

export function skipReasonLabel(code: string | null | undefined): string {
  if (!code) return '—'
  return SKIP_REASON[code] ?? humanize(code)
}

/** Catalog price rules (stock QuotePrice): "base" | "season" | "off_season" | "pre_order" | "event:<code>". */
export function priceRuleLabel(rule: string | null | undefined): { label: string; seasonal: boolean } | null {
  if (!rule) return null
  if (rule === 'base') return { label: 'Regular price', seasonal: false }
  if (rule === 'season') return { label: 'In-season price', seasonal: true }
  if (rule === 'off_season') return { label: 'Off-season price', seasonal: true }
  if (rule === 'pre_order') return { label: 'Pre-order', seasonal: true }
  if (rule.startsWith('event:')) return { label: humanize(rule.slice(6)), seasonal: true }
  return { label: humanize(rule), seasonal: false }
}

/** snake_case / kebab-case → "Sentence case". */
export function humanize(s: string): string {
  const t = s.replace(/[_-]+/g, ' ').trim()
  return t ? t[0]!.toUpperCase() + t.slice(1) : s
}
