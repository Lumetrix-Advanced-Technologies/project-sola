/**
 * owletly.com/pricing/ (alpha-plan P2b; founders D-1121 "premium, not far above comparable apps", D-1124 action tokens
 * with Free start / Pay as you go / monthly plans per product, D-1130 the approved prices, P2-05 "tax inclusive", P2-14
 * "a premium experience", B-10 owlEDU free and optional, NEW-7 every suite priced on its own). The founders' fixes of
 * 2026-12-12: a customer conversation is priced per conversation (one customer, up to 24 hours or 20 replies), never per
 * reply; an auto-reply (rules and templates, no AI model) costs less than an AI chat, and a conversation is charged at the
 * highest type used in it, never both.
 *
 * Built from pricing v2 (ADR-0027): for each product a table like the founder's owlKEEPER table (Free start, Pay as you
 * go, plans: price and what it includes), then what each metered action costs in tokens and money, the token packs,
 * the bundles, what never uses tokens and what happens at zero. Honest by construction: every number comes from the
 * catalogue snapshot, the tax sentence from the catalogue's own label, and the token rules (not money, no cash value,
 * expiry) are stated where the prices are.
 *
 * The site carries no script (deploy/web/headers.ts, app `site`): the currency switch is a radio group and a generated
 * stylesheet shows the chosen currency's spans (:has()); without :has() the first currency (taka) shows. While the
 * catalogue's status is "proposal" (the founders have not approved the prices) the page says so and is not indexed,
 * like the legal drafts.
 */
import { createHash } from 'node:crypto'
import { WAITLIST_HREF, legalPath } from '../content.js'
import { html, type Html } from '../html.js'
import type { CatalogView, PricedAction, PricedProduct, PricedTier, PricingData, TokenInfo } from './catalog.js'
import { formatFraction, formatPrice } from './quote.js'

export interface PricingPage {
  body: Html
  /** The generated stylesheet (currency rules) and its content-hashed path under dist/. */
  css: string
  cssPath: string
  /** True while the founders have not approved the prices. */
  proposal: boolean
  description: string
}

const cur = (c: string) => c.toLowerCase()
const MONTHS_FREE = (annual: number) => 12 - annual
const AI_CHAT = 'ai_chat'
const AUTO_REPLY = 'auto_reply'

/** The customer-conversation unit in the founders' words (2026-12-12); no price on the page is ever per reply. */
export const CONVERSATION_UNIT = 'one customer, up to 24 hours or 20 replies'

/**
 * How long tokens last, as the founders approved it (D-1131 plan rollover, D-1132 packs 365 days, D-1133 the refund of an
 * untouched pack), stated from the catalogue: the packs' expiry_days and the token's plan_rollover and
 * pack_refund_business_days (billing's buckets.plan_rollover and refunds.unused_pack_refund_business_days). N-11: the page
 * hard-coded the last two, so a change of the rule would have left the page promising the old one.
 */
export function rolloverSentence(t: Pick<TokenInfo, 'plan_rollover'>): string {
  const r = t.plan_rollover
  if (!r.enabled) return ''
  return `Unused plan tokens carry over once into the next month, up to ${r.cap_months > 1 ? `${r.cap_months} months’ allowance` : 'one month’s allowance'}, and are spent first.`
}

/** "3 business days" (an untouched pack's refund window; D-1133). */
const businessDays = (n: number) => `${n} business ${n === 1 ? 'day' : 'days'}`

/** The refund of an untouched pack, or nothing when the catalogue offers none (0 days). */
export function packRefundSentence(t: Pick<TokenInfo, 'pack_refund_business_days'>): string {
  const n = t.pack_refund_business_days
  return n > 0 ? `A pack you have not used at all is refunded in full if you ask within ${businessDays(n)} of buying it.` : ''
}

/** The metered actions a product's Pay as you go is about (shown with their prices). */
const PRODUCT_ACTIONS: Record<string, string[]> = {
  keeper: ['ai_chat', 'auto_reply', 'confirmation_call', 'shield_full_check'],
  erp: ['shield_full_check', 'sms'],
  connect: ['ai_draft'],
  live: ['live_session'],
}

