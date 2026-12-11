/**
 * owletly.com/pricing/ (alpha-plan P2b; founders P2-05 "tax inclusive, final costs show after the user selects which
 * services to use, like Odoo", P2-14 "a premium experience", B-10 owlEDU free and optional, NEW-7 every suite a module).
 *
 * The site carries no script (deploy/web/headers.ts, app `site`), so the configurator is HTML and CSS only: each paid
 * module is a checkbox, the currency a radio group, and the running total is PRE-COMPUTED at build time for every
 * distinct selection (closedSelections: a pick and what it requires) with the same rule as owletly-core's quote
 * (quote.ts). A generated stylesheet shows the one total whose selection matches the checked boxes, using :has(); a
 * browser without :has() sees the per-module prices and a note instead. Totals are formatted per currency by the build
 * (no CSS counters, so taka keep their grouping).
 *
 * While the catalogue's status is "proposal" (the founders have not approved the prices, P2-14) the page says so and
 * is not indexed, like the legal drafts.
 */
import { createHash } from 'node:crypto'
import { PRINCIPLES, WAITLIST_HREF, legalPath } from '../content.js'
import { html, type Html } from '../html.js'
import type { CatalogView, PricedModule, PricingData } from './catalog.js'
import { bringers, closedSelections, formatPrice, maximal, pickable, priceSelection } from './quote.js'

export interface PricingPage {
  body: Html
  /** The generated stylesheet (selection and currency rules) and its content-hashed path under dist/. */
  css: string
  cssPath: string
  /** True while the founders have not approved the prices. */
  proposal: boolean
  description: string
}

const cur = (c: string) => c.toLowerCase()
const MONTHS_FREE = (annual: number) => 12 - annual

/**
 * "owlKEEPER Inbox & AI agent" → suite and the rest ("Inbox & AI agent"); names without the suite stay whole. A module
 * named exactly as its suite ("owlLIVE") has no separate suite label, so the card never reads "owlLIVE owlLIVE".
 */
export function splitName(m: Pick<PricedModule, 'name' | 'suite'>): { suite: string; name: string } {
  if (m.name === m.suite) return { suite: '', name: m.name }
  return m.name.startsWith(`${m.suite} `) ? { suite: m.suite, name: m.name.slice(m.suite.length + 1) } : { suite: m.suite, name: m.name }
}

/** A module card's heading: the suite label (when there is one) and the name. */
function modHead(m: Pick<PricedModule, 'name' | 'suite'>, id?: string): Html {
  const { suite, name } = splitName(m)
  return html`<span class="mod-head"${id ? html` id="${id}"` : ''}>${suite ? html`<span class="mod-suite">${suite}</span> ` : ''}<span class="mod-name">${name}</span></span>`
}

/** One price per currency, each in its own class so the currency switch shows one. */
function perCurrency(views: CatalogView[], text: (v: CatalogView) => string | Html): Html {
  return html`${views.map((v) => html`<span class="c-${cur(v.currency)}">${text(v)}</span>`)}`
}

function moduleOf(v: CatalogView, code: string): PricedModule {
  return v.modules.find((m) => m.code === code)!
}

function moduleCard(views: CatalogView[], m: PricedModule): Html {
  const base = views[0]!
  const id = `pm-${m.code}`
  const brought = bringers(base, m.code).filter((c) => c !== m.code)
  const needs = m.requires.map((r) => splitName(moduleOf(base, r)).name)
  return html`<li class="mod-item">
  <input type="checkbox" class="mod-check" id="${id}" aria-labelledby="${id}-n" aria-describedby="${id}-d ${id}-p">
  <label for="${id}" class="mod mod-${m.code}">
    <span class="mod-box" aria-hidden="true"></span>
    <span class="mod-body">
      ${modHead(m, `${id}-n`)}
      <span class="mod-desc" id="${id}-d">${m.description}${needs.length ? html` <span class="mod-needs">Comes with ${needs.join(' and ')}.</span>` : ''}</span>
      ${brought.length ? html`<span class="mod-req req-${m.code}">Included with your picks</span>` : ''}
    </span>
    <span class="mod-price" id="${id}-p">${perCurrency(views, (v) => html`${formatPrice(moduleOf(v, m.code).monthly_minor, v.currency)}<span class="per"> a month</span>`)}</span>
  </label>
</li>`
}

