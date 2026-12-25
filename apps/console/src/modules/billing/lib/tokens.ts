import {
  conversationLabel,
  type BucketSource,
  type ConversationBilledType,
  type Product,
  type Tier,
  type TierKind,
  type TokenAction,
  type TokenBalance,
  type TokenBucket,
  type TokenLedgerRow,
  type TokenMode,
  type TokenPack,
  type TokenUsage,
  type TokensView,
} from '@owletly/sdk/modules/billing'
import { currencySymbol, formatMoney, type Tone } from '@owletly/ui'
import type { CsvRow } from '../../books/lib/csv'
import { PROBLEM_TEXT } from '../../payments/lib/problem'
import { humanize } from './labels'

/**
 * Action tokens in the console (ADR-0027, founders D-1124 of 2026-12-11): one prepaid balance per workspace pays for
 * Owletly's metered actions (an AI chat, a confirmation call, an SMS …). Plans add monthly tokens, packs add bought
 * tokens, a product's Free start adds a one-time welcome grant. Tokens are a prepayment for Owletly's own services only:
 * not money, not transferable, no cash value (D-587). Taking orders, checkout pages, stock sync and the basic fraud check
 * never use tokens. Pure helpers shared by the tokens page, the plan picker and the console-wide balance banner.
 */

/** An AI chat costs 15 tokens unless the catalogue says otherwise. */
export const AI_CHAT_TOKENS = 15

const grouping = new Intl.NumberFormat('en-US')

/** "12,340". */
export function formatTokens(n: number): string {
  return grouping.format(Math.round(n))
}

/** "1 token", "12,340 tokens". */
export function tokensText(n: number): string {
  return `${formatTokens(n)} ${Math.abs(n) === 1 ? 'token' : 'tokens'}`
}

/** The AI-chat cost the catalogue states (15 by default). */
export function chatTokens(actions?: readonly Pick<TokenAction, 'code' | 'tokens'>[]): number {
  return actions?.find((a) => a.code === 'ai_chat')?.tokens || AI_CHAT_TOKENS
}

/** "about 822 AI chats" (what a balance buys, rounded down). */
export function aiChatsText(tokens: number, perChat = AI_CHAT_TOKENS): string {
  const n = perChat > 0 ? Math.floor(Math.max(tokens, 0) / perChat) : 0
  return `about ${formatTokens(n)} AI ${n === 1 ? 'chat' : 'chats'}`
}

// ── customer conversations: auto-reply or AI chat (founders, 2026-12-12) ──────────────────────────────────────────────
//
// A customer conversation is one customer, up to 24 hours or 20 replies. Answered by rules and templates only (no AI
// model) it is an AUTO-REPLY (3 tokens); as soon as an AI model writes one of its replies it is an AI CHAT (15 tokens).
// It is charged at the highest type used in it, never both: an auto-reply conversation that later gets an AI reply pays
// only the difference. Prices are quoted per customer conversation, never per reply.

/** The actions a customer conversation is charged as, lowest first. */
export const CONVERSATION_ACTIONS = ['auto_reply', 'ai_chat'] as const

/** The conversation unit in the founders' words; every per-conversation price carries it, no price is ever per reply. */
export const CONVERSATION_UNIT = 'one customer, up to 24 hours or 20 replies'

/** True for the two actions a customer conversation is charged as. */
export function isConversationAction(code: string | undefined): code is ConversationBilledType {
  return code === 'auto_reply' || code === 'ai_chat'
}

/** An auto-reply conversation's tokens as the catalogue states them (0 when the catalogue has no auto-reply). */
export function autoReplyTokens(actions?: readonly Pick<TokenAction, 'code' | 'tokens'>[]): number {
  return actions?.find((a) => a.code === 'auto_reply')?.tokens ?? 0
}

/**
 * What a balance buys in customer conversations: "about 800 AI chats", and when the catalogue sells auto-replies "about
 * 800 AI chats or 4,000 auto-reply conversations".
 */
export function conversationsText(tokens: number, perChat = AI_CHAT_TOKENS, perAuto = 0): string {
  const chats = aiChatsText(tokens, perChat)
  if (!(perAuto > 0)) return chats
  const n = Math.floor(Math.max(tokens, 0) / perAuto)
  return `${chats} or ${formatTokens(n)} auto-reply ${n === 1 ? 'conversation' : 'conversations'}`
}

/**
 * One action's price at the smallest pack, exact: its tokens at the catalogue's rate per 1,000 tokens. Abroad a few tokens
 * cost a fraction of a cent, which the catalogue's whole-cent `price_minor` rounds (an auto-reply, 3 tokens at US$6 per
 * 1,000, is 1.8 cents, not "$0.02"; N-10), so a fraction is shown as it is ("$0.018"). Without a rate: `price_minor`.
 */
