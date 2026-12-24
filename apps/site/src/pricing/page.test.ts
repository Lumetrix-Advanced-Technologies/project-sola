// @vitest-environment node
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { cspString, metaDirectives } from '../../../../deploy/web/headers'
import { pageFor, renderSite } from '../render'
import { readSnapshot, type CatalogView, type PricingData } from './catalog'
import { actionPrice, biggerPacksCheaper, conversationLine, conversationSentence, equivalent, featureList, planTokenClaim, plansBelowPacks, pricingCss, publicText, taxNote, taxSentence, tierPrice } from './page'
import { formatFraction } from './quote'

const legalDir = fileURLToPath(new URL('../../../../kb/legal/drafts', import.meta.url))
const data = readSnapshot()
const site = renderSite({ legalDir, stylesheets: ['/assets/site-abc.css'], year: 2026, pricing: data })
const doc = site.get('pricing/index.html')!
const cssPath = [...site.keys()].find((k) => k.endsWith('.css'))!
const css = site.get(cssPath)!
const [bdt, usd] = data.catalogs as [(typeof data.catalogs)[0], (typeof data.catalogs)[0]]
const proposed: PricingData = { ...data, catalogs: data.catalogs.map((c) => ({ ...c, pricing_status: 'proposal' as const })) }

/** The rendered table of one product. */
const tableOf = (code: string) => {
  const m = new RegExp(`<article class="product product-${code}"[\\s\\S]*?</article>`).exec(doc)
  return m ? m[0] : ''
}
/** The row of one tier in a product's table. */
const rowOf = (code: string, tier: string) => {
  const rows = tableOf(code).split('<tr')
  return rows.find((r) => r.includes(`<span class="tier-name">${tier}</span>`)) ?? ''
}