function totalBlock(views: CatalogView[], selection: string[], index: number): Html {
  return html`<div class="tot tot-${index}">${views.map((v) => {
    const p = priceSelection(v, selection)
    const free = MONTHS_FREE(v.annual_months)
    return html`<div class="c-${cur(v.currency)}">
  <p class="tot-amount">${formatPrice(p.monthly_minor, v.currency)}<span class="per"> a month</span></p>
  ${p.bundle ? html`<p class="tot-bundle">${p.bundle.name} bundle applied: you save ${formatPrice(p.bundle.saving_minor, v.currency)} a month.</p>` : ''}
  <p class="tot-year">Or ${formatPrice(p.yearly_minor, v.currency)} a year${free > 0 ? html`, ${free === 1 ? 'one month' : `${free} months`} free` : ''}.</p>
</div>`
  })}</div>`
}

/** The generated stylesheet: which currency shows, which total matches the checked boxes, which modules are pulled in. */
export function pricingCss(views: CatalogView[], selections: string[][] | null): string {
  const base = views[0]!
  const rules: string[] = []
  const codes = views.map((v) => cur(v.currency))
  rules.push(`.pricing ${codes.slice(1).map((c) => `.c-${c}`).join(',.pricing ')}{display:none}`)
  for (const c of codes.slice(1)) {
    rules.push(`.pricing:has(#cur-${c}:checked) ${codes.filter((o) => o !== c).map((o) => `.c-${o}`).join(`,.pricing:has(#cur-${c}:checked) `)}{display:none}`)
    rules.push(`.pricing:has(#cur-${c}:checked) .c-${c}{display:revert}`)
  }
  // modules another pick brings with it: shown as on, with a note
  for (const m of pickable(base)) {
    const by = bringers(base, m.code).filter((c) => c !== m.code)
    if (!by.length) continue
    const when = `.cfg:has(${by.map((c) => `#pm-${c}:checked`).join(',')})`
    rules.push(`${when} .mod-${m.code}{--on:1}`, `${when} .req-${m.code}{display:inline-flex}`)
  }
  if (selections) {
    const all = pickable(base).map((m) => m.code)
    selections.forEach((s, i) => {
      const on = maximal(base, s).map((c) => `:has(#pm-${c}:checked)`).join('')
      const off = all.filter((c) => !s.includes(c))
      rules.push(`.cfg${on}${off.length ? `:not(:has(${off.map((c) => `#pm-${c}:checked`).join(',')}))` : ''} .tot-${i}{display:block}`)
    })
  }
  return `/* owletly.com/pricing: generated from the catalogue at build time (apps/site/src/pricing/page.ts) */\n${rules.join('\n')}\n`
}

export function pricingPage(data: PricingData): PricingPage {
  const views = data.catalogs
  const base = views[0]!
  const proposal = views.some((v) => v.status === 'proposal')
  const core = base.modules.filter((m) => m.kind === 'core')
  const paid = pickable(base)
  const free = base.modules.filter((m) => m.kind === 'free' && m.availability === 'available')
  const soon = base.modules.filter((m) => m.availability === 'coming_soon')
  const selections = closedSelections(base)
  const css = pricingCss(views, selections)
  const cssPath = `assets/pricing-${createHash('sha256').update(css).digest('hex').slice(0, 10)}.css`
  const bundles = base.bundles.filter((b) => views.every((v) => v.bundles.some((x) => x.code === b.code)))
  const issuer = base.issuer
  const months = MONTHS_FREE(base.annual_months)
  const buyersPrinciple = PRINCIPLES[0]!

  const body = html`<div class="pricing">
<section class="price-hero" aria-labelledby="pricing-title">
  <div class="wrap">
    <p class="eyebrow">Pricing</p>
    <h1 id="pricing-title">Pay for what your shop uses. Nothing it doesn’t.</h1>
    <p class="section-lede">Owletly is premium software for shops that take selling seriously. Start with the base every shop needs, add the products that fit how you sell, and see your total before you commit.</p>
    ${
      proposal
        ? html`<aside class="draft" role="note" aria-label="Proposed prices">
      <p><strong>Proposed prices.</strong> These prices are a proposal and may change before the first paid plan. During the private alpha, testers pay nothing.</p>
    </aside>`
        : ''
    }
  </div>
</section>

<section class="cfg-section" aria-labelledby="cfg-title">
  <div class="wrap cfg">
    <div class="cfg-top">
      <h2 id="cfg-title">Build your Owletly</h2>
      <fieldset class="cur-switch">
        <legend>Show prices in</legend>
        ${views.map(
          (v, i) => html`<input type="radio" name="currency" id="cur-${cur(v.currency)}" value="${v.currency}"${i === 0 ? html` checked` : ''}><label for="cur-${cur(v.currency)}">${v.currency}<span class="cur-where"> · ${marketName(v)}</span></label>`,
        )}
      </fieldset>
    </div>
    <div class="cfg-grid">
      <div class="cfg-mods">
        <h3 class="group-title">Always included</h3>
        <ul class="mods">${core.map(
          (m) => html`<li class="mod mod-core">
          <span class="mod-box is-fixed" aria-hidden="true"></span>
          <span class="mod-body">
            ${modHead(m)}
            <span class="mod-desc">${m.description}</span>
          </span>
          <span class="mod-price">${perCurrency(views, (v) => html`${formatPrice(moduleOf(v, m.code).monthly_minor, v.currency)}<span class="per"> a month</span>`)}</span>
        </li>`,
        )}</ul>
        <fieldset class="mod-group">
          <legend class="group-title">Add the products you need</legend>
          <ul class="mods">${paid.map((m) => moduleCard(views, m))}</ul>
        </fieldset>
        ${
          free.length
            ? html`<fieldset class="mod-group">
          <legend class="group-title">Free on every plan</legend>
          <ul class="mods">${free.map((m) => {
            const id = `pm-${m.code}`
            return html`<li class="mod-item">
            <input type="checkbox" class="mod-check" id="${id}" checked aria-labelledby="${id}-n" aria-describedby="${id}-d">
            <label for="${id}" class="mod mod-free">
              <span class="mod-box" aria-hidden="true"></span>
              <span class="mod-body">
                ${modHead(m, `${id}-n`)}
                <span class="mod-desc" id="${id}-d">${m.description}</span>
              </span>
              <span class="mod-price">Free</span>
            </label>
          </li>`
          })}</ul>
        </fieldset>`
            : ''
        }
        ${
          soon.length
            ? html`<h3 class="group-title">Coming soon</h3>
        <ul class="mods">${soon.map(
          (m) => html`<li class="mod mod-soon">
          <span class="mod-box is-off" aria-hidden="true"></span>
          <span class="mod-body">
            ${modHead(m)}
            <span class="mod-desc">${m.description}</span>
          </span>
          <span class="mod-price"><span class="soon">Coming soon</span>${perCurrency(views, (v) => html`${formatPrice(moduleOf(v, m.code).monthly_minor, v.currency)}<span class="per"> a month</span>`)}</span>
        </li>`,
        )}</ul>`
            : ''
        }
      </div>
      <aside class="summary" aria-labelledby="sum-title">
        <h3 id="sum-title">Your total</h3>
        ${selections ? html`<div class="tots">${selections.map((s, i) => totalBlock(views, s, i))}</div>` : ''}
        <p class="tot-fallback">${selections ? 'Add the prices of the products you pick to the base price.' : 'Add the prices of the products you pick to the base price; bundles apply automatically when your picks include every product in one.'}</p>
        <p class="tax">${perCurrency(views, (v) => taxSentence(v))}</p>
        <a class="btn btn-primary" href="${WAITLIST_HREF}">Join the waitlist</a>
        <p class="fine">Invoiced by ${issuer}. Subscriptions follow the <a href="${legalPath('terms')}">terms of service</a> (in draft).</p>
      </aside>
    </div>
  </div>
</section>

${
  bundles.length
    ? html`<section class="bundles" aria-labelledby="bundles-title">
  <div class="wrap">
    <p class="eyebrow">Bundles</p>
    <h2 id="bundles-title">Better together, priced that way.</h2>
    <p class="section-lede">When your picks include every product of a bundle, the bundle price applies by itself. If more than one fits, you get the larger saving.</p>
    <ul class="bundle-cards">${bundles.map(
      (b) => html`<li class="bundle">
      <h3>${b.name}</h3>
      <p>${b.description}</p>
      <ul class="bundle-mods">${b.modules.map((code) => html`<li>${splitName(moduleOf(base, code)).name}</li>`)}</ul>
      <p class="bundle-price">${perCurrency(views, (v) => {
        const x = v.bundles.find((y) => y.code === b.code)!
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
      <li><h3>owlEDU is free</h3><p>Lessons and quizzes for you and your team come with every plan. Working alone? Switch it off.</p></li>
      <li><h3>${buyersPrinciple.title}</h3><p>${buyersPrinciple.text}</p></li>
      <li><h3>Change any time</h3><p>Add a product and it starts as soon as it is paid, charged only for the rest of your period. Remove one and it stays until the period ends.${months > 0 ? ` Pay yearly and get ${months === 1 ? 'one month' : `${months} months`} free.` : ''}</p></li>
    </ul>
  </div>
</section>
</div>`

  return {
    body,
    css,
    cssPath,
    proposal,
    description: 'Owletly’s prices: pick the products your shop uses and see the total before you commit, in taka, US dollars or Australian dollars.',
  }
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