export function actionMoney(a: Pick<TokenAction, 'price_minor' | 'tokens'>, currency: string, per1000 = 0): string {
  if (!(per1000 > 0)) return formatMoney(a.price_minor, { currency, fraction: 'auto' })
  const exact = (a.tokens * per1000) / 1000
  if (Number.isInteger(exact)) return formatMoney(exact, { currency, fraction: 'auto' })
  const major = (Math.round(exact * 10) / 1000).toFixed(3).replace(/0$/, '')
  return `${currencySymbol(currency.toUpperCase())}${major}`
}

/** One conversation type's price: "৳1.50 per customer conversation". */
export function perConversationText(a: Pick<TokenAction, 'price_minor' | 'tokens'>, currency: string, per1000 = 0): string {
  return `${actionMoney(a, currency, per1000)} per customer conversation`
}

/**
 * The customer-conversation prices of a catalogue, in the founders' words (2026-12-12): "AI chat ৳1.50 per customer
 * conversation (one customer, up to 24 hours or 20 replies); auto-reply only ৳0.30". Empty when the catalogue sells no AI
 * chat. Never a per-reply price.
 */
export function conversationPriceText(actions: readonly TokenAction[] | undefined, currency: string, per1000 = 0): string {
  const ai = actions?.find((a) => a.code === 'ai_chat' && a.availability !== 'coming_soon')
  if (!ai) return ''
  const auto = actions?.find((a) => a.code === 'auto_reply' && a.availability !== 'coming_soon')
  const rest = auto ? `; auto-reply only ${actionMoney(auto, currency, per1000)}` : ''
  return `AI chat ${perConversationText(ai, currency, per1000)} (${CONVERSATION_UNIT})${rest}`
}

/** How a conversation's billed type reads to the seller, with what made it so. */
export const CONVERSATION_BILLED_HINT: Record<ConversationBilledType, string> = {
  auto_reply: 'Answered by rules and templates only, no AI model.',
  ai_chat: 'An AI model wrote at least one reply.',
}

/** The billed label of a ledger row (a customer conversation's): "Auto-reply", "AI chat", or undefined. */
export function billedLabel(r: Pick<TokenLedgerRow, 'billed'>): string | undefined {
  return conversationLabel(r.billed)
}

/** What the meter does for this workspace, in words. */
export const MODE_TEXT: Record<TokenMode, { label: string; tone: Tone; text: string }> = {
  off: {
    label: 'Not counted yet',
    tone: 'neutral',
    text: 'Owletly does not count action tokens for your workspace yet. Nothing is charged and nothing stops.',
  },
  shadow: {
    label: 'Counting only',
    tone: 'info',
    text: 'Owletly counts every metered action and tells you when tokens run low, but nothing pauses at zero while the alpha runs.',
  },
  enforce: {
    label: 'Live',
    tone: 'ok',
    text: 'Metered actions use tokens. At zero, the paid extras below pause; taking orders never stops.',
  },
}

export const SOURCE_LABEL: Record<BucketSource, string> = {
  free_start: 'Welcome tokens',
  grant: 'From Owletly',
  plan: 'Plan tokens',
  pack: 'Token pack',
}

const SOURCE_PLURAL: Record<BucketSource, string> = {
  free_start: 'welcome tokens',
  grant: 'tokens from Owletly',
  plan: 'plan tokens',
  pack: 'packs',
}

export const GRANT_KIND_LABEL: Record<NonNullable<TokenBucket['grant_kind']>, string> = {
  goodwill: 'goodwill',
  compensation: 'compensation',
  alpha: 'alpha testing',
  pilot: 'pilot',
  correction: 'correction',
}

/** "Welcome tokens, then tokens from Owletly, then plan tokens, then packs; the soonest to expire first." */
export function spendingOrderText(order: readonly BucketSource[]): string {
  const names = (order.length ? order : (['free_start', 'grant', 'plan', 'pack'] as BucketSource[])).map((s) => SOURCE_PLURAL[s] ?? humanize(s))
  const [first, ...rest] = names
  const text = [first ? first.charAt(0).toUpperCase() + first.slice(1) : '', ...rest.map((n) => `then ${n}`)].join(', ')
  return `${text}; inside each, the tokens that expire soonest go first.`
}

/** A bucket's name: "Welcome tokens · owlKEEPER", "From Owletly (alpha testing)", "Keeper plan", "10,000-token pack". */
export function bucketTitle(b: TokenBucket, names: { product?: (code: string) => string | undefined; tier?: (code: string) => string | undefined } = {}): string {
  switch (b.source) {
    case 'free_start': {
      const p = b.product ? (names.product?.(b.product) ?? humanize(b.product)) : ''
      return p ? `Welcome tokens · ${p}` : 'Welcome tokens'
    }
    case 'grant':
      return b.grant_kind ? `From Owletly (${GRANT_KIND_LABEL[b.grant_kind] ?? b.grant_kind})` : 'From Owletly'
    case 'plan': {
      const t = b.tier ? (names.tier?.(b.tier) ?? humanize(b.tier)) : ''
      if (b.rollover) return t ? `${t} plan, carried over` : 'Plan tokens, carried over'
      return t ? `${t} plan` : 'Plan tokens'
    }
    case 'pack':
      return `${formatTokens(b.tokens_granted)}-token pack`
    default:
      return humanize(String(b.source))
  }
}

