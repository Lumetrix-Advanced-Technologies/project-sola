import { describe, expect, it } from 'vitest'
import type { Product, TokenAction, TokenBucket, TokenLedgerRow } from '@owletly/sdk/modules/billing'
import {
  actionName,
  actionMoney,
  aiChatsText,
  allowanceLeft,
  autoReplyTokens,
  billedLabel,
  conversationPriceText,
  conversationsText,
  isUpgrade,
  ledgerReason,
  bestValuePack,
  biggerPacksCheaper,
  bucketTitle,
  businessDaysText,
  initialTiers,
  lastDayText,
  lastDays,
  ledgerText,
  packRefundText,
  packRefundWindowPassedText,
  localEquivalent,
  lowerFirst,
  pickableProducts,
  planTokensText,
  plansBelowPacks,
  publicText,
  rolloverText,
  sameTiers,
  showTokenBanner,
  spendingOrderText,
  statementRows,
  tierHighlights,
  tierList,
  tierPriceText,
  tokenBanner,
  tokenLifetimes,
  tokenBannerKey,
  tokenRefundRule,
  tokensText,
  usageByDay,
  zeroBalanceRows,
} from './tokens'

const balance = (over: Partial<{ available: number; low: boolean; empty: boolean; allowance: number }> = {}) => ({
  mode: 'shadow' as const,
  available: 12000,
  left: 12000,
  held: 0,
  debt: 0,
  allowance: 16500,
  low_at: 3300,
  low: false,
  empty: false,
  ...over,
})

const actions: TokenAction[] = [
  { code: 'ai_chat', name: 'AI chat', tokens: 15, reserve: false, availability: 'available', at_zero: 'the AI stops; quick replies answer and the thread goes to a person', price_minor: 150, supersedes: 'auto_reply' },
  { code: 'auto_reply', name: 'Auto-reply', tokens: 3, reserve: false, availability: 'available', price_minor: 30 },
  { code: 'confirmation_call', name: 'Confirmation call', tokens: 30, reserve: true, availability: 'coming_soon', at_zero: 'calls pause', price_minor: 300 },
  { code: 'shield_full_check', name: 'Full Shield check', tokens: 10, reserve: false, availability: 'available', at_zero: 'the basic check runs instead.', price_minor: 100 },
  { code: 'sms', name: 'SMS', tokens: 5, reserve: false, availability: 'coming_soon', price_minor: 50 },
]

const keeper: Product = {
  code: 'keeper',
  name: 'owlKEEPER',
  availability: 'available',
  tiers: [
    { code: 'keeper_free', kind: 'free', name: 'Free start', monthly_minor: 0, yearly_minor: 0, tokens_per_period: 0, free_start_tokens: 1500, equivalent: '100 AI chats, once', seats: 1, entitlements: ['checkout', 'closer'], features: ['order_page', 'basic_fraud_check'] },
    { code: 'keeper_payg', kind: 'payg', name: 'Pay as you go', monthly_minor: 0, yearly_minor: 0, tokens_per_period: 0, seats: 2, entitlements: ['checkout', 'closer', 'shield'], features: ['order_page', 'basic_fraud_check', 'full_shield_per_check'] },
    { code: 'keeper', kind: 'plan', name: 'Keeper', recommended: true, monthly_minor: 129000, yearly_minor: 1290000, tokens_per_period: 16500, equivalent: '1,000 AI chats and 50 confirmation calls', seats: 3, entitlements: ['checkout', 'closer', 'shield'], features: ['order_page', 'basic_fraud_check', 'full_shield'] },
  ],
}
const pos: Product = {
  code: 'pos',
  name: 'owlERP POS',
  availability: 'coming_soon',
  tiers: [{ code: 'pos_outlet', kind: 'add_on', name: 'POS outlet', per: 'outlet', monthly_minor: 69000, yearly_minor: 690000, tokens_per_period: 0, seats: 0, entitlements: ['pos'], features: [] }],
}
const erp: Product = {
  code: 'erp',
  name: 'owlERP',
  availability: 'available',
  tiers: [
    { code: 'erp_free', kind: 'free', name: 'Free start', monthly_minor: 0, yearly_minor: 0, tokens_per_period: 0, seats: 1, entitlements: ['base'], features: [] },
    { code: 'erp', kind: 'plan', name: 'ERP', monthly_minor: 99000, yearly_minor: 990000, tokens_per_period: 2000, seats: 3, entitlements: ['base'], features: [], current: true },
  ],
}

