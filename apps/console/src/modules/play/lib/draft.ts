import { parseMoneyInput } from '@owletly/ui'
import type { CampaignDetail, CampaignInput, CampaignKind, CampaignPatch, Eligibility, PlaySettings, Prize, PrizeInput, PrizePatch, PrizeType, Theme } from '@owletly/sdk/modules/play'
import { minorToInput } from './format'
import { fromDhakaLocalInput, toDhakaLocalInput } from '../../../lib/zone'
import type { OddsPrize } from './odds'

/**
 * Segment colours offered for new prizes: the eight categorical chart hues of the owletly palette, in their validated
 * order (brand/tokens.json `color.chart`, light), so neighbouring segments stay apart for colour-blind shoppers; then
 * the brand's muted ink for "Try again". Prize colours are the merchant's own data (they paint the customer's
 * wheel), so any hex works. (The owletly product colours repeat since D-662 and would give a wheel of twins.)
 */
export const SEGMENT_COLORS = ['#1F9A8A', '#C47F14', '#2450D3', '#228041', '#5048E0', '#D2633A', '#1D85C4', '#B03E86']
/** brand "muted" (kb/brand/brand-guidelines.md §4.1), the conventional colour of a no-prize segment. */
export const NEUTRAL_SEGMENT = '#415F62'

export interface PrizeDraft {
  key: string
  id?: string
  /** Times it came up: > 0 freezes type and terms (prize_locked). */
  awarded: number
  label: string
  label_bn: string
  type: PrizeType
  /** percent_off: percent as typed ("10"). */
  percent: string
  /** amount_off: the amount; gift_product: the gift's cost. Major units as typed. */
  amount: string
  weight: string
  maxAwards: string
  minOrder: string
  validityDays: string
  maxDiscount: string
  cost: string
  color: string
  active: boolean
  giftProductId: string
  giftName: string
}

export interface CampaignDraft {
  kind: CampaignKind
  name: string
  name_bn: string
  startsAt: string
  endsAt: string
  unlimitedBudget: boolean
  budget: string
  maxPlays: string
  newCustomersOnly: boolean
  tags: string[]
  segmentId: string
  theme: Theme
  prizes: PrizeDraft[]
}

let seq = 0
const newKey = () => `p${Date.now().toString(36)}${(seq++).toString(36)}`

export function blankPrize(index: number, type: PrizeType = 'percent_off'): PrizeDraft {
  return {
    key: newKey(),
    awarded: 0,
    label: '',
    label_bn: '',
    type,
    percent: type === 'percent_off' ? '10' : '',
    amount: '',
    weight: '10',
    maxAwards: '',
    minOrder: '',
    validityDays: '',
    maxDiscount: '',
    cost: '',
    color: type === 'nothing' ? NEUTRAL_SEGMENT : (SEGMENT_COLORS[index % SEGMENT_COLORS.length] ?? NEUTRAL_SEGMENT),
    active: true,
    giftProductId: '',
    giftName: '',
  }
}

/** A sensible starting wheel: three prizes with minimum orders and a "Try again" quarter. */
function starterPrizes(): PrizeDraft[] {
  return [
    { ...blankPrize(0), label: '10% off', label_bn: '১০% ছাড়', percent: '10', weight: '30', minOrder: '1000', maxDiscount: '500' },
    { ...blankPrize(1, 'amount_off'), label: '৳100 off', label_bn: '১০০ টাকা ছাড়', amount: '100', weight: '25', minOrder: '800' },
    { ...blankPrize(2, 'free_delivery'), label: 'Free delivery', label_bn: 'ফ্রি ডেলিভারি', weight: '20', minOrder: '500', validityDays: '7' },
    { ...blankPrize(3, 'nothing'), label: 'Try again', label_bn: 'আবার চেষ্টা করুন', weight: '25' },
  ]
}

export function prizeDraftFrom(p: Prize): PrizeDraft {
  return {
    key: p.id,
    id: p.id,
    awarded: p.awarded_count,
    label: p.label,
    label_bn: p.label_bn,
    type: p.type,
    percent: p.type === 'percent_off' ? String(p.value / 100) : '',
    amount: p.type === 'amount_off' || p.type === 'gift_product' ? minorToInput(p.value) : '',
    weight: String(p.weight),
    maxAwards: p.max_awards === null ? '' : String(p.max_awards),
    minOrder: p.min_order_minor ? minorToInput(p.min_order_minor) : '',
    validityDays: p.validity_days === null ? '' : String(p.validity_days),
    maxDiscount: p.max_discount_minor === null ? '' : minorToInput(p.max_discount_minor),
    cost: p.cost_minor === null ? '' : minorToInput(p.cost_minor),
    color: p.color || NEUTRAL_SEGMENT,
    active: p.active,
    giftProductId: p.gift_product_id ?? '',
    giftName: '',
  }
}