/** The ledger entry's kind in words. */
export const LEDGER_KIND: Record<TokenLedgerRow['kind'], string> = {
  grant: 'Added',
  consume: 'Used',
  reserve: 'Held for an action in progress',
  settle: 'Used',
  release: 'Hold released',
  expire: 'Expired',
  adjust: 'Corrected by Owletly',
  refund: 'Refunded',
  debt: 'Used (taken from the next tokens)',
  would_refuse: 'Would have paused',
}

const ACTION_NAME: Record<string, string> = {
  auto_reply: 'Auto-reply',
  ai_chat: 'AI chat',
  ai_draft: 'AI draft',
  confirmation_call: 'Confirmation call',
  call_extra_minute: 'Extra call minute',
  sms: 'SMS',
  sms_branded: 'Branded SMS',
  whatsapp_utility: 'WhatsApp update',
  whatsapp_marketing: 'WhatsApp promotion',
  shield_full_check: 'Full Shield check',
  live_session: 'Live session',
}

/** An action's name: the catalogue's, the known list's, or the code made readable. */
export function actionName(code: string, actions?: readonly Pick<TokenAction, 'code' | 'name'>[]): string {
  return actions?.find((a) => a.code === code)?.name || ACTION_NAME[code] || humanize(code)
}

/**
 * A ledger row in words: "Used · AI chat", "Added · Plan tokens". Two rows of 2026-12-11 read as what they are: unused plan
 * tokens leaving their month for the next one (an `adjust` of action `rollover`, D-1131) and an untouched pack refunded on
 * the owner's request (a `refund` whose reference is `request:<invoice>`, D-1133).
 */
export function ledgerText(
  r: Pick<TokenLedgerRow, 'kind' | 'action' | 'source' | 'action_id' | 'upgrade' | 'reason' | 'billed'>,
  actions?: readonly Pick<TokenAction, 'code' | 'name'>[],
): string {
  if (r.kind === 'adjust' && r.action === 'rollover') return 'Carried over to the next month · Plan tokens'
  if (r.kind === 'refund' && r.action_id?.startsWith('request:')) return 'Refunded on your request · Token pack'
  const kind = LEDGER_KIND[r.kind] ?? humanize(r.kind)
  // the difference of an auto-reply conversation that an AI reply made an AI chat (2026-12-12)
  if (isUpgrade(r)) return `${kind} · Upgrade to ${actionName('ai_chat', actions)}`
  // the first row of that conversation: its badge says what the whole conversation is billed as, the text what this row
  // charged and that it was upgraded later, so the two agree (N-05)
  if (wasUpgraded(r)) return `${kind} · ${actionName(r.action!, actions)}, then upgraded to ${actionName(r.billed!, actions)}`
  if (r.action && r.action !== 'overdraft') return `${kind} · ${actionName(r.action, actions)}`
  if (r.source) return `${kind} · ${SOURCE_LABEL[r.source] ?? humanize(r.source)}`
  return kind
}

/** The row charged only the difference of an auto-reply conversation upgraded to an AI chat. */
export function isUpgrade(r: Pick<TokenLedgerRow, 'upgrade' | 'reason' | 'action'>): boolean {
  return r.upgrade === true || (r.action === 'ai_chat' && r.reason === 'upgrade from auto_reply')
}

/** The row charged a conversation as a cheaper type (auto-reply) that a later row upgraded (to an AI chat). */
function wasUpgraded(r: Pick<TokenLedgerRow, 'action' | 'billed' | 'upgrade' | 'reason'>): boolean {
  if (!isConversationAction(r.action) || !isConversationAction(r.billed) || isUpgrade(r)) return false
  return CONVERSATION_ACTIONS.indexOf(r.billed) > CONVERSATION_ACTIONS.indexOf(r.action)
}

/**
 * A ledger row's reason in words: the upgrade of a conversation explained, a hold's shadow refusal named, every other
 * reason without its decision codes.
 */
export function ledgerReason(r: Pick<TokenLedgerRow, 'upgrade' | 'reason' | 'action'>): string {
  if (isUpgrade(r)) return 'Began as an auto-reply, then the AI replied: only the difference is charged, never both.'
  if (r.reason === 'hold') return 'Held for a reply in progress.'
  return publicText(r.reason)
}

// ── how long tokens last (D-1131 rollover, D-1132 packs 365 days, D-1133 refund of an untouched pack) ─────────────────