const FEATURE: Record<string, string> = {
  order_page: 'Order pages',
  ai_inbox_messenger_instagram: 'AI inbox for Messenger and Instagram',
  whatsapp_cloud_api: 'Official WhatsApp API',
  quick_replies: 'Quick replies',
  basic_fraud_check: 'Basic courier-ratio fraud check',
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
  stock_sync: 'Stock sync between channels',
  order_import: 'Order import',
  ai_drafts_per_draft: 'AI listing drafts, per draft (coming soon)',
  marketplaces: 'Marketplaces',
  settlement_import_and_reconciliation: 'Settlement import and reconciliation',
  comment_to_order: 'Comment-to-order with private checkout links',
  live_session_per_session: 'Further live sessions, per session',
  live_unlimited: 'Unlimited live sessions',
  viewer_3d: '3D and 360 views',
  share_links: 'Share links',
  face_and_wrist_ar_when_available: 'Face and wrist try-on when ready',
  conversion_reports: 'Conversion reports',
  lessons: 'Lessons',
  quizzes: 'Quizzes',
  staff_progress: 'Staff progress',
}

const LIMIT: Record<string, (n: number) => string> = {
  products: (n) => `Up to ${group(n)} products`,
  locations: (n) => (n === 1 ? '1 location' : `Up to ${n} locations`),
  channels: (n) => (n === 1 ? '1 channel' : `${n} channels`),
  synced_products: (n) => `${group(n)} synced products`,
  free_live_sessions_per_month: (n) => (n === 1 ? '1 live session a month free' : `${n} live sessions a month free`),
  products_with_3d: (n) => `${n} products in 3D`,
}

const group = (n: number) => n.toLocaleString('en-US')

/** Catalogue text without the internal decision references ("… if not needed (B-10)." → "… if not needed."). */
export function publicText(s: string): string {
  return s.replace(/\s*\((?:[A-Z]{1,4}-\d+[a-z]?(?:,\s*)?)+\)/g, '').trim()
}