export function campaignDraftFrom(c: CampaignDetail): CampaignDraft {
  return {
    kind: c.kind,
    name: c.name,
    name_bn: c.name_bn,
    startsAt: toDhakaLocalInput(c.starts_at),
    endsAt: toDhakaLocalInput(c.ends_at),
    unlimitedBudget: c.budget_minor === null,
    budget: c.budget_minor === null ? '' : minorToInput(c.budget_minor),
    maxPlays: String(c.max_plays_per_contact || 1),
    newCustomersOnly: Boolean(c.eligibility?.new_customers_only),
    tags: c.eligibility?.tags_any ?? [],
    segmentId: c.eligibility?.segment_id ?? '',
    theme: { ...c.theme },
    prizes: [...c.prizes].sort((a, b) => a.sort_order - b.sort_order).map(prizeDraftFrom),
  }
}

export function newCampaignDraft(): CampaignDraft {
  return {
    kind: 'spin_wheel',
    name: '',
    name_bn: '',
    startsAt: '',
    endsAt: '',
    unlimitedBudget: false,
    budget: '20000',
    maxPlays: '1',
    newCustomersOnly: false,
    tags: [],
    segmentId: '',
    theme: { cta_label: 'Spin!', cta_label_bn: 'ঘুরান!' },
    prizes: starterPrizes(),
  }
}

const money = (s: string, currency: string): number | null => {
  if (!s.trim()) return null
  const v = parseMoneyInput(s, currency)
  return v === null ? null : Number(v)
}
const int = (s: string): number | null => (/^\d+$/.test(s.trim()) ? Number(s.trim()) : null)

/** Basis points for a typed percent ("12.5" → 1250); null when not a number. */
function percentToBp(s: string): number | null {
  const n = Number(s.trim().replace('%', ''))
  return s.trim() && Number.isFinite(n) ? Math.round(n * 100) : null
}

export function prizeValueMinor(d: PrizeDraft, currency: string): number {
  switch (d.type) {
    case 'percent_off':
      return percentToBp(d.percent) ?? 0
    case 'amount_off':
    case 'gift_product':
      return money(d.amount, currency) ?? 0
    default:
      return 0
  }
}

export function prizeInputFrom(d: PrizeDraft, index: number, currency: string): PrizeInput {
  const none = d.type === 'nothing'
  const input: PrizeInput = {
    label: d.label.trim(),
    label_bn: d.label_bn.trim(),
    type: d.type,
    value: prizeValueMinor(d, currency),
    weight: int(d.weight) ?? 0,
    max_awards: d.maxAwards.trim() ? int(d.maxAwards) : null,
    color: d.color,
    sort_order: (index + 1) * 10,
    active: d.active,
  }
  if (!none) {
    input.min_order_minor = money(d.minOrder, currency) ?? 0
    input.validity_days = d.validityDays.trim() ? int(d.validityDays) : null
    input.cost_minor = money(d.cost, currency)
    if (d.type === 'percent_off') input.max_discount_minor = money(d.maxDiscount, currency)
    if (d.type === 'gift_product' && d.giftProductId) input.gift_product_id = d.giftProductId
  }
  return input
}

