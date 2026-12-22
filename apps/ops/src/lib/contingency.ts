import type { ContingencyPanel, ContingencySwitch } from '@owletly/sdk/modules/ops'
import type { Tone } from '@owletly/ui'

/**
 * The Bangladesh contingency (founders 2026-12-03, D-585 / D-586) as pure helpers for the ops panel: what every switch
 * is called, what its value means, and the flag writes of the guided procedures ("a wallet rejected owletly" and "stand
 * down"). The panel itself (GET /ops/v1/payments/contingency) changes nothing: every write here is an audited flag write
 * (PUT / DELETE /ops/v1/flags), and the server keeps the last word (the counsel gate refuses billing's card switch in
 * live mode until counsel's clearance is recorded).
 *
 * owletly's role never changes (binding): shoppers pay the business owner's OWN provider account; the only money owletly
 * receives is the business owners' own subscriptions.
 */

export type Wallet = 'bkash' | 'nagad'
export const WALLETS: readonly Wallet[] = ['bkash', 'nagad']

export const FLAG = {
  shopperKill: (w: Wallet | 'sslcommerz' | 'stripe') => `payments.provider.${w}.enabled`,
  subscriptionKill: (w: Wallet) => `billing.provider.${w}.enabled`,
  shopperCard: 'payments.bd_card_contingency',
  subscriptionCard: 'billing.bd_card_contingency',
  suspend: 'billing.suspend_on_nonpayment',
} as const

export const WALLET_NAME: Record<Wallet, string> = { bkash: 'bKash', nagad: 'Nagad' }

/** Plain names for every switch the panel lists: what it is (`name`) and whose account the money goes to (`account`). */
export const SWITCH_TEXT: Record<string, { name: string; account?: string }> = {
  'payments.provider.bkash.enabled': { name: 'bKash', account: 'Business owner’s own bKash merchant account' },
  'payments.provider.nagad.enabled': { name: 'Nagad', account: 'Business owner’s own Nagad merchant account' },
  'payments.bd_card_contingency': { name: 'Card through SSLCommerz', account: 'Business owner’s own SSLCommerz store (Visa, Mastercard)' },
  'payments.provider.sslcommerz.enabled': { name: 'SSLCommerz kill switch', account: 'Stops card payments, keeps every store’s setup' },
  'payments.provider.stripe.enabled': { name: 'Stripe Connect', account: 'International business owners only, never Bangladesh' },
  'payments.live_mode': { name: 'Live money, shopper side' },
  'billing.provider.bkash.enabled': { name: 'bKash', account: 'Owletly’s bKash settlement account (Lumetrix)' },
  'billing.provider.nagad.enabled': { name: 'Nagad', account: 'Owletly’s Nagad settlement account (Lumetrix)' },
  'billing.bd_card_contingency': { name: 'Card through Stripe', account: 'The team’s Stripe account, held by Lumetrix' },
  'billing.live_mode': { name: 'Live money, subscriptions' },
  'billing.suspend_on_nonpayment': { name: 'Suspend unpaid workspaces' },
}

export function switchName(key: string): string {
  return SWITCH_TEXT[key]?.name ?? key
}

/** The value a switch has at the scope being looked at (one workspace when asked, else global). */
export function effectiveAt(sw: Pick<ContingencySwitch, 'global_effective' | 'tenant_effective'>, tenant: boolean): boolean {
  return tenant && typeof sw.tenant_effective === 'boolean' ? sw.tenant_effective : sw.global_effective
}

/** The override set at that scope (null: none, the switch follows the layer below). */
export function overrideAt(sw: Pick<ContingencySwitch, 'global' | 'tenant'>, tenant: boolean): boolean | null {
  return tenant ? (sw.tenant ?? null) : sw.global
}

export interface SwitchLook {
  word: string
  tone: Tone
  /** True for the states an operator put there on purpose (a killed wallet, an engaged contingency). */
  engaged: boolean
}

/** What a switch's value means, in a word, by kind: kill flags are On / Off, contingencies Dormant / Engaged. */
export function switchLook(kind: ContingencySwitch['kind'] | string, on: boolean): SwitchLook {
  switch (kind) {
    case 'kill':
      return on ? { word: 'On', tone: 'ok', engaged: false } : { word: 'Switched off', tone: 'down', engaged: true }
    case 'contingency':
      return on ? { word: 'Engaged', tone: 'accent', engaged: true } : { word: 'Dormant', tone: 'neutral', engaged: false }
    case 'live_mode':
      return on ? { word: 'Live', tone: 'ok', engaged: true } : { word: 'Test only', tone: 'neutral', engaged: false }
    case 'dunning':
      return on ? { word: 'Suspends', tone: 'neutral', engaged: false } : { word: 'Paused', tone: 'degraded', engaged: true }
    default:
      return on ? { word: 'On', tone: 'ok', engaged: false } : { word: 'Off', tone: 'neutral', engaged: false }
  }
}