describe('owletly.com/pricing (v2: products, tiers, Pay as you go, token packs)', () => {
  it('is a static page under the site policy: no script, no inline style, no form; its own generated stylesheet linked', () => {
    expect(pageFor(site, '/pricing/')).toBe('pricing/index.html')
    expect(pageFor(site, '/pricing')).toBe('pricing/index.html')
    expect(decodeURIComponent(/content="([^"]+)"/.exec(doc)![1]!).replace(/&#39;/g, "'")).toBe(cspString(metaDirectives('site')))
    expect(doc).not.toMatch(/<script|\son[a-z]+=|style=|<style|<form/i)
    expect(doc).toContain('<link rel="stylesheet" href="/assets/site-abc.css">')
    expect(doc).toContain(`<link rel="stylesheet" href="/${cssPath}">`)
    expect(doc).toContain('<link rel="canonical" href="https://owletly.com/pricing/">')
    expect(site.get('index.html')).toContain('<a href="/pricing/">Pricing</a>')
  })

  it('the founder’s owlKEEPER table: Free start, Pay as you go, Keeper (most popular), Keeper Pro, with what each includes', () => {
    const keeper = tableOf('keeper')
    expect(keeper).toContain('<h3 id="pp-keeper">owlKEEPER</h3>')
    expect(keeper).toContain('<caption class="sr-only">owlKEEPER prices</caption>')
    expect(keeper).toContain('<thead><tr><th scope="col">Plan</th><th scope="col">Price</th><th scope="col">Includes</th></tr></thead>')
    const free = rowOf('keeper', 'Free start')
    const payg = rowOf('keeper', 'Pay as you go')
    expect(free).toContain('<span class="c-bdt">Free</span>')
    expect(free).toContain('1,500 tokens once (<span class="c-bdt">100 AI chats (or 500 auto-reply conversations)</span>')
    expect(free).toContain('<li>Order pages, AI inbox for Messenger and Instagram, quick replies, basic courier-ratio fraud check</li>')
    expect(payg).toContain('Plus: full Shield per check, confirmation calls')
    expect(payg).toContain('<span class="c-bdt">No monthly fee</span>')
    // a customer conversation priced per conversation in the founders' words (2026-12-12), never per reply
    expect(payg).toContain('<li><span class="c-bdt">AI chat Tk 1.50 per customer conversation (one customer, up to 24 hours or 20 replies); auto-reply only Tk 0.30</span>')
    expect(payg).toContain('<span class="c-usd">AI chat US$0.09 per customer conversation (one customer, up to 24 hours or 20 replies); auto-reply only US$0.018</span>')
    expect(payg).toContain('<span class="c-aud">AI chat A$0.135 per customer conversation (one customer, up to 24 hours or 20 replies); auto-reply only A$0.027</span>')
    // calls are coming soon: no price promised for them yet
    expect(payg).toContain('Pay per action: <span class="c-bdt">Full Shield check Tk 1</span><span class="c-usd">Full Shield check US$0.06</span>')
    const plan = rowOf('keeper', 'Keeper')
    expect(plan).toContain('<span class="popular">Most popular</span>')
    // the approved prices, international ones revised by the founders (D-1130, D-1135)
    expect(plan).toContain('<span class="c-bdt">Tk 1,290 a month</span><span class="c-usd">US$69 a month</span><span class="c-aud">A$105 a month</span>')
    expect(plan).toContain('16,500 tokens a month: <span class="c-bdt">1,000 AI chats and 50 confirmation calls (about Tk 1.29 per AI chat)</span><span class="c-usd">about 1,100 AI chats</span>')
    expect(plan).toContain('3 seats')
    expect(plan).toContain('Plus: full Shield (risk score, confirmation, advance-fee gate)</li>')
    const pro = rowOf('keeper', 'Keeper Pro')
    expect(pro).toContain('<span class="c-bdt">Tk 2,990 a month</span>')
    expect(pro).toContain('Plus: official WhatsApp API, vouchers and games, priority support')
    expect(pro).toContain('5 seats')
  })

  it('every product that is on sale has its table; owlLIVE says it works with owlKEEPER; POS is listed as coming soon, not priced as a plan', () => {
    for (const code of ['keeper', 'erp', 'connect', 'live', 'xr', 'edu']) expect(tableOf(code), code).not.toBe('')
    expect(tableOf('pos')).toBe('')
    expect(tableOf('live')).toContain('<span class="needs">Works with owlKEEPER.</span>')
    expect(rowOf('edu', 'Free')).toContain('<span class="c-bdt">Free</span>')
    // owlXR has no metered action, so no Pay as you go
    expect(rowOf('xr', 'Pay as you go')).toBe('')
    expect(doc).toMatch(/<ul class="soon-list" aria-label="Coming soon"><li><span class="soon">Coming soon<\/span> <strong>owlERP POS outlets<\/strong>[\s\S]*?POS outlet: <span class="c-bdt">Tk 690 a month per outlet<\/span>/)
    // owlERP POS sells at the counter since track B3 and offline since B4: only extra outlets are still to come, and
    // nothing promises what has not shipped
    expect(doc).not.toMatch(/Phase 3|when POS ships|POS when it ships/)
    expect(doc).toContain('counter sales that keep selling offline, cash sessions and returns')
  })

  it('prices in taka, US dollars and Australian dollars: a currency switch, each price in its currency’s class', () => {
    expect(doc).toContain('<input type="radio" name="currency" id="cur-bdt" value="BDT" checked><label for="cur-bdt">BDT')
    expect(doc).toContain('<input type="radio" name="currency" id="cur-usd" value="USD"><label for="cur-usd">USD')
    expect(doc).toContain('<input type="radio" name="currency" id="cur-aud" value="AUD"><label for="cur-aud">AUD')
    expect(doc).toContain('<span class="c-bdt">Prices include VAT 5%.</span>')
    expect(doc).toContain('<span class="c-aud">Prices include GST 10%.</span>')
    expect(doc).toContain('<span class="c-usd">Tax: GST-free export.</span>')
    expect(css).toContain('.pricing .c-usd,.pricing .c-aud{display:none}')
    expect(css).toContain('.pricing:has(#cur-usd:checked) .c-bdt,.pricing:has(#cur-usd:checked) .c-aud{display:none}')
    expect(css).toContain('.pricing:has(#cur-aud:checked) .c-aud{display:revert}')
    expect(pricingCss([bdt])).not.toContain('display:none')
  })

  it('what each action costs in tokens and money, per market, with coming-soon actions marked', () => {
    const table = /<table class="actions">[\s\S]*?<\/table>/.exec(doc)![0]
    const row = (name: string) => table.split('<tr>').find((r) => r.includes(`<th scope="row">${name}`))!
    expect(row('AI chat')).toContain('<span class="c-bdt">15</span>')
    expect(row('AI chat')).toContain('<span class="c-bdt">Tk 1.50</span><span class="c-usd">US$0.09</span><span class="c-aud">A$0.135</span><span class="per-unit">per customer conversation</span>')
    expect(row('AI chat')).toContain('one customer, up to 24 hours or 20 replies')
    // an auto-reply: 3 tokens per customer conversation, exact abroad (1.8 US cents, never rounded down to "US$0.01")
    expect(row('Auto-reply')).toContain('<span class="c-bdt">3</span><span class="c-usd">3</span><span class="c-aud">3</span>')
    expect(row('Auto-reply')).toContain('<span class="c-bdt">Tk 0.30</span><span class="c-usd">US$0.018</span><span class="c-aud">A$0.027</span><span class="per-unit">per customer conversation</span>')
    expect(row('SMS')).toContain('<span class="soon">Coming soon</span>')
    expect(row('SMS')).toContain('<span class="c-bdt">8</span><span class="c-usd">20</span><span class="c-aud">10</span>')
    expect(row('SMS')).toContain('<span class="c-bdt">Tk 0.80</span>')
    expect(row('Branded SMS')).toContain('<span class="c-bdt">8</span><span class="c-usd">20</span><span class="c-aud">10</span>')
    // a WhatsApp update abroad costs a fraction of a cent: shown, never "US$0"
    expect(row('WhatsApp update')).toContain('<span class="c-usd">US$0.006</span>')
    expect(table).not.toMatch(/US\$0<|A\$0</)
    expect(row('Confirmation call')).toContain('Each further started minute after the first 2: 15 tokens.')
    expect(doc).toContain('<span class="c-bdt">10 tokens = Tk 1 at the smallest pack.</span>')
    // available actions come first
    expect(table.indexOf('AI chat')).toBeLessThan(table.indexOf('Confirmation call'))
    expect(doc).toContain('A customer conversation is one customer, up to 24 hours or 20 replies: an auto-reply when only rules and templates answer it, an AI chat as soon as the AI writes a reply, charged once at the higher of the two, never both.')
  })

  // The founders' fixes of 2026-12-12: the price of a customer conversation, never of a reply; no Zatiq anchor on the page
  it('quotes customer conversations, never a price per reply', () => {
    expect(doc).toContain('<li><h2>Pay as you go</h2><p>No monthly fee. Top up from <span class="c-bdt">Tk 100</span><span class="c-usd">US$6</span><span class="c-aud">A$9</span> and pay per action: <span class="c-bdt">Tk 1.50 per customer conversation (one customer, up to 24 hours or 20 replies) when the AI replies, Tk 0.30 when only auto-replies answer.</span>')
    expect(conversationSentence(usd)).toBe('US$0.09 per customer conversation (one customer, up to 24 hours or 20 replies) when the AI replies, US$0.018 when only auto-replies answer.')
    expect(conversationLine(bdt)).toBe('AI chat Tk 1.50 per customer conversation (one customer, up to 24 hours or 20 replies); auto-reply only Tk 0.30')
    // without an auto-reply on sale, the AI chat alone; without an AI chat, nothing
    const noAuto = { ...bdt, actions: bdt.actions.filter((a) => a.code !== 'auto_reply') }
    expect(conversationLine(noAuto)).toBe('AI chat Tk 1.50 per customer conversation (one customer, up to 24 hours or 20 replies)')
    expect(conversationSentence({ ...bdt, actions: bdt.actions.filter((a) => a.code !== 'ai_chat') })).toBe('')
    const text = doc.replace(/<[^>]+>/g, ' ')
    expect(text).not.toMatch(/per (AI )?reply|a reply\)|0\.25/i)
    expect(text).not.toMatch(/Zatiq/i)
    expect(actionPrice(usd, { tokens: 3, price_minor: 1 })).toBe('US$0.018')
    expect(actionPrice({ currency: 'USD', token: { ...usd.token, list_price_per_1000_minor: 0 } }, { tokens: 3, price_minor: 1 })).toBe('US$0.01')
    expect(formatFraction(13.5, 'AUD')).toBe('A$0.135')
    expect(formatFraction(9.9, 'USD')).toBe('US$0.099')
  })

  it('token packs with their price per 1,000, and the token rules stated where the prices are (D-587)', () => {
    const packs = /<table class="packs">[\s\S]*?<\/table>/.exec(doc)![0]
    expect(packs).toContain('<th scope="row" data-label="Tokens">1,000</th>')
    expect(packs).toContain('<span class="c-bdt">Tk 100</span>')
    expect(packs).toContain('<th scope="row" data-label="Tokens">100,000</th>')
    expect(packs).toContain('<span class="c-bdt">Tk 8,000</span>')
    expect(packs).toContain('<span class="c-bdt">Tk 80</span>')
    expect(packs).toContain('<td data-label="About">6,666 AI chats</td>')
    // D-1132 365 days, D-1133 an untouched pack refunded within 3 business days, D-1131 plan tokens roll over once
    expect(doc).toContain('Packs need no plan and last 365 days. A pack you have not used at all is refunded in full if you ask within 3 business days of buying it. Pay with bKash or Nagad in Bangladesh, by card elsewhere.')
    expect(doc).toContain('not money, not transferable between workspaces and not redeemable for cash')
    expect(doc).toContain('Apart from an untouched pack in its first 3 business days, unused tokens are not refunded except where the law requires.')
    expect(doc).toContain('Unused plan tokens carry over once into the next month, up to one month’s allowance, and are spent first.')
    expect(doc).toContain('Unused plan tokens carry over once.</p></li>')
    expect(doc).toContain('Tax is charged when you buy tokens, not when you use them.')
  })

  // N-11: the rollover and the pack refund window come from the catalogue (its token object), not from constants of the page
  it('takes the rollover and pack-refund rules from the catalogue', () => {
    expect(bdt.token.plan_rollover).toEqual({ enabled: true, cap_months: 1 })
    expect(bdt.token.pack_refund_business_days).toBe(3)
    const withRules = (plan_rollover: { enabled: boolean; cap_months: number }, pack_refund_business_days: number) =>
      renderSite({ legalDir, stylesheets: [], pricing: { ...data, catalogs: data.catalogs.map((c) => ({ ...c, token: { ...c.token, plan_rollover, pack_refund_business_days } })) } }).get('pricing/index.html')!
    const longer = withRules({ enabled: true, cap_months: 2 }, 5)
    expect(longer).toContain('A pack you have not used at all is refunded in full if you ask within 5 business days of buying it.')
    expect(longer).toContain('Apart from an untouched pack in its first 5 business days, unused tokens are not refunded except where the law requires.')
    expect(longer).toContain('Unused plan tokens carry over once into the next month, up to 2 months’ allowance, and are spent first.')
    expect(longer).toContain('Unused plan tokens carry over once.</p></li>')
    expect(longer).not.toMatch(/3 business days|one month’s allowance/)
    expect(withRules({ enabled: true, cap_months: 1 }, 1)).toContain('within 1 business day of buying it.')
    const none = withRules({ enabled: false, cap_months: 0 }, 0)
    expect(none).not.toMatch(/carry over|business day|refunded in full/)
    expect(none).toContain('Packs need no plan and last 365 days. Pay with bKash or Nagad in Bangladesh, by card elsewhere.')
    expect(none).toContain('not redeemable for cash. Unused tokens are not refunded except where the law requires. Tax is charged when you buy tokens')
    expect(none).toContain('<li><h2>Monthly plans</h2><p>Tokens every month, more seats and the full feature set. <span class="c-bdt">Keeper and Keeper Pro cost less per token than any pack.</span><span class="c-usd">')
  })

  it('what never uses tokens, and what happens at zero: selling never stops', () => {
    expect(doc).toMatch(/<div class="never">\s*<h3>Never uses tokens, never stops<\/h3>\s*<ul><li>Taking, confirming and shipping orders/)
    expect(doc).toContain('<li>The basic fraud check</li>')
    expect(doc).toContain('<strong>AI chat:</strong> the AI model stops: replies fall back to auto-replies while the balance pays for them, then each new conversation gets a short holding reply and goes to your team')
    expect(doc).toContain('<strong>Auto-reply:</strong> a conversation already paid for keeps its auto-replies')
    // the page promises only what the code does (catalogue text corrected 2026-12-11): no automatic quick replies at
    // zero and no basic-check fallback for the full Shield check
    expect(doc).not.toContain('answer known questions')
    expect(doc).not.toContain('the basic check runs instead')
    expect(doc).toContain('An action already under way always finishes.')
    expect(doc).toContain('<h3>Selling never stops</h3>')
  })

  it('bundles of plans with their price per currency and the list price struck through', () => {
    expect(doc).toMatch(/<li class="bundle">\s*<h3>Owletly Business<\/h3>/)
    expect(doc).toContain('<ul class="bundle-mods"><li>Keeper</li><li>ERP</li><li>Connect</li></ul>')
    expect(doc).toContain('<span class="c-bdt"><span class="now">Tk 2,990<span class="per"> a month</span></span> <s>Tk 3,270</s></span>')
  })

  it('premium, honest positioning: starts free, buyers pay the merchant (D-587), the issuer line (B-01), terms in draft', () => {
    expect(doc).toContain('Start free. Pay for what your shop does.')
    expect(doc).toContain('Taking orders never costs a token.')
    expect(doc).toContain('Owletly never holds your buyers’ money')
    expect(doc).toContain('Invoiced by Lumetrix · Owletly team.')
    expect(doc).toContain('<a href="/legal/terms/">terms of service</a> (in draft)')
    expect(doc).toContain('owlEDU is free on every plan.')
    expect(doc).toContain('Pay yearly and get 2 months free.')
    expect(doc).not.toMatch(/patihash/i)
    // internal decision codes and third-person catalogue wording stay off the public page
    expect(doc).not.toMatch(/\((?:B|D|P|NEW)-\d+/)
    expect(doc).not.toMatch(/the merchant/)
    expect(doc).toContain('Owletly&#39;s own messages to you (sign-in codes, billing and low-balance notices)')
    expect(publicText('Free on every plan; switch it off if not needed (B-10).')).toBe('Free on every plan; switch it off if not needed.')
    expect(publicText('Kept (D-1104, NEW-7) here')).toBe('Kept here')
    // the retired v1 module configurator is gone
    expect(doc).not.toContain('mod-check')
  })

  it('approved prices are indexed without the note (D-1130); a proposal says so and is not indexed', () => {
    expect(doc).not.toContain('Proposed prices')
    expect(doc).not.toContain('noindex')
    const draft = renderSite({ legalDir, stylesheets: [], pricing: proposed }).get('pricing/index.html')!
    expect(draft).toContain('<strong>Proposed prices.</strong>')
    expect(draft).toContain('<meta name="robots" content="noindex">')
  })

  // Review 2 (S3): the tax note is per market (a GST-free export abroad, with reverse charge).
  it('the tax note is per market: included in taka and Australian dollars, a GST-free export with reverse charge abroad', () => {
    const notes = /<li><h3>([\s\S]*?)<\/h3><p>([\s\S]*?)<\/p><\/li>/.exec(doc.slice(doc.indexOf('id="notes-title"')))!
    expect(notes[1]).toContain('<span class="c-bdt">Tax included</span>')
    expect(notes[2]).toContain('<span class="c-bdt">Every price includes VAT 5%. The total you see is the total you pay.</span>')
    expect(notes[2]).toContain('<span class="c-aud">Every price includes GST 10%. The total you see is the total you pay.</span>')
    const us = /<span class="c-usd">([^<]*)<\/span>/.exec(notes[2]!)![1]!
    expect(us).toMatch(/GST-free export/)
    expect(us).toMatch(/reverse charge/)
    expect(doc).not.toMatch(/of your country/)
    expect(taxNote({ tax_label: 'plus VAT 15%', tax_inclusive: false })).toBe('Prices are before VAT 15%, which is added and shown before you pay.')
    expect(taxSentence({ tax_label: '', tax_inclusive: true })).toBe('Prices include tax.')
  })

  // Review 3 (S3): the page said monthly plans cost less per token than any pack. In the catalogue only owlKEEPER's plans
  // do; owlERP and Connect sell 2,000 tokens for Tk 990 (five times the smallest pack's rate) and owlLIVE 5,000 for Tk 790.
  it('says a plan costs less per token than any pack only where the catalogue proves it, per currency', () => {
    const tokenPlans = (v: CatalogView) => v.products.flatMap((p) => p.tiers).filter((t) => t.kind === 'plan' && t.tokens_per_period > 0)
    // per token, compared as exact fractions: price / tokens
    const dearerThanAPack = (v: CatalogView, t: CatalogView['products'][0]['tiers'][0]) =>
      v.packs.some((p) => t.monthly_minor * p.tokens >= p.price_minor * t.tokens_per_period)
    for (const v of data.catalogs) {
      const dearer = tokenPlans(v).filter((t) => dearerThanAPack(v, t))
      const below = plansBelowPacks(v)
      // every plan named beats every pack; every plan left out does not
      expect(below.every((t) => !dearerThanAPack(v, t)), v.currency).toBe(true)
      expect(below.length + dearer.length, v.currency).toBe(tokenPlans(v).length)
      const claim = planTokenClaim(v)
      if (dearer.length) {
        expect(claim, v.currency).not.toMatch(/^Monthly plans cost less/)
        for (const t of dearer) expect(claim, `${v.currency} ${t.name}`).not.toMatch(new RegExp(`(^|, | and )${t.name}( and|,| cost)`))
      }
      expect(doc, v.currency).toContain(`<span class="c-${v.currency.toLowerCase()}">${claim}</span>`)
    }
    // the false general claims are gone from the page
    expect(doc).not.toMatch(/lower price per token than any pack/)
    expect(doc).not.toMatch(/monthly plans cost less per token/i)
    // the snapshot: owlKEEPER's two plans in every currency, nothing else
    for (const v of data.catalogs) expect(plansBelowPacks(v).map((t) => t.code), v.currency).toEqual(['keeper', 'keeper_pro'])
    expect(doc).toContain('<span class="c-bdt">Keeper and Keeper Pro cost less per token than any pack; the other plans are priced for their features and seats.</span>')
    expect(doc).toContain('<li><h2>Monthly plans</h2><p>Tokens every month, more seats and the full feature set. <span class="c-bdt">Keeper and Keeper Pro cost less per token than any pack.</span>')
    expect(doc).toContain('<span class="c-bdt">Bigger packs cost less per token.</span>')
  })

  it('the per-token sentences follow the catalogue: every plan cheaper, one, none; packs that do not get cheaper', () => {
    const withPlans = (prices: Record<string, number>): CatalogView => ({
      ...bdt,
      products: bdt.products.map((p) => ({ ...p, tiers: p.tiers.map((t) => (t.code in prices ? { ...t, monthly_minor: prices[t.code]! } : t)) })),
    })
    // every plan with tokens under Tk 0.08 a token (the 100k pack's rate): the general sentence; owlXR (no tokens) does not count
    const cheap = withPlans({ erp: 15_000, erp_pro: 39_000, connect: 15_000, connect_pro: 39_000, live: 39_000 })
    expect(plansBelowPacks(cheap).map((t) => t.code)).toEqual(['keeper', 'keeper_pro', 'erp', 'erp_pro', 'connect', 'connect_pro', 'live'])
    expect(planTokenClaim(cheap)).toBe('Monthly plans cost less per token than any pack.')
    // exactly the biggest pack's rate is not "less"
    expect(plansBelowPacks(withPlans({ keeper: 132_000, keeper_pro: 408_000 })).map((t) => t.code)).toEqual([])
    expect(planTokenClaim(withPlans({ keeper: 132_000, keeper_pro: 408_000 }))).toBe('')
    expect(planTokenClaim(withPlans({ keeper_pro: 408_000 }))).toBe('Keeper costs less per token than any pack; the other plans are priced for their features and seats.')
    expect(planTokenClaim(withPlans({ keeper_pro: 408_000 }), false)).toBe('Keeper costs less per token than any pack.')
    expect(planTokenClaim({ ...bdt, packs: [] })).toBe('')
    // a page from such a catalogue says nothing about plans and tokens
    const none = withPlans({ keeper: 132_000, keeper_pro: 408_000 })
    const page = renderSite({ legalDir, stylesheets: [], pricing: { ...data, catalogs: [none, ...data.catalogs.slice(1)] } }).get('pricing/index.html')!
    expect(page).toContain('<li><h2>Monthly plans</h2><p>Tokens every month, more seats and the full feature set. <span class="c-bdt"></span>')
    expect(page).not.toMatch(/c-bdt">[^<]*less per token than any pack/)
    // packs: only when each bigger pack is cheaper per token than the one before
    expect(biggerPacksCheaper(bdt)).toBe(true)
    const flat = { ...bdt, packs: bdt.packs.map((p) => ({ ...p, price_minor: p.tokens * 10, per_1000_minor: 10_000 })) }
    expect(biggerPacksCheaper(flat)).toBe(false)
    expect(biggerPacksCheaper({ ...bdt, packs: bdt.packs.slice(0, 1) })).toBe(false)
  })

  // The home page's button row was `.actions` too: its `display: flex` laid the actions table out as a flex box, so the
  // header row no longer lined up with the columns.
  it('the actions table is laid out as a table: no flex rule of the stylesheet reaches it', () => {
    const siteCss = readFileSync(new URL('../site.css', import.meta.url), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '')
    const rules = [...siteCss.matchAll(/([^{}]+)\{([^{}]*)\}/g)].map((m) => ({ selectors: m[1]!.split(',').map((s) => s.trim()), body: m[2]! }))
    const onTable = rules.filter((r) => r.selectors.some((s) => /(^|\s)\.actions$/.test(s) || /^(table)?\.actions$/.test(s)))
    expect(onTable.length).toBeGreaterThan(0)
    for (const r of onTable) expect(r.body, r.selectors.join(', ')).not.toMatch(/display\s*:\s*(flex|grid|block)/)
    expect(site.get('index.html')).toContain('<div class="hero-actions">')
    expect(site.get('index.html')).not.toContain('class="actions"')
  })

  // N-01: at 375 px the actions table was 664 px wide in a 341 px scroll box (two columns visible, rows about 530 px tall)
  it('on a phone the actions and packs tables become cards: no min-width, a label on every cell', () => {
    const siteCss = readFileSync(new URL('../site.css', import.meta.url), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '')
    const blocks = [...siteCss.matchAll(/@media \(max-width: (\d+)rem\) \{((?:[^{}]*\{[^{}]*\})*)\s*\}/g)].map((m) => ({
      rem: Number(m[1]),
      body: m[2]!,
      rules: [...m[2]!.matchAll(/([^{}]+)\{([^{}]*)\}/g)].map((r) => ({ selectors: r[1]!.split(',').map((x) => x.trim()), body: r[2]! })),
    }))
    const cardsOf = (name: string) => blocks.find((b) => b.rules.some((r) => r.selectors.includes(`.table-wrap .${name}`)))!
    // N-01 (repair): each table turns into cards below the width where it fits beside the page's gutters (.wrap: 16 px a
    // side, 32 px from 40rem). Least widths laid out as a table, measured in Chromium (BDT, USD, AUD): the actions table
    // is its 40rem, 642 px in Noto Sans and in DejaVu Sans, the widest system font measured, since the "Coming soon"
    // badge sits under the name (BUG-0984; beside it, "Confirmation call Coming soon" held it at 664 px and 703 px; the
    // 44rem first chosen left 705-729 px scrolling). The packs table is its 28rem (its cells need under 400 px). A longer
    // name, or a wider min-width, means measuring again (demo:smoke checks the widths either side of each switch).
    const least = { actions: 642, packs: 448 }
    const measuredName = 'Confirmation call Coming soon'
    const gutters = (px: number) => (px >= 40 * 16 ? 64 : 32)
    for (const name of ['actions', 'packs'] as const) {
      const block = cardsOf(name)
      expect(block, name).toBeTruthy()
      const minWidth = Number(new RegExp(`\\n\\.${name} \\{\\s*min-width: (\\d+)rem;`).exec(siteCss)![1])
      expect(least[name], `${name}: measured at its min-width or wider`).toBeGreaterThanOrEqual(minWidth * 16)
      expect(block.rem * 16, `${name}: cards up to where the table fits`).toBeGreaterThanOrEqual(least[name] + gutters(block.rem * 16))
      // the phone rules come after the desktop min-width, so they win
      expect(siteCss.lastIndexOf(`min-width: ${minWidth}rem`)).toBeLessThan(siteCss.indexOf(block.body))
      const ruleFor = (selector: string) => block.rules.find((r) => r.selectors.includes(selector))?.body ?? ''
      expect(ruleFor(`.table-wrap .${name}`)).toMatch(/min-width:\s*0/)
      expect(ruleFor(`.${name} tr`)).toMatch(/display:\s*grid/)
      expect(ruleFor(`.${name} thead`)).toMatch(/clip-path/)
      expect(ruleFor(`.${name} [data-label]::before`)).toMatch(/content:\s*attr\(data-label\)/)
      const table = new RegExp(`<table class="${name}">[\\s\\S]*?</table>`).exec(doc)![0]
      const cells = [...table.matchAll(/<td\b[^>]*>/g)].map((m) => m[0])
      expect(cells.length).toBeGreaterThan(4)
      for (const td of cells) expect(td, name).toMatch(/ data-label="[^"]+"/)
    }
    // the packs table stays a table where it fits (a tablet compares the packs row by row); the actions switch later
    expect(cardsOf('packs').rem).toBeLessThan(cardsOf('actions').rem)
    // no action name is longer than the one measured
    const actionsTable = /<table class="actions">[\s\S]*?<\/table>/.exec(doc)![0]
    const names = [...actionsTable.matchAll(/<th scope="row">([\s\S]*?)<\/th>/g)].map((m) => m[1]!.replace(/<[^>]+>/g, '').trim())
    expect(names).toContain(measuredName)
    for (const n of names) expect(n.length, `${n}: longer than the name the table was measured with`).toBeLessThanOrEqual(measuredName.length)
  })

  // BUG-0984: from 801 px up the badge beside "Confirmation call" held a 262 px nowrap name column and squeezed "What
  // counts" into rows up to 365 px tall (437 px in DejaVu Sans); under the name, the column is the longest name's width
  it('the Coming soon badge sits under the action name in the table, beside it on a card', () => {
    const siteCss = readFileSync(new URL('../site.css', import.meta.url), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '')
    const media = [...siteCss.matchAll(/@media[^{]*\{((?:[^{}]*\{[^{}]*\})*)\s*\}/g)]
    const outside = media.reduce((css, m) => css.replace(m[0], ''), siteCss)
    const ruleIn = (css: string, selector: string) => [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find((r) => r[1]!.split(',').map((x) => x.trim()).includes(selector))?.[2] ?? ''
    const desktop = ruleIn(outside, '.actions tbody th .soon')
    expect(desktop).toMatch(/display:\s*block/)
    expect(desktop).toMatch(/width:\s*max-content/)
    // the name itself still does not wrap, so the column is as wide as the longest name, never name + badge
    expect(ruleIn(outside, '.actions tbody th')).toMatch(/white-space:\s*nowrap/)
    // the badge is not made a block anywhere else (.soon-list keeps it inline)
    expect(ruleIn(outside, '.soon')).toMatch(/display:\s*inline-flex/)
    const cards = media.find((m) => m[0].startsWith('@media (max-width: 50rem)'))!
    expect(ruleIn(cards[1]!, '.actions tbody th .soon')).toMatch(/display:\s*inline-flex/)
    const actionsTable = /<table class="actions">[\s\S]*?<\/table>/.exec(doc)![0]
    expect(actionsTable).toMatch(/<th scope="row">Confirmation call <span class="soon">Coming soon<\/span><\/th>/)
  })

  it('equivalents are the founder’s words in taka and a plain AI-chat count elsewhere', () => {
    const keeper = bdt.products[0]!.tiers.find((t) => t.code === 'keeper')!
    expect(equivalent(bdt, keeper, 16_500)).toBe('1,000 AI chats and 50 confirmation calls (about Tk 1.29 per AI chat)')
    expect(equivalent(usd, keeper, 16_500)).toBe('about 1,100 AI chats')
    expect(featureList(['Order pages', 'AI inbox', 'Full Shield per check', 'Official WhatsApp API'])).toBe('Order pages, AI inbox, full Shield per check, official WhatsApp API')
    expect(featureList(['Shield first'], true)).toBe('Shield first')
    expect(tierPrice(usd, usd.products[0]!.tiers.find((t) => t.code === 'keeper')!)).toBe('US$69 a month')
  })
})