/** "Unused plan tokens carry over once into the next month, up to one month’s allowance, and are spent first; then they end." */
export function rolloverText(rule: TokensView['plan_rollover'] = { enabled: true, cap_months: 1 }): string {
  if (!rule?.enabled) return 'Unused plan tokens end with the month.'
  const cap = rule.cap_months > 1 ? `${rule.cap_months} months’ allowance` : 'one month’s allowance'
  return `Unused plan tokens carry over once into the next month, up to ${cap}, and are spent first; then they end.`
}

/** The business days of the workspace's country: Sunday to Thursday in Bangladesh, Monday to Friday elsewhere. */
export function businessDaysText(pack: string | undefined): string {
  return pack === 'BD' ? 'Sunday to Thursday' : 'Monday to Friday'
}

/**
 * The refund rule of an untouched pack (D-1133): "… within N business days of buying it (Sunday to Thursday, not counting
 * public holidays)", N being the catalogue's `pack_refund_business_days` (BUG-1080: never a number written here), or
 * what applies when the window is off (0 days).
 */
export function packRefundText(days: number | undefined, pack: string | undefined): string {
  if (!days || days <= 0) return 'Unused tokens are not refunded except where the law requires.'
  return `A pack you have not used at all is refunded in full if you ask within ${days} business ${days === 1 ? 'day' : 'days'} of buying it (${businessDaysText(pack)}, not counting public holidays; the day you buy it does not count).`
}

/**
 * Why a pack refund was refused after its window (`refund_window_passed`), with the catalogue's window like the rule
 * above (BUG-1055: the refusal said "The 3 business days" whatever the catalogue set); without a window, no number.
 */
export function packRefundWindowPassedText(days: number | undefined): string {
  if (!days || days <= 0) return PROBLEM_TEXT.refund_window_passed!
  const one = days === 1
  return `The ${days} business ${one ? 'day' : 'days'} to ask for a refund of this pack ${one ? 'has' : 'have'} passed.`
}

/**
 * The tokens' refund rule in the packs' small print, with the catalogue's window (D-1133; N-03): "Apart from an untouched
 * pack in its first N business days, unused tokens are not refunded …", or the rule alone when the window is off (0 days).
 */
export function tokenRefundRule(days: number | undefined): string {
  if (!days || days <= 0) return 'Unused tokens are not refunded except where the law requires.'
  return `Apart from an untouched pack in its first ${days} business ${days === 1 ? 'day' : 'days'}, unused tokens are not refunded except where the law requires.`
}

/**
 * The last day of a refund window, in words ("Tuesday 16 December"). The server's deadline is exclusive: local midnight
 * after the last business day, so the day shown is the one just before it.
 */
export function lastDayText(deadline: string, timeZone: string): string {
  const t = new Date(new Date(deadline).getTime() - 1000)
  if (Number.isNaN(t.getTime())) return deadline
  try {
    return new Intl.DateTimeFormat('en-GB', { timeZone, weekday: 'long', day: 'numeric', month: 'long' }).format(t)
  } catch {
    return t.toISOString().slice(0, 10)
  }
}

/** How long each kind of token lasts, as the tokens view states it. */
export function tokenLifetimes(v: Pick<TokensView, 'free_start_expiry_days' | 'pack_expiry_days' | 'plan_rollover' | 'pack_refund_business_days'>, pack?: string): { key: string; title: string; text: string }[] {
  return [
    { key: 'free_start', title: 'Welcome tokens', text: `Last ${v.free_start_expiry_days} days from the product’s Free start.` },
    { key: 'plan', title: 'Plan tokens', text: `Arrive every month with your plan. ${rolloverText(v.plan_rollover ?? { enabled: false, cap_months: 0 })}` },
    { key: 'pack', title: 'Token packs', text: `Last ${v.pack_expiry_days} days from the day you buy them. ${packRefundText(v.pack_refund_business_days, pack)}` },
  ]
}

/** The balance's state: empty, low or ok. */
export function balanceState(b: Pick<TokenBalance, 'low' | 'empty'>): 'empty' | 'low' | 'ok' {
  return b.empty ? 'empty' : b.low ? 'low' : 'ok'
}

export const BALANCE_LOOK: Record<'empty' | 'low' | 'ok', { label: string; tone: Tone }> = {
  ok: { label: 'Healthy', tone: 'ok' },
  low: { label: 'Running low', tone: 'degraded' },
  empty: { label: 'Used up', tone: 'down' },
}

/** How much of the period's allowance is left, 0..1 (null when there is no allowance to compare with). */
export function allowanceLeft(b: Pick<TokenBalance, 'available' | 'allowance'>): number | null {
  if (!b.allowance || b.allowance <= 0) return null
  return Math.min(1, Math.max(0, b.available / b.allowance))
}