/** The catalogue's third-person wording addressed to the reader ("the merchant's staff" → "your staff"). */
export function toReader(s: string): string {
  return s.replace(/\bthe merchant's\b/g, 'your').replace(/\bto the merchant\b/g, 'to you').replace(/\bthe merchant\b/g, 'you')
}

/** "Order pages, quick replies, AI inbox …": one sentence; names and acronyms keep their capitals. */
export function featureList(labels: readonly string[], lowerFirst = false): string {
  const keep = (s: string) => /^(AI|WhatsApp|Shield|POS|VAT|SMS|3D|Owletly)\b/.test(s)
  return labels.map((s, i) => (i === 0 && !lowerFirst) || keep(s) ? s : s.charAt(0).toLowerCase() + s.slice(1)).join(', ')
}
const featureText = (code: string) => FEATURE[code] ?? code.replace(/_/g, ' ').replace(/^./, (c) => c.toUpperCase())

/** One text per currency, each in its own class so the currency switch shows one. */
function perCurrency(views: CatalogView[], text: (v: CatalogView) => string | Html): Html {
  return html`${views.map((v) => html`<span class="c-${cur(v.currency)}">${text(v)}</span>`)}`
}

const productOf = (v: CatalogView, code: string) => v.products.find((p) => p.code === code)!
const tierOf = (v: CatalogView, product: string, code: string) => productOf(v, product).tiers.find((t) => t.code === code)!
const actionOf = (v: CatalogView, code: string): PricedAction | undefined => v.actions.find((a) => a.code === code)
const chatTokens = (v: CatalogView) => actionOf(v, AI_CHAT)?.tokens || 15
const isConversation = (code: string) => code === AI_CHAT || code === AUTO_REPLY
const onSale = (a: PricedAction | undefined): a is PricedAction => Boolean(a) && a!.availability === 'available'

/**
 * One action's price at the smallest pack, exact: its tokens at the catalogue's rate per 1,000 ("Tk 1.50", "US$0.09").
 * Abroad a few tokens cost less than a cent and the catalogue's whole-cent `price_minor` rounds them (an auto-reply,
 * 3 tokens at US$6 per 1,000, is 1.8 cents, not "US$0.02"; a WhatsApp update 0.6 cents, not "US$0.01"; N-10), so a
 * fraction of a cent is shown as it is ("US$0.018"). Without a rate the catalogue's price is shown.
 */
export function actionPrice(v: Pick<CatalogView, 'currency' | 'token'>, a: Pick<PricedAction, 'price_minor' | 'tokens'>): string {
  const per1000 = v.token?.list_price_per_1000_minor ?? 0
  if (!per1000) return formatPrice(a.price_minor, v.currency)
  const exact = (a.tokens * per1000) / 1000
  if (Number.isInteger(exact)) return formatPrice(exact, v.currency)
  return formatFraction(exact, v.currency)
}

/**
 * A product's customer-conversation prices in the founders' words (2026-12-12): "AI chat Tk 1.50 per customer
 * conversation (one customer, up to 24 hours or 20 replies); auto-reply only Tk 0.30". Empty without an AI chat on sale.
 */
export function conversationLine(v: CatalogView): string {
  const ai = actionOf(v, AI_CHAT)
  if (!onSale(ai)) return ''
  const auto = actionOf(v, AUTO_REPLY)
  return `AI chat ${actionPrice(v, ai)} per customer conversation (${CONVERSATION_UNIT})${onSale(auto) ? `; auto-reply only ${actionPrice(v, auto)}` : ''}`
}

/**
 * Pay as you go in one sentence: "Tk 1.50 per customer conversation (one customer, up to 24 hours or 20 replies) when the
 * AI replies, Tk 0.30 when only auto-replies answer." Never a per-reply price.
 */
export function conversationSentence(v: CatalogView): string {
  const ai = actionOf(v, AI_CHAT)
  if (!onSale(ai)) return ''
  const auto = actionOf(v, AUTO_REPLY)
  const tail = onSale(auto) ? ` when the AI replies, ${actionPrice(v, auto)} when only auto-replies answer` : ''
  return `${actionPrice(v, ai)} per customer conversation (${CONVERSATION_UNIT})${tail}.`
}

/**
 * What tokens are worth, in the view's market. The catalogue's equivalents are written for Bangladesh ("1,000 AI chats
 * and 50 confirmation calls (about Tk 1.29 per AI chat)"), so other currencies get the plain count of AI chats instead.
 */
export function equivalent(v: CatalogView, t: Pick<PricedTier, 'equivalent'>, tokens: number): string {
  if (v.currency === 'BDT' && t.equivalent) return t.equivalent.replace(/,\s*once$/, '')
  return `about ${group(Math.floor(tokens / chatTokens(v)))} AI chats`
}

/** The plans on sale that add tokens every month (a plan without tokens, like owlXR's, sells features only). */
function tokenPlans(v: CatalogView): PricedTier[] {
  return v.products
    .filter((p) => p.availability === 'available')
    .flatMap((p) => p.tiers)
    .filter((t) => t.kind === 'plan' && t.tokens_per_period > 0)
}

/**
 * The plans whose tokens cost less than at any pack: the monthly price per token below EVERY pack's price per token,
 * compared as exact fractions (price × tokens crossed, so no rounding makes a tie look cheaper). Review 3 (S3): the page
 * said every monthly plan costs less per token than any pack, which the catalogue contradicts for owlERP, Connect and
 * owlLIVE (Tk 990 for 2,000 tokens is five times the smallest pack's rate: their fee pays for features and seats).
 */
export function plansBelowPacks(v: CatalogView): PricedTier[] {
  if (!v.packs.length) return []
  return tokenPlans(v).filter((t) => v.packs.every((p) => t.monthly_minor * p.tokens < p.price_minor * t.tokens_per_period))
}

/**
 * What the page may say about plans and the price per token, for one currency: the general sentence only when every plan
 * with tokens beats every pack, else the plans that do by name (with what the others are for unless `short`), else
 * nothing. Computed from the catalogue at build time, so a price change cannot leave a false claim behind.
 */
export function planTokenClaim(v: CatalogView, others = true): string {
  const below = plansBelowPacks(v)
  if (!below.length) return ''
  if (below.length === tokenPlans(v).length) return 'Monthly plans cost less per token than any pack.'
  const names = below.map((t) => t.name)
  const list = names.length === 1 ? names[0]! : `${names.slice(0, -1).join(', ')} and ${names.at(-1)!}`
  return `${list} ${names.length === 1 ? 'costs' : 'cost'} less per token than any pack${others ? '; the other plans are priced for their features and seats' : ''}.`
}

/** True when each bigger pack costs less per token than the one before it (what "bigger packs cost less" promises). */
export function biggerPacksCheaper(v: Pick<CatalogView, 'packs'>): boolean {
  const packs = [...v.packs].sort((a, b) => a.tokens - b.tokens)
  return packs.length > 1 && packs.every((p, i) => i === 0 || p.price_minor * packs[i - 1]!.tokens < packs[i - 1]!.price_minor * p.tokens)
}

/** "Tk 1,290 a month" / "Free" / "No monthly fee". */
export function tierPrice(v: CatalogView, t: PricedTier): string {
  if (t.kind === 'free') return 'Free'
  if (t.kind === 'payg') return 'No monthly fee'
  return `${formatPrice(t.monthly_minor, v.currency)} a month${t.per ? ` per ${t.per}` : ''}`
}

/** A tier's "includes" lines: tokens and what they buy, Pay as you go prices, seats, limits, then what it adds. */
function tierIncludes(views: CatalogView[], product: PricedProduct, index: number): Html {
  const base = views[0]!
  const t = product.tiers[index]!
  const prev = index > 0 ? product.tiers[index - 1] : undefined
  const items: Html[] = []
  if (t.free_start_tokens)
    items.push(html`${group(t.free_start_tokens)} tokens once (${perCurrency(views, (v) => equivalent(v, tierOf(v, product.code, t.code), t.free_start_tokens))})`)
  if (t.kind === 'payg') {
    const listed = PRODUCT_ACTIONS[product.code] ?? []
    const codes = listed.filter((c) => !isConversation(c) && actionOf(base, c)?.availability === 'available')
    // customer conversations per conversation, in the founders' words (never per reply)
    const conversations = listed.includes(AI_CHAT) && conversationLine(base)
    if (conversations) items.push(html`${perCurrency(views, conversationLine)}`)
    if (codes.length)
      items.push(
        html`Pay per action: ${perCurrency(views, (v) =>
          codes
            .map((c) => actionOf(v, c)!)
            .map((a) => `${a.name} ${actionPrice(v, a)}`)
            .join(', '),
        )}`,
      )
    if (!conversations && !codes.length) items.push(html`Buy tokens only when an action that uses them ships`)
  }
  if (t.tokens_per_period)
    items.push(html`${group(t.tokens_per_period)} tokens a month: ${perCurrency(views, (v) => equivalent(v, tierOf(v, product.code, t.code), t.tokens_per_period))}`)
  if (t.seats) items.push(html`${t.seats === 1 ? '1 seat' : `${t.seats} seats`}`)
  for (const [k, n] of Object.entries(t.limits)) if (LIMIT[k]) items.push(html`${LIMIT[k]!(n)}`)
  const before = new Set(prev?.features ?? [])
  // full Shield names its advance-fee gate already (the founder's wording)
  const fresh = t.features.filter((f) => !before.has(f) && !(f === 'advance_fee_gate' && t.features.includes('full_shield')))
  if (fresh.length) items.push(html`${prev ? 'Plus: ' : ''}${featureList(fresh.map(featureText), Boolean(prev))}`)
  return html`<ul class="inc">${items.map((i) => html`<li>${i}</li>`)}</ul>`
}

function productTable(views: CatalogView[], p: PricedProduct, requires: string): Html {
  const id = `pp-${p.code}`
  const tiers = p.tiers.filter((t) => t.kind !== 'add_on')
  return html`<article class="product product-${p.code}" aria-labelledby="${id}">
  <header class="product-head">
    <h3 id="${id}">${p.name}</h3>
    ${p.summary ? html`<p>${publicText(p.summary)}${requires ? html` <span class="needs">Works with ${requires}.</span>` : ''}</p>` : ''}
  </header>
  <table class="tiers">
    <caption class="sr-only">${p.name} prices</caption>
    <thead><tr><th scope="col">Plan</th><th scope="col">Price</th><th scope="col">Includes</th></tr></thead>
    <tbody>${tiers.map(
      (t) => html`<tr${t.recommended ? html` class="is-popular"` : ''}>
      <th scope="row"><span class="tier-name">${t.name}</span>${t.recommended ? html` <span class="popular">Most popular</span>` : ''}</th>
      <td class="tier-price">${perCurrency(views, (v) => tierPrice(v, tierOf(v, p.code, t.code)))}</td>
      <td>${tierIncludes(views, p, p.tiers.indexOf(t))}</td>
    </tr>`,
    )}</tbody>
  </table>
</article>`
}

/** The generated stylesheet: which currency's spans show (the first by default; the checked radio's with :has()). */
export function pricingCss(views: CatalogView[]): string {
  const codes = views.map((v) => cur(v.currency))
  const rules: string[] = []
  if (codes.length > 1) rules.push(`.pricing ${codes.slice(1).map((c) => `.c-${c}`).join(',.pricing ')}{display:none}`)
  for (const c of codes.slice(1)) {
    rules.push(`.pricing:has(#cur-${c}:checked) ${codes.filter((o) => o !== c).map((o) => `.c-${o}`).join(`,.pricing:has(#cur-${c}:checked) `)}{display:none}`)
    rules.push(`.pricing:has(#cur-${c}:checked) .c-${c}{display:revert}`)
  }
  return `/* owletly.com/pricing: generated from the catalogue at build time (apps/site/src/pricing/page.ts) */\n${rules.join('\n')}\n`
}

export function pricingPage(data: PricingData): PricingPage {
  const views = data.catalogs
  const base = views[0]!
  const proposal = views.some((v) => v.pricing_status === 'proposal')
  const products = base.products.filter((p) => p.availability === 'available' && p.tiers.some((t) => t.kind !== 'add_on'))
  const soon = base.products.filter((p) => p.availability === 'coming_soon')
  const css = pricingCss(views)
  const cssPath = `assets/pricing-${createHash('sha256').update(css).digest('hex').slice(0, 10)}.css`
  const bundles = base.tier_bundles.filter((b) => views.every((v) => v.tier_bundles.some((x) => x.code === b.code)))
  const actions = [...base.actions].sort((a, b) => Number(a.availability === 'coming_soon') - Number(b.availability === 'coming_soon'))
  const months = MONTHS_FREE(base.annual_months)
  const smallest = (v: CatalogView) => [...v.packs].sort((a, b) => a.tokens - b.tokens)[0]
  const expiry = base.packs[0]?.expiry_days ?? 365
  const nameOfTier = (code: string) => base.products.flatMap((p) => p.tiers).find((t) => t.code === code)?.name ?? code

  const body = html`<div class="pricing">
<section class="price-hero" aria-labelledby="pricing-title">
  <div class="wrap">
    <p class="eyebrow">Pricing</p>
    <h1 id="pricing-title">Start free. Pay for what your shop does.</h1>
    <p class="section-lede">Every Owletly product starts free. Grow on Pay as you go with no monthly fee, or take a monthly plan with tokens, seats and features included. Taking orders never costs a token.</p>
    ${
      proposal
        ? html`<aside class="draft" role="note" aria-label="Proposed prices">
      <p><strong>Proposed prices.</strong> These prices are a proposal and may change before the first paid plan. During the private alpha, testers pay nothing.</p>
    </aside>`
        : ''
    }
    <ol class="steps" aria-label="Three ways to pay">
      <li><h2>Free start</h2><p>Every product starts at ${perCurrency(views, (v) => formatPrice(0, v.currency))}, with a one-time welcome grant of tokens to try the AI.</p></li>
      <li><h2>Pay as you go</h2><p>No monthly fee. Top up from ${perCurrency(views, (v) => (smallest(v) ? formatPrice(smallest(v)!.price_minor, v.currency) : '—'))} and pay per action${conversationSentence(base) ? html`: ${perCurrency(views, conversationSentence)}` : '.'}</p></li>
      <li><h2>Monthly plans</h2><p>Tokens every month, more seats and the full feature set.${views.some((v) => planTokenClaim(v)) ? html` ${perCurrency(views, (v) => planTokenClaim(v, false))}` : ''}${base.token.plan_rollover.enabled ? ' Unused plan tokens carry over once.' : ''}</p></li>
    </ol>
  </div>
</section>

<section class="price-products" aria-labelledby="plans-title">
  <div class="wrap">
    <div class="price-top">
      <h2 id="plans-title">Plans for each product</h2>
      <fieldset class="cur-switch">
        <legend>Show prices in</legend>
        ${views.map(
          (v, i) => html`<input type="radio" name="currency" id="cur-${cur(v.currency)}" value="${v.currency}"${i === 0 ? html` checked` : ''}><label for="cur-${cur(v.currency)}">${v.currency}<span class="cur-where"> · ${marketName(v)}</span></label>`,
        )}
      </fieldset>
    </div>
    <p class="tax-line">${perCurrency(views, (v) => taxSentence(v))} Pick each product on its own; one token balance serves them all.</p>
    ${products.map((p) => productTable(views, p, p.requires_product ? (base.products.find((x) => x.code === p.requires_product)?.name ?? '') : ''))}
    ${
      soon.length
        ? html`<ul class="soon-list" aria-label="Coming soon">${soon.map(
            (p) => html`<li><span class="soon">Coming soon</span> <strong>${p.name}</strong>: ${publicText(p.summary)} ${p.tiers
              .filter((t) => t.kind === 'add_on')
              .map((t) => html`${t.name}: ${perCurrency(views, (v) => tierPrice(v, tierOf(v, p.code, t.code)))}.`)}</li>`,
          )}</ul>`
        : ''
    }
  </div>
</section>

<section class="price-actions" aria-labelledby="actions-title">
  <div class="wrap">
    <p class="eyebrow">Pay as you go</p>
    <h2 id="actions-title">What each action costs</h2>
    <p class="section-lede">One balance of action tokens pays for the work Owletly does for you. A customer conversation is ${CONVERSATION_UNIT}: an auto-reply when only rules and templates answer it, an AI chat as soon as the AI writes a reply, charged once at the higher of the two, never both. ${perCurrency(views, (v) => tokenRate(v))} ${perCurrency(views, (v) => (biggerPacksCheaper(v) ? 'Bigger packs cost less per token.' : ''))} ${perCurrency(views, (v) => planTokenClaim(v))}</p>
    <div class="table-wrap">
      <table class="actions">
        <caption class="sr-only">Metered actions and their price</caption>
        <thead><tr><th scope="col">Action</th><th scope="col">Tokens</th><th scope="col">Price</th><th scope="col">What counts</th></tr></thead>
        <tbody>${actions.map(
          (a) => html`<tr>
          <th scope="row">${a.name}${a.availability === 'coming_soon' ? html` <span class="soon">Coming soon</span>` : ''}</th>
          <td class="num" data-label="Tokens">${perCurrency(views, (v) => group(actionOf(v, a.code)?.tokens ?? a.tokens))}</td>
          <td class="num" data-label="Price">${perCurrency(views, (v) => actionPrice(v, actionOf(v, a.code) ?? a))}${isConversation(a.code) ? html`<span class="per-unit">per customer conversation</span>` : ''}</td>
          <td data-label="What counts">${toReader(publicText(a.definition))}${a.extra_tokens ? html` Each further ${a.extra_unit.replace(/^each /, '')}: ${a.extra_tokens} tokens.` : ''}</td>
        </tr>`,
        )}</tbody>
      </table>
    </div>
    <div class="two">
      <div class="never">
        <h3>Never uses tokens, never stops</h3>
        <ul>${base.never_metered.map((n) => html`<li>${n.charAt(0).toUpperCase()}${toReader(n.slice(1))}</li>`)}</ul>
      </div>
      <div class="at-zero">
        <h3>When tokens run out</h3>
        <ul>${actions
          .filter((a) => a.availability === 'available' && a.at_zero)
          .map((a) => html`<li><strong>${a.name}:</strong> ${toReader(a.at_zero).replace(/\.$/, '')}.</li>`)}</ul>
        <p>We tell you before it happens, by email and in the app. An action already under way always finishes.</p>
      </div>
    </div>
  </div>
</section>

<section class="price-packs" aria-labelledby="packs-title">
  <div class="wrap">
    <p class="eyebrow">Token packs</p>
    <h2 id="packs-title">Top up when you need to</h2>
    <p class="section-lede">Packs need no plan and last ${expiry} days.${packRefundSentence(base.token) ? ` ${packRefundSentence(base.token)}` : ''} Pay with bKash or Nagad in Bangladesh, by card elsewhere.</p>
    <div class="table-wrap">
      <table class="packs">
        <caption class="sr-only">Token packs</caption>
        <thead><tr><th scope="col">Tokens</th><th scope="col">Price</th><th scope="col">Per 1,000 tokens</th><th scope="col">About</th></tr></thead>
        <tbody>${base.packs.map(
          (p, i) => html`<tr>
          <th scope="row" data-label="Tokens">${group(p.tokens)}</th>
          <td class="num" data-label="Price">${perCurrency(views, (v) => formatPrice(v.packs[i]!.price_minor, v.currency))}</td>
          <td class="num" data-label="Per 1,000 tokens">${perCurrency(views, (v) => formatPrice(v.packs[i]!.per_1000_minor, v.currency))}</td>
          <td data-label="About">${group(Math.floor(p.tokens / chatTokens(base)))} AI chats</td>
        </tr>`,
        )}</tbody>
      </table>
    </div>
    <p class="fine">${[base.token.what ? tokenRules(base.token) : '', rolloverSentence(base.token)].filter(Boolean).join(' ')}</p>
  </div>
</section>

${
  bundles.length
    ? html`<section class="bundles" aria-labelledby="bundles-title">
  <div class="wrap">
    <p class="eyebrow">Bundles</p>
    <h2 id="bundles-title">Better together, priced that way.</h2>
    <p class="section-lede">When your plans include every plan of a bundle, the bundle price applies by itself.</p>
    <ul class="bundle-cards">${bundles.map(
      (b) => html`<li class="bundle">
      <h3>${b.name}</h3>
      <p>${b.description}</p>
      <ul class="bundle-mods">${b.tiers.map((code) => html`<li>${nameOfTier(code)}</li>`)}</ul>
      <p class="bundle-price">${perCurrency(views, (v) => {
        const x = v.tier_bundles.find((y) => y.code === b.code)!
        return html`<span class="now">${formatPrice(x.monthly_minor, v.currency)}<span class="per"> a month</span></span> <s>${formatPrice(x.list_minor, v.currency)}</s>`
      })}</p>
    </li>`,
    )}</ul>
  </div>
</section>`
    : ''
}

<section class="principles price-notes" aria-labelledby="notes-title">
  <div class="wrap">
    <p class="eyebrow">What you can count on</p>
    <h2 id="notes-title">Clear prices, no surprises.</h2>
    <ul class="grid4">
      <li><h3>${perCurrency(views, taxTitle)}</h3><p>${perCurrency(views, taxNote)}</p></li>
      <li><h3>Tokens are not money</h3><p>Tokens pay only for Owletly’s own services. They cannot be transferred, cashed out or used to pay anyone, and Owletly never holds your buyers’ money.</p></li>
      <li><h3>Selling never stops</h3><p>Order pages, checkout, stock sync and the basic fraud check work at a zero balance. At zero, the AI hands chats to your team.</p></li>
      <li><h3>Change any time</h3><p>Upgrade and it starts at once, charged only for the rest of the month. Move down and it changes when the month ends.${months > 0 ? ` Pay yearly and get ${months === 1 ? 'one month' : `${months} months`} free.` : ''} owlEDU is free on every plan.</p></li>
    </ul>
    <p class="price-cta"><a class="btn btn-primary" href="${WAITLIST_HREF}">Join the waitlist</a></p>
    <p class="fine">Invoiced by ${base.issuer}. Plans and tokens follow the <a href="${legalPath('terms')}">terms of service</a> (in draft).</p>
  </div>
</section>
</div>`

  return {
    body,
    css,
    cssPath,
    proposal,
    description: 'Owletly’s prices: every product starts free, Pay as you go with no monthly fee, or a monthly plan with tokens included. In taka, US dollars or Australian dollars, tax included.',
  }
}

/** "10 tokens = Tk 1 at the smallest pack." (the smallest pack's rate, per currency) */
function tokenRate(v: CatalogView): string {
  const per1000 = v.token.list_price_per_1000_minor || [...v.packs].sort((a, b) => a.tokens - b.tokens)[0]?.per_1000_minor || 0
  if (!per1000) return ''
  if (v.currency === 'BDT' && per1000 % 100 === 0) return `${group(Math.round(100_000 / per1000))} tokens = ${formatPrice(100, 'BDT')} at the smallest pack.`
  return `1,000 tokens = ${formatPrice(per1000, v.currency)} at the smallest pack.`
}

function tokenRules(t: Pick<TokenInfo, 'pack_refund_business_days'>): string {
  const n = t.pack_refund_business_days
  const refund = n > 0 ? `Apart from an untouched pack in its first ${businessDays(n)}, unused tokens are not refunded except where the law requires.` : 'Unused tokens are not refunded except where the law requires.'
  return `Action tokens are a prepayment for Owletly’s own services: not money, not transferable between workspaces and not redeemable for cash. ${refund} Tax is charged when you buy tokens, not when you use them.`
}

function marketName(v: CatalogView): string {
  return v.country === 'BD' ? 'Bangladesh' : v.country === 'AU' ? 'Australia' : 'International'
}

/** The tax label's kind: `includes VAT 5%`, `plus VAT 15%`, or a zero-rated label such as `GST-free export`. */
function taxKind(label: string): 'included' | 'added' | 'zero' | 'none' {
  if (!label) return 'none'
  if (/^includes\s/i.test(label)) return 'included'
  if (/^plus\s/i.test(label)) return 'added'
  return 'zero'
}

/** The tax note's heading for one market ("Tax included" only where the price carries the tax). */
export function taxTitle(v: Pick<CatalogView, 'tax_label' | 'tax_inclusive'>): string {
  const kind = taxKind(v.tax_label.trim())
  return kind === 'included' || (kind === 'none' && v.tax_inclusive) ? 'Tax included' : 'Tax, stated up front'
}

/**
 * The "what you can count on" tax note for one market, from the catalogue's own label (review 2: the note used to say
 * every price includes "the VAT or GST of your country" for every market). Bangladesh and Australia: the price includes
 * VAT / GST (P2-05). International (USD): a GST-free export to a business, which may owe its own country's VAT itself
 * under reverse charge (founders P1-07; terms of service 5.2). Owletly never computes the customer's country tax.
 */
export function taxNote(v: Pick<CatalogView, 'tax_label' | 'tax_inclusive'>): string {
  const label = v.tax_label.trim()
  switch (taxKind(label)) {
    case 'included':
      return `Every price includes ${label.replace(/^includes\s+/i, '')}. The total you see is the total you pay.`
    case 'added':
      return `Prices are before ${label.replace(/^plus\s+/i, '')}, which is added and shown before you pay.`
    case 'zero':
      return `Sold to businesses: ${label}, so we add no tax to these prices. Where your country makes you account for VAT or GST yourself (reverse charge), you do so on top of the price, and our invoice says so.`
    default:
      return v.tax_inclusive ? 'Every price includes the tax we must charge. The total you see is the total you pay.' : 'Tax is added to these prices and shown before you pay.'
  }
}

/** "Prices include VAT 5%." or "Tax: GST-free export." (the catalogue's own label for a business customer there). */
export function taxSentence(v: Pick<CatalogView, 'tax_label' | 'tax_inclusive'>): string {
  const label = v.tax_label.trim()
  if (!label) return v.tax_inclusive ? 'Prices include tax.' : 'Tax is added to these prices.'
  if (/^includes\s/i.test(label)) return `Prices ${label.replace(/^includes/i, 'include')}.`
  return `Tax: ${label}.`
}
