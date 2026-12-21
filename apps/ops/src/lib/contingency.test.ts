import { describe, expect, it } from 'vitest'
import type { ContingencyPanel, ContingencySwitch } from '@owletly/sdk/modules/ops'
import { billingSide, confirmWord, effectiveAt, engagedSummary, endSentence, rejectionPlan, sendable, standDownPlan, switchLook, switchName, tenantSummary } from './contingency'

const sw = (key: string, kind: ContingencySwitch['kind'], def: boolean, over: Partial<ContingencySwitch> = {}): ContingencySwitch => ({
  key,
  module: key.split('.')[0]!,
  side: key.startsWith('payments.') ? 'shopper' : 'subscription',
  kind,
  purpose: '',
  registered: true,
  default: def,
  global: null,
  global_effective: def,
  overrides: [],
  ...over,
})

/** The panel as the server answers it on a fresh install: everything at its default. */
function panel(over: Partial<Record<string, Partial<ContingencySwitch>>> = {}, blocked = false): ContingencyPanel {
  const defs: Array<[string, ContingencySwitch['kind'], boolean]> = [
    ['payments.provider.bkash.enabled', 'kill', true],
    ['payments.provider.nagad.enabled', 'kill', true],
    ['payments.bd_card_contingency', 'contingency', false],
    ['payments.provider.sslcommerz.enabled', 'kill', true],
    ['payments.provider.stripe.enabled', 'kill', true],
    ['payments.live_mode', 'live_mode', false],
    ['billing.provider.bkash.enabled', 'kill', true],
    ['billing.provider.nagad.enabled', 'kill', true],
    ['billing.bd_card_contingency', 'contingency', false],
    ['billing.live_mode', 'live_mode', false],
    ['billing.suspend_on_nonpayment', 'dunning', true],
  ]
  return {
    generated_at: '2026-12-03T00:00:00Z',
    engaged: { shopper: false, subscription: false, killed_global: [], shopper_tenants: 0, subscription_tenants: 0 },
    switches: defs.map(([k, kind, d]) => sw(k, kind, d, over[k])),
    counsel: { available: true, live: blocked, counsel_cleared: false, blocked, setting: 'billing.bd_card_contingency_counsel_cleared', warning: 'Counsel gate (D-586)…' },
    billing: null,
    runbook: 'kb/runbooks/payments.md#33-operator-procedure-bkash-or-nagad-rejects-owletly',
  }
}

describe('switch words', () => {
  it('names every switch in plain words and says what its value means', () => {
    expect(switchName('payments.bd_card_contingency')).toBe('Card through SSLCommerz')
    expect(switchName('billing.bd_card_contingency')).toBe('Card through Stripe')
    expect(switchName('x.unknown')).toBe('x.unknown')
    expect(switchLook('kill', true)).toMatchObject({ word: 'On', engaged: false })
    expect(switchLook('kill', false)).toMatchObject({ word: 'Switched off', tone: 'down', engaged: true })
    expect(switchLook('contingency', false)).toMatchObject({ word: 'Dormant', engaged: false })
    expect(switchLook('contingency', true)).toMatchObject({ word: 'Engaged', tone: 'accent' })
    expect(switchLook('dunning', false).word).toBe('Paused')
    expect(switchLook('live_mode', false).word).toBe('Test only')
  })

  it('reads a workspace’s effective value only when the panel was read for one', () => {
    const s = sw('payments.bd_card_contingency', 'contingency', false, { tenant: true, tenant_effective: true })
    expect(effectiveAt(s, true)).toBe(true)
    expect(effectiveAt(s, false)).toBe(false)
  })

  it('summarises a dormant platform, and what is engaged otherwise', () => {
    expect(engagedSummary(panel())).toMatchObject({ dormant: true, tone: 'neutral' })
    const p = panel()
    p.engaged = { shopper: true, subscription: false, killed_global: ['payments.provider.bkash.enabled', 'billing.provider.bkash.enabled'], shopper_tenants: 0, subscription_tenants: 1 }
    const s = engagedSummary(p)
    expect(s.dormant).toBe(false)
    expect(s.tone).toBe('down')
    expect(s.text).toBe('Engaged: bKash switched off for everyone; card payments for shoppers are open in Bangladesh; 1 workspace override engages a contingency.')
  })
})