export interface BannerCopy {
  level: 'low' | 'empty'
  tone: 'info' | 'degraded' | 'down'
  title: string
  text: string
  /** A tester may hide it for the day; a live empty balance stays. */
  dismissible: boolean
}

/**
 * The console-wide balance notice, or null. Nothing while tokens are not counted (`off`) or the balance is healthy.
 * Empty in `enforce`: the AI has handed chats to people and paid messages are paused (orders still come in).
 */
export function tokenBanner(v: Pick<TokensView, 'mode' | 'balance'> | undefined, perChat = AI_CHAT_TOKENS): BannerCopy | null {
  if (!v || v.mode === 'off') return null
  const b = v.balance
  if (b.empty) {
    return v.mode === 'enforce'
      ? {
          level: 'empty',
          tone: 'down',
          title: 'You are out of action tokens',
          text: 'The AI has handed new chats to your team and confirmation calls and template messages are paused. Orders, checkout and stock sync keep working.',
          dismissible: false,
        }
      : {
          level: 'empty',
          tone: 'degraded',
          title: 'Your action tokens are used up',
          text: 'Nothing is paused while Owletly only counts. Once metering is live, the AI would hand new chats to your team at zero.',
          dismissible: true,
        }
  }
  if (b.low) {
    return {
      level: 'low',
      tone: 'degraded',
      title: 'Action tokens are running low',
      text: `${tokensText(b.available)} left (${aiChatsText(b.available, perChat)}).`,
      dismissible: true,
    }
  }
  return null
}

/** sessionStorage key of a hidden balance notice: per level and day, so tomorrow it is back. */
export function tokenBannerKey(level: BannerCopy['level'], now: Date = new Date()): string {
  return `owletly.tokens.banner.${level}.${now.toISOString().slice(0, 10)}`
}

/** The balance notice stays off the billing pages (they show the balance themselves). */
export function showTokenBanner(pathname: string): boolean {
  return !(pathname === '/billing' || pathname.startsWith('/billing/'))
}

/** One day of the usage chart: the tokens each action used. */
export interface DayBar {
  date: string
  total: number
  parts: { action: string; tokens: number }[]
}

/** YYYY-MM-DD of an instant in a time zone. */
export function dayIn(instant: Date, timeZone: string): string {
  try {
    return new Intl.DateTimeFormat('en-CA', { timeZone, year: 'numeric', month: '2-digit', day: '2-digit' }).format(instant)
  } catch {
    return instant.toISOString().slice(0, 10)
  }
}

/** Every day of the span (days without use count zero), oldest first, with the tokens per action. */
export function usageByDay(u: Pick<TokenUsage, 'from' | 'to' | 'timezone' | 'days'>): DayBar[] {
  const tz = u.timezone || 'UTC'
  const from = new Date(u.from).getTime()
  const to = new Date(u.to).getTime()
  const out = new Map<string, DayBar>()
  if (Number.isFinite(from) && Number.isFinite(to) && to > from) {
    // midday of each day, so a daylight-saving change never skips or repeats a date
    for (let t = from + 12 * 3600_000, n = 0; t < to && n < 400; t += 24 * 3600_000, n++) {
      const d = dayIn(new Date(t), tz)
      if (!out.has(d)) out.set(d, { date: d, total: 0, parts: [] })
    }
  }
  for (const row of u.days) {
    const bar = out.get(row.date) ?? { date: row.date, total: 0, parts: [] }
    bar.total += row.tokens
    const part = bar.parts.find((p) => p.action === row.action)
    if (part) part.tokens += row.tokens
    else bar.parts.push({ action: row.action, tokens: row.tokens })
    out.set(row.date, bar)
  }
  return [...out.values()].sort((a, b) => a.date.localeCompare(b.date))
}

/** The span of the last `days` days up to today, as the usage endpoint takes it (YYYY-MM-DD in the workspace's zone). */
export function lastDays(days: number, timeZone: string, now: Date = new Date()): { from: string; to: string } {
  const today = dayIn(now, timeZone)
  const [y, m, d] = today.split('-').map(Number) as [number, number, number]
  const end = new Date(Date.UTC(y, m - 1, d + 1))
  const start = new Date(Date.UTC(y, m - 1, d + 1 - days))
  return { from: start.toISOString().slice(0, 10), to: end.toISOString().slice(0, 10) }
}