describe('token words', () => {
  it('counts tokens and the AI chats they buy, rounded down', () => {
    expect(tokensText(1)).toBe('1 token')
    expect(tokensText(12340)).toBe('12,340 tokens')
    expect(aiChatsText(1499)).toBe('about 99 AI chats')
    expect(aiChatsText(15)).toBe('about 1 AI chat')
    expect(aiChatsText(-20)).toBe('about 0 AI chats')
  })

  it('names actions from the catalogue first, then the known list, then the code', () => {
    expect(actionName('ai_chat', [{ code: 'ai_chat', name: 'AI conversation' }])).toBe('AI conversation')
    expect(actionName('whatsapp_marketing')).toBe('WhatsApp promotion')
    expect(actionName('new_thing')).toBe('New thing')
  })

  it('says the spending order the way billing applies it', () => {
    expect(spendingOrderText(['free_start', 'grant', 'plan', 'pack'])).toBe(
      'Welcome tokens, then tokens from Owletly, then plan tokens, then packs; inside each, the tokens that expire soonest go first.',
    )
    expect(spendingOrderText([])).toMatch(/^Welcome tokens, then/)
  })

  it('names buckets by where they came from', () => {
    const b = (over: Partial<TokenBucket>): TokenBucket => ({ id: 'b', source: 'pack', tokens_granted: 10000, tokens_left: 4000, value_minor: 0, value_left_minor: 0, expires_at: '', state: 'open', created_at: '', ...over })
    expect(bucketTitle(b({}))).toBe('10,000-token pack')
    expect(bucketTitle(b({ source: 'grant', grant_kind: 'alpha' }))).toBe('From Owletly (alpha testing)')
    expect(bucketTitle(b({ source: 'plan', tier: 'keeper_pro' }), { tier: (c) => (c === 'keeper_pro' ? 'Keeper Pro' : undefined) })).toBe('Keeper Pro plan')
    expect(bucketTitle(b({ source: 'free_start', product: 'keeper' }), { product: () => 'owlKEEPER' })).toBe('Welcome tokens · owlKEEPER')
  })

  it('reads ledger rows as words, with the action when there is one', () => {
    expect(ledgerText({ kind: 'consume', action: 'ai_chat' }, actions)).toBe('Used · AI chat')
    expect(ledgerText({ kind: 'grant', source: 'plan' })).toBe('Added · Plan tokens')
    expect(ledgerText({ kind: 'would_refuse', action: 'sms' })).toBe('Would have paused · SMS')
    expect(ledgerText({ kind: 'expire' })).toBe('Expired')
  })

  it('measures the allowance left only when there is one', () => {
    expect(allowanceLeft({ available: 4125, allowance: 16500 })).toBe(0.25)
    expect(allowanceLeft({ available: 20000, allowance: 16500 })).toBe(1)
    expect(allowanceLeft({ available: 500, allowance: 0 })).toBeNull()
  })
})

describe('the balance notice', () => {
  it('stays quiet while tokens are not counted or the balance is healthy', () => {
    expect(tokenBanner({ mode: 'off', balance: balance({ empty: true, available: 0 }) })).toBeNull()
    expect(tokenBanner({ mode: 'enforce', balance: balance() })).toBeNull()
    expect(tokenBanner(undefined)).toBeNull()
  })

  it('warns about a low balance with what is left, and may be hidden for the day', () => {
    const c = tokenBanner({ mode: 'shadow', balance: balance({ low: true, available: 1200 }) })!
    expect(c).toMatchObject({ level: 'low', tone: 'degraded', dismissible: true })
    expect(c.text).toBe('1,200 tokens left (about 80 AI chats).')
  })

  it('a used-up balance under enforce says what paused and that orders keep working, and cannot be hidden', () => {
    const c = tokenBanner({ mode: 'enforce', balance: balance({ empty: true, low: true, available: 0 }) })!
    expect(c).toMatchObject({ level: 'empty', tone: 'down', dismissible: false })
    expect(c.text).toMatch(/Orders, checkout and stock sync keep working/)
    const shadow = tokenBanner({ mode: 'shadow', balance: balance({ empty: true, available: 0 }) })!
    expect(shadow).toMatchObject({ level: 'empty', dismissible: true })
    expect(shadow.text).toMatch(/Nothing is paused/)
  })

  it('is kept per level and day, and off the billing pages', () => {
    expect(tokenBannerKey('low', new Date('2026-12-11T10:00:00Z'))).toBe('owletly.tokens.banner.low.2026-12-11')
    expect(showTokenBanner('/sales/orders')).toBe(true)
    expect(showTokenBanner('/billing')).toBe(false)
    expect(showTokenBanner('/billing/tokens')).toBe(false)
    expect(showTokenBanner('/billingx')).toBe(true)
  })
})