/** Only the fields that changed (prize endpoints are PATCH); frozen fields are never sent for an awarded prize. */
export function prizePatchFrom(orig: Prize, next: PrizeInput): PrizePatch {
  const patch: PrizePatch = {}
  const locked = orig.awarded_count > 0
  if (next.label !== orig.label) patch.label = next.label
  if ((next.label_bn ?? '') !== orig.label_bn) patch.label_bn = next.label_bn
  if (next.weight !== orig.weight) patch.weight = next.weight
  if ((next.max_awards ?? null) !== orig.max_awards) patch.max_awards = next.max_awards ?? null
  if ((next.color ?? '').toLowerCase() !== (orig.color ?? '').toLowerCase()) patch.color = next.color
  if (next.sort_order !== orig.sort_order) patch.sort_order = next.sort_order
  if (next.active !== orig.active) patch.active = next.active
  if (locked) return patch
  if (next.type !== orig.type) patch.type = next.type
  if ((next.value ?? 0) !== orig.value) patch.value = next.value
  if ((next.min_order_minor ?? 0) !== orig.min_order_minor) patch.min_order_minor = next.min_order_minor ?? 0
  if ((next.validity_days ?? null) !== orig.validity_days) patch.validity_days = next.validity_days ?? null
  if ((next.max_discount_minor ?? null) !== orig.max_discount_minor) patch.max_discount_minor = next.max_discount_minor ?? null
  if ((next.cost_minor ?? null) !== orig.cost_minor) patch.cost_minor = next.cost_minor ?? null
  if ((next.gift_product_id ?? null) !== (orig.gift_product_id ?? null)) patch.gift_product_id = next.gift_product_id ?? null
  return patch
}

function cleanTheme(t: Theme): Theme {
  const out: Theme = {}
  for (const [k, v] of Object.entries(t) as [keyof Theme, Theme[keyof Theme]][]) {
    if (typeof v === 'string') {
      if (v.trim()) (out as Record<string, unknown>)[k] = v.trim()
    } else if (v !== undefined) (out as Record<string, unknown>)[k] = v
  }
  return out
}

function eligibilityFrom(d: CampaignDraft): Partial<Eligibility> {
  const e: Partial<Eligibility> = { new_customers_only: d.newCustomersOnly }
  if (d.tags.length) e.tags_any = d.tags
  if (d.segmentId) e.segment_id = d.segmentId
  return e
}

export function campaignInputFrom(d: CampaignDraft, currency: string): CampaignInput {
  return {
    kind: d.kind,
    name: d.name.trim(),
    name_bn: d.name_bn.trim(),
    starts_at: fromDhakaLocalInput(d.startsAt),
    ends_at: fromDhakaLocalInput(d.endsAt),
    budget_minor: d.unlimitedBudget ? null : (money(d.budget, currency) ?? 0),
    currency,
    max_plays_per_contact: int(d.maxPlays) ?? 1,
    eligibility: eligibilityFrom(d),
    theme: cleanTheme(d.theme),
    prizes: d.prizes.map((p, i) => prizeInputFrom(p, i, currency)),
  }
}

/** The campaign fields that changed, for PATCH (eligibility and theme are whole objects, sent when changed). */
export function campaignPatchFrom(orig: CampaignDetail, d: CampaignDraft): CampaignPatch {
  const next = campaignInputFrom(d, orig.currency)
  const patch: CampaignPatch = {}
  if (orig.status === 'draft' && next.kind !== orig.kind) patch.kind = next.kind
  if (next.name !== orig.name) patch.name = next.name
  if ((next.name_bn ?? '') !== orig.name_bn) patch.name_bn = next.name_bn
  const same = (a: string | null | undefined, b: string | null | undefined) => (a ? Date.parse(a) : null) === (b ? Date.parse(b) : null)
  if (!same(next.starts_at, orig.starts_at)) patch.starts_at = next.starts_at ?? null
  if (!same(next.ends_at, orig.ends_at)) patch.ends_at = next.ends_at ?? null
  if ((next.budget_minor ?? null) !== orig.budget_minor) patch.budget_minor = next.budget_minor ?? null
  if (next.max_plays_per_contact !== orig.max_plays_per_contact) patch.max_plays_per_contact = next.max_plays_per_contact
  const elig = next.eligibility ?? {}
  const origElig = { new_customers_only: Boolean(orig.eligibility?.new_customers_only), tags_any: orig.eligibility?.tags_any ?? [], segment_id: orig.eligibility?.segment_id ?? '' }
  if (
    Boolean(elig.new_customers_only) !== origElig.new_customers_only ||
    JSON.stringify(elig.tags_any ?? []) !== JSON.stringify(origElig.tags_any) ||
    (elig.segment_id ?? '') !== origElig.segment_id
  )
    patch.eligibility = elig
  if (JSON.stringify(cleanTheme(d.theme)) !== JSON.stringify(cleanTheme(orig.theme))) patch.theme = cleanTheme(d.theme)
  return patch
}