/** One sentence for the top of the panel: what is in force everywhere. */
export function engagedSummary(p: Pick<ContingencyPanel, 'engaged'>): { tone: Tone; text: string; dormant: boolean } {
  const e = p.engaged
  const killed = e.killed_global.filter((k) => k.endsWith('.bkash.enabled') || k.endsWith('.nagad.enabled') || k.endsWith('.sslcommerz.enabled'))
  const walletsOff = [...new Set(killed.map((k) => (k.includes('.bkash.') ? 'bKash' : k.includes('.nagad.') ? 'Nagad' : 'SSLCommerz')))]
  const pilots = e.shopper_tenants + e.subscription_tenants
  const parts: string[] = []
  if (walletsOff.length) parts.push(`${walletsOff.join(' and ')} switched off for everyone`)
  if (e.shopper) parts.push('card payments for shoppers are open in Bangladesh')
  if (e.subscription) parts.push('business owners may pay Owletly by card')
  if (pilots) parts.push(pilots === 1 ? '1 workspace override engages a contingency' : `${pilots} workspace overrides engage a contingency`)
  if (!parts.length) {
    return { tone: 'neutral', dormant: true, text: 'Dormant. bKash and Nagad are the Bangladesh rails on both sides; no card contingency is engaged anywhere.' }
  }
  return { tone: walletsOff.length ? 'down' : 'accent', dormant: false, text: `Engaged: ${parts.join('; ')}.` }
}

/**
 * One sentence on what holds for ONE workspace (the panel read with `tenant_id`): wallets switched off for it on either
 * side, then whether its shoppers may pay by card and how it pays its owletly subscription.
 */
export function tenantSummary(p: Pick<ContingencyPanel, 'switches'>, t: { bangladesh: boolean; on_card_rail: boolean }): string {
  if (!t.bangladesh) return 'not a Bangladeshi workspace, so no contingency switch reaches it.'
  const at = (key: string) => {
    const sw = p.switches.find((s) => s.key === key)
    return sw ? effectiveAt(sw, true) : undefined
  }
  const parts: string[] = []
  for (const w of WALLETS) {
    const shopper = at(FLAG.shopperKill(w)) === false
    const subscription = at(FLAG.subscriptionKill(w)) === false
    if (shopper && subscription) parts.push(`${WALLET_NAME[w]} is switched off on both sides`)
    else if (shopper) parts.push(`${WALLET_NAME[w]} is switched off for its shoppers`)
    else if (subscription) parts.push(`${WALLET_NAME[w]} is switched off for its Owletly invoices`)
  }
  parts.push(at(FLAG.shopperCard) ? 'shoppers may pay by card here' : 'no card payments for shoppers here')
  parts.push(at(FLAG.subscriptionCard) ? 'the card is offered for its Owletly subscription' : 'its Owletly subscription is paid by wallet')
  if (t.on_card_rail) parts.push('its subscription is on the card rail')
  return `${parts.join('; ')}.`
}

// ── procedures ──────────────────────────────────────────────────────────────────────────────

/** One flag write of a procedure. `value: null` removes the override at that scope (back to the default). */
export interface PlannedWrite {
  key: string
  value: boolean | null
  /** Why this write is in the plan (shown on the review step). */
  why: string
  /** The write would change nothing at that scope: shown, never sent. */
  already: boolean
  /** Why it cannot be sent (the counsel gate in live mode): shown, never sent. */
  blocked?: string
}

export interface RejectionInput {
  rejected: readonly Wallet[]
  /** Open card payments for shoppers (SSLCommerz on each owner's own store). */
  shopperCard: boolean
  /** Let business owners pay their owletly subscription by card (Stripe, Lumetrix). */
  subscriptionCard: boolean
  /** null = every Bangladeshi workspace (global); otherwise the workspace the panel was read for. */
  tenantId: string | null
}

function find(panel: Pick<ContingencyPanel, 'switches'>, key: string): ContingencySwitch | undefined {
  return panel.switches.find((s) => s.key === key)
}

function write(panel: Pick<ContingencyPanel, 'switches'>, tenant: boolean, key: string, value: boolean, why: string): PlannedWrite {
  const sw = find(panel, key)
  const now = sw ? effectiveAt(sw, tenant) : !value
  return { key, value, why, already: sw ? now === value && overrideAt(sw, tenant) !== null : false }
}

/**
 * The runbook's procedure (payments.md §3.3) as flag writes, in the order they must go out: kill the rejected wallet on
 * both sides first, pause suspensions when no wallet is left, then open the card contingencies. A write that would change
 * nothing is kept (marked `already`) so the operator sees the whole picture; the subscription-side card switch is marked
 * blocked while the counsel gate refuses it.
 */