describe('usage by day', () => {
  it('fills every day of the span in the workspace zone and stacks the actions of a day', () => {
    const bars = usageByDay({
      from: '2026-12-07T18:00:00Z', // 8 Dec 00:00 in Dhaka
      to: '2026-12-10T18:00:00Z', // 11 Dec 00:00 in Dhaka (exclusive)
      timezone: 'Asia/Dhaka',
      days: [
        { date: '2026-12-08', action: 'ai_chat', count: 2, tokens: 30, would_refuse: 0 },
        { date: '2026-12-10', action: 'ai_chat', count: 1, tokens: 15, would_refuse: 0 },
        { date: '2026-12-10', action: 'shield_full_check', count: 3, tokens: 30, would_refuse: 0 },
      ],
    })
    expect(bars.map((b) => b.date)).toEqual(['2026-12-08', '2026-12-09', '2026-12-10'])
    expect(bars.map((b) => b.total)).toEqual([30, 0, 45])
    expect(bars[2]!.parts).toEqual([
      { action: 'ai_chat', tokens: 15 },
      { action: 'shield_full_check', tokens: 30 },
    ])
  })

  it('asks for the last N days up to the end of today in the zone', () => {
    expect(lastDays(30, 'Asia/Dhaka', new Date('2026-12-11T20:00:00Z'))).toEqual({ from: '2026-11-13', to: '2026-12-13' })
    expect(lastDays(7, 'UTC', new Date('2026-12-11T20:00:00Z'))).toEqual({ from: '2026-12-05', to: '2026-12-12' })
  })
})

describe('the statement download', () => {
  it('writes one row per entry with a header, signed tokens and the reason', () => {
    const rows: TokenLedgerRow[] = [
      { id: '1', at: '2026-12-10T05:00:00Z', kind: 'consume', action: 'ai_chat', action_id: 'w1', tokens: -15, value_minor: 0, actor: 'system', source: 'free_start' },
      { id: '2', at: '2026-12-09T04:30:00Z', kind: 'grant', tokens: 100000, value_minor: 0, actor: 'operator', source: 'grant', reason: 'Alpha month' },
    ]
    const out = statementRows(rows, 'Asia/Dhaka', actions)
    expect(out[0]).toEqual(['Date', 'Entry', 'Action', 'Conversation billed as', 'Tokens', 'From', 'Reason', 'Reference'])
    expect(out[1]).toEqual(['2026-12-10 11:00', 'Used', 'AI chat', '', -15, 'Welcome tokens', '', 'w1'])
    expect(out[2]).toEqual(['2026-12-09 10:30', 'Added', '', '', 100000, 'From Owletly', 'Alpha month', ''])
  })

  // 2026-12-12: each customer conversation's rows say what it was billed as; an upgrade row says it charged the difference
  it('labels each customer conversation “Auto-reply” or “AI chat” and explains an upgrade', () => {
    const rows: TokenLedgerRow[] = [
      { id: '3', at: '2026-12-12T04:05:00Z', kind: 'consume', action: 'ai_chat', action_id: 'msg:x', tokens: -12, value_minor: 0, actor: 'system', source: 'plan', billed: 'ai_chat', upgrade: true, reason: 'upgrade from auto_reply' },
      { id: '2', at: '2026-12-12T04:00:00Z', kind: 'consume', action: 'auto_reply', action_id: 'msg:x', tokens: -3, value_minor: 0, actor: 'system', source: 'plan', billed: 'ai_chat' },
      { id: '1', at: '2026-12-12T03:00:00Z', kind: 'consume', action: 'auto_reply', action_id: 'msg:y', tokens: -3, value_minor: 0, actor: 'system', source: 'plan', billed: 'auto_reply' },
    ]
    const out = statementRows(rows, 'Asia/Dhaka', actions)
    expect(out[1]).toEqual(['2026-12-12 10:05', 'Used', 'Upgrade to AI chat', 'AI chat', -12, 'Plan tokens', 'Began as an auto-reply, then the AI replied: only the difference is charged, never both.', 'msg:x'])
    expect(out[2]).toEqual(['2026-12-12 10:00', 'Used', 'Auto-reply', 'AI chat', -3, 'Plan tokens', '', 'msg:x'])
    expect(out[3]).toEqual(['2026-12-12 09:00', 'Used', 'Auto-reply', 'Auto-reply', -3, 'Plan tokens', '', 'msg:y'])
    // the conversation x was charged 3 + 12 = 15, never 18
    expect(rows.filter((r) => r.action_id === 'msg:x').reduce((n, r) => n + r.tokens, 0)).toBe(-15)
    // N-05: on the page each row's text agrees with its conversation's badge: the first row of x says it was upgraded later
    expect(rows.map((r) => ledgerText(r, actions))).toEqual(['Used · Upgrade to AI chat', 'Used · Auto-reply, then upgraded to AI chat', 'Used · Auto-reply'])
    expect(ledgerText({ kind: 'consume', action: 'auto_reply', billed: 'ai_chat' })).toBe('Used · Auto-reply, then upgraded to AI chat')
    // an AI chat billed as one, or a row outside a conversation, reads as before
    expect(ledgerText({ kind: 'consume', action: 'ai_chat', billed: 'ai_chat' }, actions)).toBe('Used · AI chat')
    expect(ledgerText({ kind: 'consume', action: 'shield_full_check', billed: 'ai_chat' }, actions)).toBe('Used · Full Shield check')
  })
})

