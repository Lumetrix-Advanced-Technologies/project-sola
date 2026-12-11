import { describe, expect, it } from 'vitest'
import type { CampaignDetail, Prize } from '@owletly/sdk/modules/play'
import { blankPrize, campaignDraftFrom, campaignInputFrom, campaignPatchFrom, expectedCost, prizeDraftFrom, prizeInputFrom, prizePatchFrom, validateDraft } from './draft'

const settings = { assumed_order_value_minor: 250000, assumed_delivery_cost_minor: 12000 }

const prize = (over: Partial<Prize> = {}): Prize => ({
  id: 'p1',
  campaign_id: 'c1',
  label: '10% off',
  label_bn: '১০% ছাড়',
  type: 'percent_off',
  value: 1000,
  weight: 30,
  max_awards: null,
  awarded_count: 0,
  min_order_minor: 100000,
  validity_days: 14,
  max_discount_minor: 50000,
  cost_minor: null,
  color: '#F26B0F',
  sort_order: 10,
  active: true,
  created_at: '2026-11-01T00:00:00Z',
  updated_at: '2026-11-01T00:00:00Z',
  expected_cost_minor: 25000,
  available: true,
  ...over,
})

const campaign = (over: Partial<CampaignDetail> = {}): CampaignDetail => ({
  id: 'c1',
  kind: 'spin_wheel',
  name: 'Winter Spin',
  name_bn: 'শীতের স্পিন',
  status: 'active',
  phase: 'live',
  starts_at: '2026-11-05T06:00:00Z',
  ends_at: null,
  budget_minor: 6000000,
  spent_minor: 248000,
  currency: 'BDT',
  max_plays_per_contact: 1,
  eligibility: { new_customers_only: false },
  theme: { brand_name: 'Dhaka Threads', primary: '#CA8A04' },
  plays_count: 20,
  awards_count: 15,
  started_at: '2026-11-05T06:00:00Z',
  ended_at: null,
  version: 3,
  created_at: '2026-11-04T00:00:00Z',
  updated_at: '2026-11-04T00:00:00Z',
  prizes: [prize()],
  ...over,
})

describe('prize drafts', () => {
  it('round-trips a prize: percent as basis points, money as minor units', () => {
    const d = prizeDraftFrom(prize())
    expect(d.percent).toBe('10')
    expect(d.minOrder).toBe('1000')
    expect(d.maxDiscount).toBe('500')
    const input = prizeInputFrom(d, 0, 'BDT')
    expect(input).toMatchObject({ type: 'percent_off', value: 1000, weight: 30, min_order_minor: 100000, max_discount_minor: 50000, validity_days: 14, sort_order: 10 })
    expect(prizePatchFrom(prize(), input)).toEqual({})
  })

  it('a "Try again" prize carries no voucher terms', () => {
    const input = prizeInputFrom({ ...blankPrize(0, 'nothing'), label: 'Try again', weight: '25' }, 3, 'BDT')
    expect(input).toEqual(expect.objectContaining({ type: 'nothing', value: 0, weight: 25, sort_order: 40 }))
    expect(input.min_order_minor).toBeUndefined()
    expect(input.validity_days).toBeUndefined()
    expect(input.cost_minor).toBeUndefined()
  })

  it('never sends frozen terms for an awarded prize', () => {
    const orig = prize({ awarded_count: 6 })
    const d = { ...prizeDraftFrom(orig), percent: '20', weight: '40', label: '20% off' }
    const patch = prizePatchFrom(orig, prizeInputFrom(d, 0, 'BDT'))
    expect(patch).toEqual({ label: '20% off', weight: 40 })
  })

  it('expected cost follows the server formula', () => {
    const d = prizeDraftFrom(prize())
    // 10% of max(2500, 1000) = 250, capped at 500 → 250
    expect(expectedCost(d, settings, 'BDT')).toBe(25000)
    expect(expectedCost({ ...d, maxDiscount: '100' }, settings, 'BDT')).toBe(10000)
    expect(expectedCost({ ...blankPrize(0, 'free_delivery') }, settings, 'BDT')).toBe(12000)
    expect(expectedCost({ ...blankPrize(0, 'amount_off'), amount: '100', cost: '80' }, settings, 'BDT')).toBe(8000)
  })
})

describe('campaign drafts', () => {
  it('an untouched campaign produces an empty patch', () => {
    const c = campaign()
    expect(campaignPatchFrom(c, campaignDraftFrom(c))).toEqual({})
  })

  it('only changed fields are patched; budget "No limit" sends null', () => {
    const c = campaign()
    const d = { ...campaignDraftFrom(c), name: 'Winter Spin 2', unlimitedBudget: true, newCustomersOnly: true }
    const patch = campaignPatchFrom(c, d)
    expect(patch).toEqual({ name: 'Winter Spin 2', budget_minor: null, eligibility: { new_customers_only: true } })
  })

  it('the kind only changes while the campaign is a draft', () => {
    const live = campaign()
    expect(campaignPatchFrom(live, { ...campaignDraftFrom(live), kind: 'scratch_card' }).kind).toBeUndefined()
    const draft = campaign({ status: 'draft', phase: 'draft' })
    expect(campaignPatchFrom(draft, { ...campaignDraftFrom(draft), kind: 'scratch_card' }).kind).toBe('scratch_card')
  })

  it('schedules are read and written as Dhaka time', () => {
    const d = campaignDraftFrom(campaign())
    expect(d.startsAt).toBe('2026-11-05T12:00')
    const input = campaignInputFrom({ ...d, endsAt: '2026-12-31T23:30' }, 'BDT')
    expect(input.ends_at).toBe('2026-12-31T17:30:00.000Z')
  })

  it('validation names the server field paths', () => {
    const d = { ...campaignDraftFrom(campaign()), name: ' ', maxPlays: '0' }
    d.prizes = [{ ...d.prizes[0]!, label: '', percent: '120' }]
    const e = validateDraft(d, 'BDT')
    expect(Object.keys(e).sort()).toEqual(['max_plays_per_contact', 'name', 'prizes[0].label', 'prizes[0].value'])
  })
})

describe('segment colours (Owletly palette)', () => {
  it('offers eight distinct hues so a new wheel never has twin neighbours', async () => {
    const { SEGMENT_COLORS, NEUTRAL_SEGMENT } = await import('./draft')
    expect(new Set(SEGMENT_COLORS.map((c) => c.toLowerCase())).size).toBe(SEGMENT_COLORS.length)
    expect(SEGMENT_COLORS).not.toContain(NEUTRAL_SEGMENT)
  })
})