describe('the "a wallet rejected Owletly" procedure', () => {
  it('kills the wallet on both sides first, then opens both card contingencies, for one workspace', () => {
    const plan = rejectionPlan(panel(), { rejected: ['bkash'], shopperCard: true, subscriptionCard: true, tenantId: 't1' })
    expect(plan.map((w) => [w.key, w.value])).toEqual([
      ['payments.provider.bkash.enabled', false],
      ['billing.provider.bkash.enabled', false],
      ['payments.bd_card_contingency', true],
      ['billing.bd_card_contingency', true],
    ])
    expect(sendable(plan)).toHaveLength(4)
  })

  it('pauses suspensions only when no wallet is left to pay Owletly', () => {
    const both = rejectionPlan(panel(), { rejected: ['bkash', 'nagad'], shopperCard: false, subscriptionCard: false, tenantId: null })
    expect(both.map((w) => w.key)).toContain('billing.suspend_on_nonpayment')
    expect(both.find((w) => w.key === 'billing.suspend_on_nonpayment')?.value).toBe(false)
    // Nagad was already switched off globally: rejecting bKash leaves no wallet either
    const nagadOff = panel({ 'billing.provider.nagad.enabled': { global: false, global_effective: false } })
    expect(rejectionPlan(nagadOff, { rejected: ['bkash'], shopperCard: false, subscriptionCard: false, tenantId: null }).map((w) => w.key)).toContain('billing.suspend_on_nonpayment')
    // one wallet left: suspensions keep working
    expect(rejectionPlan(panel(), { rejected: ['bkash'], shopperCard: false, subscriptionCard: false, tenantId: null }).map((w) => w.key)).not.toContain('billing.suspend_on_nonpayment')
  })

  it('keeps writes that change nothing visible but never sends them', () => {
    const p = panel({ 'payments.provider.bkash.enabled': { tenant: false, tenant_effective: false } })
    const plan = rejectionPlan(p, { rejected: ['bkash'], shopperCard: false, subscriptionCard: false, tenantId: 't1' })
    expect(plan[0]).toMatchObject({ key: 'payments.provider.bkash.enabled', already: true })
    expect(sendable(plan).map((w) => w.key)).toEqual(['billing.provider.bkash.enabled'])
  })

  it('marks the subscription-side card switch blocked while counsel has not cleared live use', () => {
    const plan = rejectionPlan(panel({}, true), { rejected: ['nagad'], shopperCard: true, subscriptionCard: true, tenantId: null })
    const card = plan.find((w) => w.key === 'billing.bd_card_contingency')
    expect(card?.blocked).toMatch(/counsel/)
    expect(sendable(plan).map((w) => w.key)).not.toContain('billing.bd_card_contingency')
  })
})

describe('the stand-down procedure', () => {
  it('removes only the overrides set at that scope, card contingencies first, never live mode', () => {
    const p = panel({
      'payments.bd_card_contingency': { tenant: true, tenant_effective: true },
      'billing.bd_card_contingency': { tenant: true, tenant_effective: true },
      'payments.provider.bkash.enabled': { tenant: false, tenant_effective: false },
      'payments.live_mode': { tenant: true, tenant_effective: true },
      'billing.provider.nagad.enabled': { global: false, global_effective: false },
    })
    const plan = standDownPlan(p, 't1')
    expect(plan.map((w) => w.key)).toEqual(['payments.bd_card_contingency', 'billing.bd_card_contingency', 'payments.provider.bkash.enabled'])
    expect(plan.every((w) => w.value === null)).toBe(true)
    expect(plan[2]?.why).toBe('Back to its default (on).')
    // the global layer is separate
    expect(standDownPlan(p, null).map((w) => w.key)).toEqual(['billing.provider.nagad.enabled'])
    expect(standDownPlan(panel(), null)).toEqual([])
  })
})

describe('confirmation and billing side', () => {
  it('asks for the workspace slug, or "global" for every workspace', () => {
    expect(confirmWord('dhaka-threads')).toBe('dhaka-threads')
    expect(confirmWord(null)).toBe('global')
  })

  it('reads billing’s side defensively', () => {
    expect(billingSide(null)).toBeNull()
    expect(billingSide({ issuer: 'Lumetrix · Owletly team', currency: 'USD', card_rail_workspaces: 2, platform_credentials: { bkash: true, stripe: false } })).toEqual({
      issuer: 'Lumetrix · Owletly team',
      currency: 'USD',
      holder: undefined,
      mode: undefined,
      cardRailWorkspaces: 2,
      platform: [
        { name: 'bkash', ready: true },
        { name: 'stripe', ready: false },
      ],
    })
  })
})

describe('one workspace in a sentence', () => {
  const on = (v: boolean) => ({ tenant: v, tenant_effective: v })
  it('names the wallets switched off for it, side by side, then the card on both sides', () => {
    const p = panel({
      'payments.provider.bkash.enabled': on(false),
      'billing.provider.bkash.enabled': on(false),
      'payments.bd_card_contingency': on(true),
      'billing.bd_card_contingency': on(true),
    })
    expect(tenantSummary(p, { bangladesh: true, on_card_rail: false })).toBe(
      'bKash is switched off on both sides; shoppers may pay by card here; the card is offered for its Owletly subscription.',
    )
    expect(tenantSummary(panel({ 'payments.provider.nagad.enabled': on(false) }), { bangladesh: true, on_card_rail: true })).toBe(
      'Nagad is switched off for its shoppers; no card payments for shoppers here; its Owletly subscription is paid by wallet; its subscription is on the card rail.',
    )
    expect(tenantSummary(panel(), { bangladesh: false, on_card_rail: false })).toMatch(/not a Bangladeshi workspace/)
  })
  it('keeps a name ending in a full stop from ending the sentence twice', () => {
    expect(endSentence('for Dhaka Threads Ltd.')).toBe('for Dhaka Threads Ltd.')
    expect(endSentence('for Rina’s Closet')).toBe('for Rina’s Closet.')
  })
})