describe('customer conversations (founders, 2026-12-12)', () => {
  it('prices them per customer conversation in the founders’ words, never per reply', () => {
    expect(conversationPriceText(actions, 'BDT')).toMatch(/^AI chat ৳\s?1\.50 per customer conversation \(one customer, up to 24 hours or 20 replies\); auto-reply only ৳\s?0\.30$/)
    // a catalogue without auto-replies prices the AI chat alone; one without AI chats says nothing
    expect(conversationPriceText(actions.filter((a) => a.code !== 'auto_reply'), 'BDT')).toMatch(/^AI chat ৳\s?1\.50 per customer conversation \(one customer, up to 24 hours or 20 replies\)$/)
    expect(conversationPriceText(actions.filter((a) => a.code !== 'ai_chat'), 'BDT')).toBe('')
    expect(conversationPriceText(actions, 'USD')).toMatch(/^AI chat (US)?\$1\.50 per customer conversation/)
    expect(conversationPriceText(actions, 'USD')).not.toMatch(/per (AI )?reply/)
  })

  it('prices a few tokens abroad exactly, never rounded down to a whole cent', () => {
    const auto = actions.find((a) => a.code === 'auto_reply')!
    // 3 tokens at US$6 per 1,000 (the smallest pack) are 1.8 cents; the catalogue's whole-cent price says 1
    expect(actionMoney({ ...auto, price_minor: 1 }, 'USD', 600)).toMatch(/^(US)?\$0\.018$/)
    expect(actionMoney({ ...auto, price_minor: 2 }, 'AUD', 900)).toMatch(/^(A\$|AUD )0\.027$/)
    expect(actionMoney({ tokens: 15, price_minor: 9 }, 'USD', 600)).toMatch(/^(US)?\$0\.09$/)
    expect(actionMoney({ tokens: 1, price_minor: 0 }, 'USD', 600)).toMatch(/^(US)?\$0\.006$/)
    expect(actionMoney({ tokens: 15, price_minor: 150 }, 'BDT', 10_000)).toMatch(/^৳\s?1\.50$/)
    // without a rate, the catalogue's price
    expect(actionMoney({ tokens: 3, price_minor: 30 }, 'BDT')).toMatch(/^৳\s?0\.30$/)
    expect(conversationPriceText(actions, 'USD', 600)).toMatch(/^AI chat (US)?\$0\.09 per customer conversation \(one customer, up to 24 hours or 20 replies\); auto-reply only (US)?\$0\.018$/)
  })

  it('says what a balance buys in AI chats and, when sold, in auto-reply conversations', () => {
    expect(autoReplyTokens(actions)).toBe(3)
    expect(autoReplyTokens([])).toBe(0)
    expect(conversationsText(12_000, 15, 3)).toBe('about 800 AI chats or 4,000 auto-reply conversations')
    expect(conversationsText(12_000, 15, 0)).toBe('about 800 AI chats')
    expect(conversationsText(3, 15, 3)).toBe('about 0 AI chats or 1 auto-reply conversation')
  })

  it('reads upgrade rows and their reason in words; other reasons lose their decision codes', () => {
    expect(ledgerText({ kind: 'consume', action: 'ai_chat', upgrade: true }, actions)).toBe('Used · Upgrade to AI chat')
    expect(ledgerText({ kind: 'consume', action: 'auto_reply' }, actions)).toBe('Used · Auto-reply')
    expect(ledgerText({ kind: 'consume', action: 'auto_reply' })).toBe('Used · Auto-reply')
    // an older server: the reason alone marks the upgrade
    expect(isUpgrade({ action: 'ai_chat', reason: 'upgrade from auto_reply' })).toBe(true)
    expect(isUpgrade({ action: 'ai_chat' })).toBe(false)
    expect(ledgerReason({ action: 'ai_chat', upgrade: true, reason: 'upgrade from auto_reply' })).not.toMatch(/auto_reply/)
    expect(ledgerReason({ reason: 'rolled over (D-1131)' })).toBe('rolled over')
    expect(billedLabel({ billed: 'auto_reply' })).toBe('Auto-reply')
    expect(billedLabel({})).toBeUndefined()
  })
})