/** The statement as spreadsheet rows (the first row is the header); action ids are Owletly's opaque references. */
export function statementRows(rows: readonly TokenLedgerRow[], timeZone: string, actions?: readonly Pick<TokenAction, 'code' | 'name'>[]): CsvRow[] {
  const at = new Intl.DateTimeFormat('en-CA', { timeZone, year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false })
  const when = (iso: string) => {
    try {
      return at.format(new Date(iso)).replace(',', '')
    } catch {
      return iso
    }
  }
  return [
    ['Date', 'Entry', 'Action', 'Conversation billed as', 'Tokens', 'From', 'Reason', 'Reference'],
    ...rows.map((r) => [
      when(r.at),
      LEDGER_KIND[r.kind] ?? r.kind,
      isUpgrade(r) ? `Upgrade to ${actionName('ai_chat', actions)}` : r.action && r.action !== 'overdraft' ? actionName(r.action, actions) : '',
      billedLabel(r) ?? '',
      r.tokens,
      r.source ? (SOURCE_LABEL[r.source] ?? r.source) : '',
      r.reason ? ledgerReason(r) : '',
      r.action_id ?? '',
    ]),
  ]
}

/** What happens at zero, per metered action (available actions first), as the catalogue states it. */
export function zeroBalanceRows(actions: readonly TokenAction[]): { code: string; name: string; atZero: string; soon: boolean }[] {
  return [...actions]
    .filter((a) => a.at_zero)
    .sort((a, b) => Number(a.availability === 'coming_soon') - Number(b.availability === 'coming_soon'))
    .map((a) => ({ code: a.code, name: a.name, atZero: sentence(toReader(a.at_zero!)), soon: a.availability === 'coming_soon' }))
}