export function rejectionPlan(panel: Pick<ContingencyPanel, 'switches' | 'counsel'>, input: RejectionInput): PlannedWrite[] {
  const tenant = input.tenantId !== null
  const out: PlannedWrite[] = []
  for (const w of WALLETS) {
    if (!input.rejected.includes(w)) continue
    out.push(write(panel, tenant, FLAG.shopperKill(w), false, `${WALLET_NAME[w]} rejected Owletly: shoppers stop paying business owners by ${WALLET_NAME[w]}.`))
    out.push(write(panel, tenant, FLAG.subscriptionKill(w), false, `Business owners stop paying Owletly’s invoices by ${WALLET_NAME[w]}.`))
  }
  const walletsLeft = WALLETS.filter((w) => {
    if (input.rejected.includes(w)) return false
    const sw = find(panel, FLAG.subscriptionKill(w))
    return sw ? effectiveAt(sw, tenant) : true
  })
  if (input.rejected.length && walletsLeft.length === 0) {
    out.push(write(panel, tenant, FLAG.suspend, false, 'No wallet is left to pay Owletly’s invoices: dunning stops at grace instead of suspending workspaces.'))
  }
  if (input.shopperCard) {
    out.push(write(panel, tenant, FLAG.shopperCard, true, 'Business owners may connect their own SSLCommerz store; shoppers then pay them by Visa or Mastercard.'))
  }
  if (input.subscriptionCard) {
    const w = write(panel, tenant, FLAG.subscriptionCard, true, 'Business owners may pay their Owletly subscription by card through Stripe (issuer Lumetrix, USD).')
    if (panel.counsel.blocked && !w.already) w.blocked = 'Refused in live mode until counsel’s clearance is recorded.'
    out.push(w)
  }
  return out
}

/** The switches the stand-down procedure returns to their defaults (never the live-mode flags or Stripe Connect). */
export const STAND_DOWN_KEYS: readonly string[] = [
  FLAG.shopperCard,
  FLAG.subscriptionCard,
  FLAG.shopperKill('bkash'),
  FLAG.shopperKill('nagad'),
  FLAG.subscriptionKill('bkash'),
  FLAG.subscriptionKill('nagad'),
  FLAG.shopperKill('sslcommerz'),
  FLAG.suspend,
]

/**
 * Stand down (the wallet is back, or a problem): remove every override the procedure may have set at this scope, so each
 * switch returns to its declared default (wallets on, contingencies off, suspensions on). Card contingencies go first
 * so no new card payment starts while the wallets come back. Running card subscriptions are not touched (Q-F2).
 */
export function standDownPlan(panel: Pick<ContingencyPanel, 'switches'>, tenantId: string | null): PlannedWrite[] {
  const tenant = tenantId !== null
  const out: PlannedWrite[] = []
  for (const key of STAND_DOWN_KEYS) {
    const sw = find(panel, key)
    if (!sw) continue
    const set = overrideAt(sw, tenant)
    if (set === null) continue
    const back = sw.default ? 'on' : 'off'
    out.push({ key, value: null, why: `Back to its default (${back}).`, already: false })
  }
  return out
}

/** The writes that would actually be sent. */
export function sendable(plan: readonly PlannedWrite[]): PlannedWrite[] {
  return plan.filter((w) => !w.already && !w.blocked)
}

/** End a sentence that may already end with a name's own full stop ("for Dhaka Threads Ltd.", never "Ltd.."). */
export function endSentence(text: string): string {
  return /[.!?]$/.test(text) ? text : `${text}.`
}

/** What an operator types to confirm a write: `global` for every workspace, else the workspace's slug. */
export function confirmWord(tenantSlug: string | null | undefined): string {
  return tenantSlug ? tenantSlug : 'global'
}

/** "on", "off" or "default" for a planned value. */
export function valueWord(v: boolean | null): string {
  return v === null ? 'default' : v ? 'on' : 'off'
}

/** Counts of the panel's billing side worth showing (the platform accounts, the workspaces on the card rail). */
export interface BillingSide {
  issuer?: string
  currency?: string
  holder?: string
  mode?: string
  cardRailWorkspaces: number
  platform: Array<{ name: string; ready: boolean }>
}

export function billingSide(b: Record<string, unknown> | null | undefined): BillingSide | null {
  if (!b) return null
  const str = (k: string) => (typeof b[k] === 'string' ? (b[k] as string) : undefined)
  const creds = (b.platform_credentials ?? {}) as Record<string, unknown>
  return {
    issuer: str('issuer'),
    currency: str('currency'),
    holder: str('holder'),
    mode: str('mode'),
    cardRailWorkspaces: typeof b.card_rail_workspaces === 'number' ? b.card_rail_workspaces : 0,
    platform: ['bkash', 'nagad', 'stripe'].filter((n) => n in creds).map((n) => ({ name: n, ready: Boolean(creds[n]) })),
  }
}