describe('what happens at zero', () => {
  it('lists the actions that pause, available ones first, as sentences', () => {
    const rows = zeroBalanceRows(actions)
    expect(rows.map((r) => r.code)).toEqual(['ai_chat', 'shield_full_check', 'confirmation_call'])
    expect(rows[0]!.atZero).toBe('The AI stops; quick replies answer and the thread goes to a person.')
    expect(rows[1]!.atZero).toBe('The basic check runs instead.')
    expect(rows[2]!.soon).toBe(true)
  })
})

describe('the plan picker', () => {
  it('prices tiers the way the founder’s table reads', () => {
    expect(tierPriceText(keeper.tiers[0]!, 'BDT')).toBe('Free')
    expect(tierPriceText(keeper.tiers[1]!, 'BDT')).toBe('No monthly fee')
    expect(tierPriceText(keeper.tiers[2]!, 'BDT')).toMatch(/^৳\s?1,290 a month$/)
    expect(tierPriceText(keeper.tiers[2]!, 'BDT', 'year')).toMatch(/12,900 a year$/)
    expect(tierPriceText(pos.tiers[0]!, 'BDT')).toMatch(/690 a month per outlet$/)
  })

  it('shows a tier’s tokens, what they buy, seats and what it adds over the tier before', () => {
    const free = tierHighlights(keeper.tiers[0]!, { actions, product: 'keeper', currency: 'BDT' })
    expect(free[0]).toBe('1,500 tokens once (100 AI chats)')
    expect(free).toContain('Order pages')
    const payg = tierHighlights(keeper.tiers[1]!, { previous: keeper.tiers[0], actions, product: 'keeper', currency: 'BDT' })
    // customer conversations priced per conversation in the founders' words (2026-12-12), never per reply; coming-soon
    // calls are not offered as a price yet
    expect(payg[0]).toMatch(/^AI chat ৳\s?1\.50 per customer conversation \(one customer, up to 24 hours or 20 replies\); auto-reply only ৳\s?0\.30$/)
    expect(payg[1]).toMatch(/^Pay per action: Full Shield check ৳\s?1$/)
    expect(payg.join(' ')).not.toMatch(/per reply/)
    expect(payg).toContain('2 seats')
    expect(payg).toContain('Adds full Shield per check')
    const plan = tierHighlights(keeper.tiers[2]!, { previous: keeper.tiers[1], actions, product: 'keeper', currency: 'BDT' })
    expect(plan[0]).toBe('16,500 tokens a month: 1,000 AI chats and 50 confirmation calls')
    expect(plan).toContain('3 seats')
  })

  // N-02: the Plans page said "Adds aI listing drafts"
  it('keeps acronyms and names capitalised after “Adds”', () => {
    const tier = (code: string, features: string[]) => ({ ...keeper.tiers[2]!, code, kind: 'plan' as const, seats: 0, tokens_per_period: 0, features })
    const ctx = { previous: tier('connect_free', ['stock_sync']), actions, product: 'connect', currency: 'BDT' }
    expect(tierHighlights(tier('connect', ['stock_sync', 'ai_drafts_per_draft', 'marketplaces']), ctx)).toEqual(['Adds AI listing drafts (per draft, coming soon)', 'Marketplaces'])
    expect(tierHighlights(tier('connect', ['stock_sync', 'marketplaces']), ctx)).toEqual(['Adds marketplaces'])
    expect(tierHighlights(tier('erp', ['stock_sync', 'vat_reports']), ctx)).toEqual(['Adds VAT reports'])
    expect(tierHighlights(tier('try', ['stock_sync', 'viewer_3d']), ctx)).toEqual(['Adds 3D and 360 viewer'])
    expect(lowerFirst('SMS updates')).toBe('SMS updates')
    expect(lowerFirst('POS outlet')).toBe('POS outlet')
    expect(lowerFirst('WhatsApp updates')).toBe('WhatsApp updates')
    expect(lowerFirst('Shield checks')).toBe('Shield checks')
    expect(lowerFirst('Full Shield per check')).toBe('full Shield per check')
    expect(lowerFirst('Official WhatsApp API')).toBe('official WhatsApp API')
    expect(lowerFirst('A pack')).toBe('a pack')
    expect(lowerFirst('')).toBe('')
  })

  it('shows the founder’s equivalents with the taka sign at home and a plain AI-chat count abroad; hides decision codes', () => {
    expect(localEquivalent('1,000 AI chats (about Tk 1.29 per AI chat)', 16_500, 'BDT')).toBe('1,000 AI chats (about ৳1.29 per AI chat)')
    expect(localEquivalent('400 SMS', 2_000, 'AUD')).toBe('about 133 AI chats')
    const usd = tierHighlights(keeper.tiers[2]!, { previous: keeper.tiers[1], actions, product: 'keeper', currency: 'USD' })
    expect(usd[0]).toBe('16,500 tokens a month: about 1,100 AI chats')
    expect(publicText('Free on every plan; switch it off if not needed (B-10).')).toBe('Free on every plan; switch it off if not needed.')
    expect(zeroBalanceRows([{ ...actions[0]!, at_zero: "the merchant's quick replies answer" }])[0]!.atZero).toBe('Your quick replies answer.')
  })

  it('starts from the workspace’s tiers, else each product’s Free start, and leaves coming-soon products out', () => {
    expect(pickableProducts([keeper, pos, erp]).map((p) => p.code)).toEqual(['keeper', 'erp'])
    expect(initialTiers([keeper, pos, erp])).toEqual({ keeper: 'keeper_free', erp: 'erp' })
    expect(initialTiers([keeper, erp], ['keeper'])).toEqual({ keeper: 'keeper', erp: 'erp' })
    expect(tierList({ keeper: 'keeper', erp: 'erp_free' })).toEqual(['erp_free', 'keeper'])
    expect(sameTiers({ a: 'x', b: 'y' }, { b: 'y', a: 'x' })).toBe(true)
    expect(sameTiers({ a: 'x' }, { a: 'z' })).toBe(false)
  })

  it('marks the pack with the lowest price per 1,000 tokens as the best value', () => {
    const packs = [
      { code: 'pack_1k', tokens: 1000, per_1000_minor: 10000 },
      { code: 'pack_100k', tokens: 100000, per_1000_minor: 8000 },
      { code: 'pack_50k', tokens: 50000, per_1000_minor: 8000 },
    ]
    expect(bestValuePack(packs)?.code).toBe('pack_100k')
    expect(bestValuePack([])).toBeUndefined()
  })

  // Review 3 (S3): the tokens page said plans cost less per token, which is false for owlERP (Tk 990 for 2,000 tokens is
  // five times the smallest pack's rate), Connect and owlLIVE; only owlKEEPER's plans beat every pack.
  const packs = [
    { tokens: 1000, price_minor: 10000 },
    { tokens: 10000, price_minor: 90000 },
    { tokens: 100000, price_minor: 800000 },
  ]
  const keeperPro = { ...keeper.tiers[2]!, code: 'keeper_pro', name: 'Keeper Pro', monthly_minor: 299000, tokens_per_period: 51000 }
  const live: Product = {
    code: 'live',
    name: 'owlLIVE',
    availability: 'available',
    tiers: [{ code: 'live', kind: 'plan', name: 'Live', monthly_minor: 79000, yearly_minor: 790000, tokens_per_period: 5000, seats: null, entitlements: [], features: [] }],
  }
  const xr: Product = {
    code: 'xr',
    name: 'owlXR',
    availability: 'available',
    tiers: [{ code: 'xr', kind: 'plan', name: 'XR', monthly_minor: 79000, yearly_minor: 790000, tokens_per_period: 0, seats: null, entitlements: [], features: [] }],
  }
  const withPro = { ...keeper, tiers: [...keeper.tiers, keeperPro] }

  it('names only the plans whose tokens cost less than at every pack', () => {
    expect(plansBelowPacks([withPro, erp, live, xr, pos], packs).map((t) => t.code)).toEqual(['keeper', 'keeper_pro'])
    expect(planTokensText([withPro, erp, live, xr, pos], packs)).toBe('Plans add tokens every month; Keeper and Keeper Pro cost less per token than any pack.')
    expect(planTokensText([keeper, erp], packs)).toBe('Plans add tokens every month; Keeper costs less per token than any pack.')
    // every plan with tokens beats every pack (owlXR sells no tokens and does not count): the general sentence
    expect(planTokensText([withPro, xr], packs)).toBe('Plans add tokens every month and cost less per token than any pack.')
    // exactly the biggest pack's rate (Tk 0.08 a token) is not less
    const even = { ...keeper, tiers: [{ ...keeper.tiers[2]!, monthly_minor: 132000 }] }
    expect(plansBelowPacks([even], packs)).toEqual([])
    expect(planTokensText([even, erp], packs)).toBe('Plans add tokens every month.')
    // nothing to compare: no claim
    expect(planTokensText(undefined, packs)).toBe('Plans add tokens every month.')
    expect(planTokensText([withPro], [])).toBe('Plans add tokens every month.')
    // a coming-soon product's plan is not one the workspace can take
    expect(plansBelowPacks([{ ...withPro, availability: 'coming_soon' }], packs)).toEqual([])
  })

  it('says bigger packs cost less per token only when each one does', () => {
    expect(biggerPacksCheaper(packs)).toBe(true)
    expect(biggerPacksCheaper([...packs].reverse())).toBe(true)
    expect(biggerPacksCheaper(packs.map((p) => ({ ...p, price_minor: p.tokens * 10 })))).toBe(false)
    expect(biggerPacksCheaper([{ tokens: 1000, price_minor: 10000 }, { tokens: 5000, price_minor: 52000 }])).toBe(false)
    expect(biggerPacksCheaper(packs.slice(0, 1))).toBe(false)
  })
})