/** The catalogue's third-person wording addressed to the reader ("the merchant's staff" → "your staff"). */
export function toReader(s: string): string {
  return s.replace(/\bthe merchant's\b/g, 'your').replace(/\bto the merchant\b/g, 'to you').replace(/\bthe merchant\b/g, 'you')
}

/** "the AI stops; …" → "The AI stops; …." */
export function sentence(s: string): string {
  const t = s.trim()
  if (!t) return t
  const up = t.charAt(0).toUpperCase() + t.slice(1)
  return /[.!?]$/.test(up) ? up : `${up}.`
}

// ── the plan picker (products and their tiers) ───────────────────────────────────────────────

export const KIND_LABEL: Record<TierKind, string> = {
  free: 'Free start',
  payg: 'Pay as you go',
  plan: 'Monthly plan',
  add_on: 'Add-on',
}

/** "Free", "No monthly fee", "Tk 1,290 a month" (tax-inclusive, as the catalogue prices it). */
export function tierPriceText(t: Pick<Tier, 'kind' | 'monthly_minor' | 'yearly_minor' | 'per'>, currency: string, interval: 'month' | 'year' = 'month'): string {
  if (t.kind === 'free') return 'Free'
  if (t.kind === 'payg') return 'No monthly fee'
  const minor = interval === 'year' ? t.yearly_minor : t.monthly_minor
  const per = t.per ? ` per ${t.per}` : ''
  return `${formatMoney(minor, { currency, fraction: 'auto' })} a ${interval}${per}`
}

/**
 * The metered actions a product's Pay as you go is about (shown with their prices). A customer conversation's two types
 * (AI chat, auto-reply) are priced together, per customer conversation (conversationPriceText).
 */
export const PRODUCT_ACTIONS: Record<string, string[]> = {
  keeper: ['ai_chat', 'auto_reply', 'confirmation_call', 'shield_full_check'],
  erp: ['shield_full_check', 'sms'],
  connect: ['ai_draft'],
  live: ['live_session'],
}

/** "Full Shield check ৳1" (the price of one action at the smallest pack). */
export function actionPriceText(a: Pick<TokenAction, 'name' | 'price_minor' | 'tokens'>, currency: string, per1000 = 0): string {
  return `${a.name} ${actionMoney(a, currency, per1000)}`
}

export const FEATURE_LABEL: Record<string, string> = {
  order_page: 'Order pages',
  ai_inbox_messenger_instagram: 'AI inbox for Messenger and Instagram',
  whatsapp_cloud_api: 'Official WhatsApp API',
  quick_replies: 'Quick replies',
  basic_fraud_check: 'Basic fraud check',
  full_shield_per_check: 'Full Shield per check',
  full_shield: 'Full Shield (risk score, confirmation, advance-fee gate)',
  confirmation_calls: 'Confirmation calls',
  advance_fee_gate: 'Advance-fee gate',
  vouchers_and_games: 'Vouchers and games',
  priority_support: 'Priority support',
  orders: 'Orders',
  stock: 'Stock',
  customers: 'Customers',
  books: 'Books',
  online_payments_to_own_accounts: 'Online payments into your own accounts',
  shopper_sms: 'Shopper SMS',
  profit: 'Profit per order, product and channel',
  vat_reports: 'VAT reports',
  suppliers_and_purchases: 'Suppliers and purchases',
  branches_and_warehouses: 'Several branches and warehouses',
  approvals: 'Approvals',
  autopilot_act: 'Autopilot that acts on its own, within your rules',
  pos_one_outlet_when_available: 'One POS outlet included',
  stock_sync: 'Stock sync',
  order_import: 'Order import',
  ai_drafts_per_draft: 'AI listing drafts (per draft, coming soon)',
  marketplaces: 'Marketplaces',
  settlement_import_and_reconciliation: 'Settlement import and reconciliation',
  comment_to_order: 'Comment-to-order',
  live_session_per_session: 'Live sessions per session',
  live_unlimited: 'Unlimited live sessions',
  viewer_3d: '3D and 360 viewer',
  share_links: 'Share links',
  face_and_wrist_ar_when_available: 'Face and wrist try-on when ready',
  conversion_reports: 'Conversion reports',
  lessons: 'Lessons',
  quizzes: 'Quizzes',
  staff_progress: 'Staff progress',
  pos: 'Point of sale',
  offline_sales: 'Offline sales',
  cash_sessions: 'Cash sessions',
}

export function featureText(code: string): string {
  return FEATURE_LABEL[code] ?? humanize(code)
}

/** Labels that keep their capitals mid-sentence: acronyms (AI, SMS, VAT, POS, 3D), mixed-case names (WhatsApp) and names. */
const KEEPS_CAPITALS = /^(?:[A-Z]{2,}|[A-Z][a-z]*[A-Z]|\d|(?:Shield|Owletly|Nagad|Stripe|Visa|Mastercard|Facebook|Instagram|Messenger|Google|Daraz|Shopify|Pathao|Steadfast)\b)/

/** A label inside a sentence ("Adds marketplaces"): its first letter lower-cased, unless it opens with an acronym or a name ("Adds AI listing drafts"; N-02). */
export function lowerFirst(s: string): string {
  return KEEPS_CAPITALS.test(s) ? s : s.charAt(0).toLowerCase() + s.slice(1)
}

const LIMIT_TEXT: Record<string, (n: number) => string> = {
  products: (n) => `${formatTokens(n)} products`,
  locations: (n) => (n === 1 ? '1 location' : `${n} locations`),
  channels: (n) => (n === 1 ? '1 channel' : `${n} channels`),
  synced_products: (n) => `${formatTokens(n)} synced products`,
  free_live_sessions_per_month: (n) => (n === 1 ? '1 free live session a month' : `${n} free live sessions a month`),
  products_with_3d: (n) => `${n} products in 3D`,
  pos_outlets_included: (n) => (n === 1 ? '1 POS outlet included' : `${n} POS outlets included`),
}

/**
 * What a tier gives, as short lines: its tokens (with what they buy), its seats, its limits, then the features that
 * set it apart from the tier before it (the first tier lists all of them).
 */
export function tierHighlights(
  t: Tier,
  ctx: { previous?: Tier; actions?: readonly TokenAction[]; product: string; currency: string; per1000?: number },
): string[] {
  const out: string[] = []
  const perChat = chatTokens(ctx.actions)
  if (t.free_start_tokens)
    out.push(`${tokensText(t.free_start_tokens)} once (${t.equivalent ? localEquivalent(t.equivalent.replace(/, once$/, ''), t.free_start_tokens, ctx.currency, perChat) : aiChatsText(t.free_start_tokens, perChat)})`)
  if (t.kind === 'payg') {
    const codes = PRODUCT_ACTIONS[ctx.product] ?? []
    const priced = codes
      .map((code) => ctx.actions?.find((a) => a.code === code))
      .filter((a): a is TokenAction => Boolean(a) && a!.availability !== 'coming_soon')
    // customer conversations are priced per conversation, in the founders' words (never per reply)
    const conversations = codes.includes('ai_chat') ? conversationPriceText(ctx.actions, ctx.currency, ctx.per1000) : ''
    const others = priced.filter((a) => !isConversationAction(a.code))
    if (conversations) out.push(conversations)
    if (others.length) out.push(`Pay per action: ${others.map((a) => actionPriceText(a, ctx.currency, ctx.per1000)).join(', ')}`)
    if (!conversations && !others.length) out.push('Pay per action from prepaid tokens')
  }
  if (t.tokens_per_period)
    out.push(`${tokensText(t.tokens_per_period)} a month: ${t.equivalent ? localEquivalent(t.equivalent, t.tokens_per_period, ctx.currency, perChat) : aiChatsText(t.tokens_per_period, perChat)}`)
  if (t.seats !== null && t.seats !== undefined && t.seats > 0) out.push(t.seats === 1 ? '1 seat' : `${t.seats} seats`)
  for (const [k, v] of Object.entries(t.limits ?? {})) {
    const f = LIMIT_TEXT[k]
    if (f) out.push(f(v))
  }
  const before = new Set(ctx.previous?.features ?? [])
  // full Shield names its advance-fee gate already (the founder's wording)
  const fresh = t.features.filter((f) => !before.has(f) && !(f === 'advance_fee_gate' && t.features.includes('full_shield')))
  if (ctx.previous && fresh.length) out.push(...fresh.map(featureText).map((s, i) => (i === 0 ? `Adds ${lowerFirst(s)}` : s)))
  else if (!ctx.previous) out.push(...fresh.map(featureText))
  return out
}

/** Catalogue text without the internal decision references ("… if not needed (B-10)." → "… if not needed."). */
export function publicText(s: string | undefined): string {
  return (s ?? '').replace(/\s*\((?:[A-Z]{1,4}-\d+[a-z]?(?:,\s*)?)+\)/g, '').trim()
}

/**
 * What a tier's tokens are worth, in the workspace's money. The catalogue's equivalents are written for Bangladesh
 * ("1,000 AI chats and 50 confirmation calls (about Tk 1.29 per AI chat)"): shown with the taka sign there, and as a
 * plain count of AI chats in other currencies (SMS and calls cost other tokens abroad).
 */
export function localEquivalent(text: string, tokens: number, currency: string, perChat = AI_CHAT_TOKENS): string {
  if (currency === 'BDT') return text.replace(/\bTk\s?/g, '৳')
  return aiChatsText(tokens, perChat)
}

/** Products that can be chosen now (coming-soon products such as POS are listed, not picked). */
export function pickableProducts(products: readonly Product[]): Product[] {
  return products.filter((p) => p.availability !== 'coming_soon' && p.tiers.some((t) => t.kind !== 'add_on'))
}

/** One tier per product: the workspace's current one, else the product's Free start (else its first tier). */
export function initialTiers(products: readonly Product[], current: readonly string[] = []): Record<string, string> {
  const out: Record<string, string> = {}
  for (const p of pickableProducts(products)) {
    const tiers = p.tiers.filter((t) => t.kind !== 'add_on')
    const held = tiers.find((t) => current.includes(t.code) || t.current)
    out[p.code] = (held ?? tiers.find((t) => t.kind === 'free') ?? tiers[0]!).code
  }
  return out
}

/** The selection as the quote takes it (sorted tier codes). */
export function tierList(sel: Record<string, string>): string[] {
  return Object.values(sel)
    .filter(Boolean)
    .sort()
}

/** Whether two selections pick the same tiers. */
export function sameTiers(a: Record<string, string>, b: Record<string, string>): boolean {
  return tierList(a).join(',') === tierList(b).join(',')
}

/** The best-value pack: the lowest price per 1,000 tokens (the biggest on a tie). */
export function bestValuePack<T extends { code: string; tokens: number; per_1000_minor: number }>(packs: readonly T[]): T | undefined {
  return [...packs].sort((a, b) => a.per_1000_minor - b.per_1000_minor || b.tokens - a.tokens)[0]
}

type PackRate = Pick<TokenPack, 'tokens' | 'price_minor'>

/**
 * The plans whose tokens cost less than at any pack: plans on sale that add tokens every month, with the monthly price
 * per token below EVERY pack's (compared as exact fractions, price × tokens crossed). Review 3 (S3): the tokens page said
 * plans cost less per token, which the catalogue contradicts for owlERP, Connect and owlLIVE (their fee pays for
 * features and seats); only what the catalogue proves is said.
 */
export function plansBelowPacks(products: readonly Product[] | undefined, packs: readonly PackRate[] | undefined): Tier[] {
  if (!products?.length || !packs?.length) return []
  return tokenPlans(products).filter((t) => packs.every((p) => t.monthly_minor * p.tokens < p.price_minor * t.tokens_per_period))
}

function tokenPlans(products: readonly Product[]): Tier[] {
  return products
    .filter((p) => p.availability === 'available')
    .flatMap((p) => p.tiers)
    .filter((t) => t.kind === 'plan' && t.tokens_per_period > 0)
}

/**
 * "Plans add tokens every month", and what may be said about their price per token: "and cost less per token than any
 * pack" only when every plan with tokens does, else the plans that do by name, else nothing.
 */
export function planTokensText(products: readonly Product[] | undefined, packs: readonly PackRate[] | undefined): string {
  const below = plansBelowPacks(products, packs)
  if (!below.length) return 'Plans add tokens every month.'
  if (below.length === tokenPlans(products ?? []).length) return 'Plans add tokens every month and cost less per token than any pack.'
  const names = below.map((t) => t.name)
  const list = names.length === 1 ? names[0]! : `${names.slice(0, -1).join(', ')} and ${names.at(-1)!}`
  return `Plans add tokens every month; ${list} ${names.length === 1 ? 'costs' : 'cost'} less per token than any pack.`
}

/** True when each bigger pack costs less per token than the next smaller one (what "bigger packs cost less" promises). */
export function biggerPacksCheaper(packs: readonly PackRate[]): boolean {
  const sorted = [...packs].sort((a, b) => a.tokens - b.tokens)
  return sorted.length > 1 && sorted.every((p, i) => i === 0 || p.price_minor * sorted[i - 1]!.tokens < sorted[i - 1]!.price_minor * p.tokens)
}