/** Client checks that save a round trip; the server validates everything again. Keys are server field paths. */
export function validateDraft(d: CampaignDraft, currency: string): Record<string, string> {
  const e: Record<string, string> = {}
  if (!d.name.trim()) e.name = 'Give the campaign a name your team will recognise.'
  if (!d.unlimitedBudget && d.budget.trim() && money(d.budget, currency) === null) e.budget_minor = 'Type an amount like 20000, or tick “No limit”.'
  const plays = int(d.maxPlays)
  if (plays === null || plays < 1 || plays > 100) e.max_plays_per_contact = 'A whole number from 1 to 100.'
  const s = fromDhakaLocalInput(d.startsAt)
  const en = fromDhakaLocalInput(d.endsAt)
  if (s && en && Date.parse(en) <= Date.parse(s)) e.ends_at = 'The end must be after the start.'
  if (d.prizes.length > 24) e.prizes = 'At most 24 prizes.'
  d.prizes.forEach((p, i) => {
    const k = `prizes[${i}].`
    if (!p.label.trim()) e[`${k}label`] = 'Name the prize the way customers will read it.'
    const w = int(p.weight)
    if (w === null || w > 1_000_000) e[`${k}weight`] = 'A whole number, 0 or more.'
    if (p.type === 'percent_off') {
      const v = percentToBp(p.percent)
      if (v === null || v < 1 || v > 10000) e[`${k}value`] = 'A percent between 0.01 and 100.'
    }
    if (p.type === 'amount_off' && !(money(p.amount, currency) ?? 0)) e[`${k}value`] = 'Type the amount off, like 100.'
    if (p.type === 'gift_product') {
      if (!p.giftProductId) e[`${k}gift_product_id`] = 'Pick the gift product.'
      if (p.amount.trim() && money(p.amount, currency) === null) e[`${k}value`] = 'Type the gift’s cost, like 350.'
    }
    if (p.maxAwards.trim() && int(p.maxAwards) === null) e[`${k}max_awards`] = 'A whole number, or empty for no limit.'
    if (p.type !== 'nothing') {
      if (p.minOrder.trim() && money(p.minOrder, currency) === null) e[`${k}min_order_minor`] = 'Type an amount like 1000.'
      const vd = p.validityDays.trim() ? int(p.validityDays) : 1
      if (vd === null || vd < 1 || vd > 365) e[`${k}validity_days`] = 'Days from 1 to 365, or empty for the default.'
      if (p.maxDiscount.trim() && !(money(p.maxDiscount, currency) ?? 0)) e[`${k}max_discount_minor`] = 'A positive amount, or empty for no cap.'
      if (p.cost.trim() && money(p.cost, currency) === null) e[`${k}cost_minor`] = 'Type an amount, or leave it empty.'
    }
  })
  return e
}

/** Expected cost of one award (kb/architecture/modules/play.md §3.2), for the live odds summary while editing. */
export function expectedCost(d: PrizeDraft, settings: Pick<PlaySettings, 'assumed_order_value_minor' | 'assumed_delivery_cost_minor'>, currency: string): number {
  const cost = money(d.cost, currency)
  if (cost !== null && d.type !== 'nothing') return cost
  switch (d.type) {
    case 'percent_off': {
      const base = Math.max(settings.assumed_order_value_minor, money(d.minOrder, currency) ?? 0)
      const c = Math.round((base * (percentToBp(d.percent) ?? 0)) / 10000)
      const cap = money(d.maxDiscount, currency)
      return cap !== null && c > cap ? cap : c
    }
    case 'amount_off':
    case 'gift_product':
      return money(d.amount, currency) ?? 0
    case 'free_delivery':
      return settings.assumed_delivery_cost_minor
    default:
      return 0
  }
}

/** Drafts → the odds model (stock as configured; awarded counts from the server). */
export function oddsPrizesFrom(drafts: PrizeDraft[], settings: Pick<PlaySettings, 'assumed_order_value_minor' | 'assumed_delivery_cost_minor'>, currency: string): OddsPrize[] {
  return drafts.map((d) => ({
    id: d.key,
    label: d.label || 'Untitled prize',
    type: d.type,
    weight: int(d.weight) ?? 0,
    active: d.active,
    max_awards: d.maxAwards.trim() ? int(d.maxAwards) : null,
    awarded_count: d.awarded,
    expected_cost_minor: expectedCost(d, settings, currency),
  }))
}