// D-1131 (rollover), D-1132 (packs 365 days), D-1133 (an untouched pack refundable within 3 business days)
describe('how long tokens last', () => {
  it('states the rollover rule as configured', () => {
    expect(rolloverText({ enabled: true, cap_months: 1 })).toBe('Unused plan tokens carry over once into the next month, up to one month’s allowance, and are spent first; then they end.')
    expect(rolloverText({ enabled: true, cap_months: 2 })).toMatch(/up to 2 months’ allowance/)
    expect(rolloverText({ enabled: false, cap_months: 1 })).toBe('Unused plan tokens end with the month.')
  })

  it('counts business days in the workspace’s country and states the refund window', () => {
    expect(businessDaysText('BD')).toBe('Sunday to Thursday')
    expect(businessDaysText('INTL')).toBe('Monday to Friday')
    expect(packRefundText(3, 'BD')).toBe(
      'A pack you have not used at all is refunded in full if you ask within 3 business days of buying it (Sunday to Thursday, not counting public holidays; the day you buy it does not count).',
    )
    expect(packRefundText(1, 'INTL')).toMatch(/within 1 business day of buying it \(Monday to Friday/)
    expect(packRefundText(0, 'BD')).toBe('Unused tokens are not refunded except where the law requires.')
    expect(packRefundText(undefined, 'BD')).toBe('Unused tokens are not refunded except where the law requires.')
  })

  // N-03: the packs' small print said "in its first business days", without the catalogue's number
  it('states the tokens’ refund rule with the catalogue’s window', () => {
    expect(tokenRefundRule(3)).toBe('Apart from an untouched pack in its first 3 business days, unused tokens are not refunded except where the law requires.')
    expect(tokenRefundRule(1)).toBe('Apart from an untouched pack in its first 1 business day, unused tokens are not refunded except where the law requires.')
    expect(tokenRefundRule(0)).toBe('Unused tokens are not refunded except where the law requires.')
    expect(tokenRefundRule(undefined)).toBe('Unused tokens are not refunded except where the law requires.')
  })

  // BUG-1055: the refusal after the window said "The 3 business days" whatever the catalogue set
  it('says the catalogue’s window when a pack refund comes too late', () => {
    expect(packRefundWindowPassedText(5)).toBe('The 5 business days to ask for a refund of this pack have passed.')
    expect(packRefundWindowPassedText(3)).toBe('The 3 business days to ask for a refund of this pack have passed.')
    expect(packRefundWindowPassedText(1)).toBe('The 1 business day to ask for a refund of this pack has passed.')
    expect(packRefundWindowPassedText(0)).toBe('The time to ask for a refund of this pack has passed.')
    expect(packRefundWindowPassedText(undefined)).toBe('The time to ask for a refund of this pack has passed.')
  })

  it('shows the last day of a window that ends at local midnight', () => {
    // bought Thursday 10 Dec in Dhaka: Sunday, Monday, Tuesday → in time until Tuesday 15 Dec 23:59:59 (deadline Wed 00:00 Dhaka)
    expect(lastDayText('2026-12-15T18:00:00Z', 'Asia/Dhaka')).toBe('Tuesday 15 December')
    expect(lastDayText('not a date', 'Asia/Dhaka')).toBe('not a date')
  })

  it('lists welcome tokens, plan tokens and packs with their rules', () => {
    const rows = tokenLifetimes({ free_start_expiry_days: 90, pack_expiry_days: 365, plan_rollover: { enabled: true, cap_months: 1 }, pack_refund_business_days: 3 }, 'BD')
    expect(rows.map((r) => r.title)).toEqual(['Welcome tokens', 'Plan tokens', 'Token packs'])
    expect(rows[0]!.text).toBe('Last 90 days from the product’s Free start.')
    expect(rows[1]!.text).toMatch(/^Arrive every month with your plan\. Unused plan tokens carry over once/)
    expect(rows[2]!.text).toMatch(/^Last 365 days from the day you buy them\. A pack you have not used at all is refunded in full if you ask within 3 business days/)
    // a server without the rollover field: plan tokens end with the month
    expect(tokenLifetimes({ free_start_expiry_days: 90, pack_expiry_days: 365 })[1]!.text).toBe('Arrive every month with your plan. Unused plan tokens end with the month.')
  })

  it('names a carried-over plan bucket and reads rollover and refund-on-request ledger rows', () => {
    const b = { id: 'r', source: 'plan', tier: 'keeper', rollover: true, tokens_granted: 9000, tokens_left: 9000, value_minor: 0, value_left_minor: 0, expires_at: '', state: 'open', created_at: '' } as TokenBucket
    expect(bucketTitle(b, { tier: () => 'Keeper' })).toBe('Keeper plan, carried over')
    expect(ledgerText({ kind: 'adjust', action: 'rollover', source: 'plan' })).toBe('Carried over to the next month · Plan tokens')
    expect(ledgerText({ kind: 'refund', action_id: 'request:inv1', source: 'pack' })).toBe('Refunded on your request · Token pack')
    // an operator's correction still reads as one
    expect(ledgerText({ kind: 'adjust', source: 'plan' })).toBe('Corrected by Owletly · Plan tokens')
    expect(publicText('rolled over from the plan period ending 2026-12-31 (D-1131)')).toBe('rolled over from the plan period ending 2026-12-31')
  })
})
