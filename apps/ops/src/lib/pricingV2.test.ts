import { describe, expect, it } from 'vitest'
import { PRICING } from '../test/fixtures'
import { actionCost, applyV2Drafts, nextPricing, parsePricingSetting, parseTokens, per1000, pricingPatch, v2Changes, v2Currencies, v2Input, v2Key, validatePricing } from './pricingV2'

const base = parsePricingSetting({ pricing: PRICING })!
const key = v2Key

describe('pricing v2 in ops', () => {
  it('reads the setting, keeping every field it does not edit; not configured without products or actions', () => {
    expect(base.status).toBe('proposal')
    expect(v2Currencies(base)).toEqual(['BDT', 'USD', 'AUD'])
    expect(base.products.map((p) => p.code)).toEqual(['keeper', 'erp'])
    expect((base as Record<string, unknown>).buckets).toEqual(PRICING.buckets)
    expect(parsePricingSetting({ pricing: { products: [], actions: [] } })).toBeNull()
    expect(parsePricingSetting({})).toBeNull()
    expect(v2Input(base, { kind: 'tier', code: 'keeper', currency: 'BDT' })).toBe('1290')
    expect(v2Input(base, { kind: 'pack', code: 'pack_1k', currency: 'AUD' })).toBe('4.50')
    expect(v2Input(base, { kind: 'action', code: 'ai_chat' })).toBe('15')
    expect(v2Input(base, { kind: 'plan_tokens', code: 'keeper' })).toBe('16500')
  })

  it('applies typed prices and token counts, lists the changes in page order and leaves Free start and Pay as you go at no fee', () => {
    const drafts = {
      [key({ kind: 'tier', code: 'keeper', currency: 'BDT' })]: '1390',
      [key({ kind: 'tier', code: 'keeper_free', currency: 'BDT' })]: '100',
      [key({ kind: 'plan_tokens', code: 'keeper' })]: '18,000',
      [key({ kind: 'pack', code: 'pack_10k', currency: 'USD' })]: '26.50',
      [key({ kind: 'action', code: 'ai_chat' })]: '12',
    }
    const edited = applyV2Drafts(base, drafts)
    expect(edited.products[0]!.tiers[2]!.prices.BDT).toBe(139_000)
    expect(edited.products[0]!.tiers[0]!.prices.BDT).toBe(0)
    expect(edited.products[0]!.tiers[2]!.tokens_per_period).toBe(18_000)
    expect(v2Changes(base, edited).map((c) => [c.name, c.unit, c.currency ?? '', c.from, c.to])).toEqual([
      ['owlKEEPER · Keeper', 'price', 'BDT', 129_000, 139_000],
      ['owlKEEPER · Keeper', 'tokens a month', '', 16_500, 18_000],
      ['10,000-token pack', 'price', 'USD', 2_700, 2_650],
      ['AI chat', 'tokens', '', 15, 12],
    ])
  })

  it('refuses what owletly-core would refuse: unreadable values, a bundle above its plans, an unpriced pack, an action at zero', () => {
    const drafts = {
      [key({ kind: 'tier', code: 'keeper', currency: 'USD' })]: '29,5x',
      [key({ kind: 'action', code: 'sms' })]: '0',
      [key({ kind: 'plan_tokens', code: 'erp' })]: 'many',
      [key({ kind: 'bundle', code: 'business', currency: 'BDT' })]: '2500',
    }
    const { errors } = validatePricing(applyV2Drafts(base, drafts), drafts)
    expect(errors[key({ kind: 'tier', code: 'keeper', currency: 'USD' })]).toBe('Type an amount like 1290 or 19.50.')
    expect(errors[key({ kind: 'action', code: 'sms' })]).toBe('An action costs at least one token.')
    expect(errors[key({ kind: 'plan_tokens', code: 'erp' })]).toBe('Type a whole number of tokens.')
    expect(errors[key({ kind: 'bundle', code: 'business', currency: 'BDT' })]).toMatch(/^At most its plans’ sum \(.*2,280\)\.$/)
    const unpriced = { ...base, packs: [{ ...base.packs[0]!, prices: { BDT: 10_000, USD: 300 } }, ...base.packs.slice(1)] }
    expect(validatePricing(unpriced).errors[key({ kind: 'pack', code: 'pack_1k', currency: 'AUD' })]).toBe('Every pack needs a AUD price.')
    const approvedNoName = { ...base, status: 'approved' as const, approved_by: '', approved_on: '' }
    expect(validatePricing(approvedNoName).errors.status).toMatch(/name who approved them/)
    expect(validatePricing(base).errors).toEqual({})
  })

  it('a plan whose tokens cost more than the biggest pack’s: refused if it adds nothing else, warned about if it sells features', () => {
    // ERP: Tk 990 for 2,000 tokens is dearer per token than the 100k pack, but it switches on full Shield: a warning
    expect(validatePricing(base).warnings[key({ kind: 'tier', code: 'erp', currency: 'BDT' })]).toMatch(/more than the biggest pack’s .*; its fee also pays for features\.$/)
    const tokensOnly = {
      ...base,
      products: base.products.map((pr) =>
        pr.code !== 'keeper' ? pr : { ...pr, tiers: pr.tiers.map((t) => (t.code === 'keeper' ? { ...t, prices: { ...t.prices, BDT: 2_000_000 }, entitlements: ['checkout', 'closer', 'shield'], features: ['order_page'], seats: 2 } : t)) },
      ),
    }
    expect(validatePricing(tokensOnly).errors[key({ kind: 'tier', code: 'keeper', currency: 'BDT' })]).toMatch(/and the plan adds nothing else\.$/)
    expect(per1000(129_000, 16_500)).toBe(7_818)
    expect(per1000(0, 10)).toBeNull()
    expect(parseTokens('1,500')).toBe(1_500)
    expect(parseTokens('1.5')).toBeNull()
  })

  // The founders' fixes of 2026-12-12: an auto-reply (3 tokens) and an AI chat (15) per customer conversation, charged at
  // the higher type, never both (billing refuses a pair whose cheaper action costs more); the SMS is 8 tokens in Bangladesh
  // and the branded SMS never cheaper.
  it('keeps a customer conversation’s pair in order: an auto-reply never dearer than an AI chat, in any country', () => {
    expect(validatePricing(base).errors).toEqual({})
    const chat = key({ kind: 'action', code: 'ai_chat' })
    const auto = key({ kind: 'action', code: 'auto_reply' })
    const dear = { [auto]: '20' }
    const { errors } = validatePricing(applyV2Drafts(base, dear), dear)
    expect(errors[auto]).toBe('Auto-reply (20) may not cost more than AI chat (15): a conversation pays the higher of the two, never both.')
    expect(errors[chat]).toBe(errors[auto])
    // equal is allowed (an upgrade then charges nothing more)
    expect(validatePricing(applyV2Drafts(base, { [auto]: '15' }), { [auto]: '15' }).errors[auto]).toBeUndefined()
    // a country cost counts too
    const abroad = { ...base, actions: base.actions.map((a) => (a.code === 'auto_reply' ? { ...a, country_tokens: { AU: 16 } } : a)) }
    expect(validatePricing(abroad).errors[auto]).toBe('Auto-reply (16) may not cost more than AI chat (15) in AU: a conversation pays the higher of the two, never both.')
  })

  it('the SMS is 8 tokens in Bangladesh, and a branded SMS cheaper than an SMS is warned about', () => {
    const sms = base.actions.find((a) => a.code === 'sms')!
    const branded = base.actions.find((a) => a.code === 'sms_branded')!
    expect(actionCost(sms, 'BD')).toBe(8)
    expect(actionCost(sms, 'AU')).toBe(10)
    expect(actionCost(sms, 'US')).toBe(20)
    expect(actionCost(branded, 'BD')).toBeGreaterThanOrEqual(actionCost(sms, 'BD'))
    expect(validatePricing(base).warnings[key({ kind: 'action', code: 'sms_branded' })]).toBeUndefined()
    const cheap = { ...base, actions: base.actions.map((a) => (a.code === 'sms_branded' ? { ...a, country_tokens: { BD: 5, AU: 10, default: 20 } } : a)) }
    expect(validatePricing(cheap).warnings[key({ kind: 'action', code: 'sms_branded' })]).toBe('Cheaper than an SMS (5 against 8 in BD): a branded SMS is never cheaper.')
    expect(validatePricing(cheap).errors).toEqual({})
  })

  it('a change to approved prices makes them a proposal again unless the approval is recorded with it', () => {
    const approved = { ...base, status: 'approved' as const, approved_by: 'Founders (A, B)', approved_on: '2026-12-11' }
    const edited = applyV2Drafts(approved, { [key({ kind: 'pack', code: 'pack_1k', currency: 'BDT' })]: '110' })
    expect(nextPricing(approved, edited, null)).toMatchObject({ status: 'proposal', approved_by: '', approved_on: '' })
    expect(nextPricing(approved, approved, null).status).toBe('approved')
    expect(nextPricing(base, edited, { by: ' Founders ', on: '2026-12-12', note: 'D-1129' })).toMatchObject({ status: 'approved', approved_by: 'Founders', approved_on: '2026-12-12', note: 'D-1129' })
    expect(Object.keys(pricingPatch(base))).toEqual(['pricing'])
  })
})
