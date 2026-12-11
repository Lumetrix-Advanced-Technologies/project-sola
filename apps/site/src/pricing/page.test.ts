// @vitest-environment node
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { cspString, metaDirectives } from '../../../../deploy/web/headers'
import { pageFor, renderSite } from '../render'
import { readSnapshot, type PricingData } from './catalog'
import { closedSelections, maximal, priceSelection } from './quote'
import { pricingCss, pricingPage, splitName, taxNote, taxSentence } from './page'

const legalDir = fileURLToPath(new URL('../../../../kb/legal/drafts', import.meta.url))
const data = readSnapshot()
const site = renderSite({ legalDir, stylesheets: ['/assets/site-abc.css'], year: 2026, pricing: data })
const doc = site.get('pricing/index.html')!
const cssPath = [...site.keys()].find((k) => k.endsWith('.css'))!
const css = site.get(cssPath)!
const bdt = data.catalogs[0]!
const approved: PricingData = { ...data, catalogs: data.catalogs.map((c) => ({ ...c, status: 'approved' as const })) }

/** The block of the total shown for a selection (its index in closedSelections). */
const totalOf = (selection: string[]) => {
  const i = closedSelections(bdt)!.findIndex((s) => s.join(',') === selection.join(','))
  const m = new RegExp(`<div class="tot tot-${i}">([\\s\\S]*?)</div></div>`).exec(doc)!
  return m[1]!
}

describe('owletly.com/pricing (P2b)', () => {
  it('is a static page under the site policy: no script, no inline style, no form; its own generated stylesheet linked', () => {
    expect(pageFor(site, '/pricing/')).toBe('pricing/index.html')
    expect(pageFor(site, '/pricing')).toBe('pricing/index.html')
    expect(decodeURIComponent(/content="([^"]+)"/.exec(doc)![1]!).replace(/&#39;/g, "'")).toBe(cspString(metaDirectives('site')))
    expect(doc).not.toMatch(/<script|\son[a-z]+=|style=|<style|<form/i)
    expect(doc).toContain('<link rel="stylesheet" href="/assets/site-abc.css">')
    expect(doc).toContain(`<link rel="stylesheet" href="/${cssPath}">`)
    expect(doc).toContain('<link rel="canonical" href="https://owletly.com/pricing/">')
    // every page links it from the header
    expect(site.get('index.html')).toContain('<a href="/pricing/">Pricing</a>')
  })

  it('a module picker: the base always in, each paid module a checkbox, owlEDU free and on, coming-soon listed but not sold', () => {
    expect(doc).toContain('<span class="mod-suite">Owletly</span> <span class="mod-name">base</span>')
    for (const code of ['checkout', 'closer', 'shield', 'connect', 'pulse', 'live', 'play', 'try'])
      expect(doc, code).toContain(`<input type="checkbox" class="mod-check" id="pm-${code}" aria-labelledby="pm-${code}-n" aria-describedby="pm-${code}-d pm-${code}-p">`)
    expect(doc).toContain('<input type="checkbox" class="mod-check" id="pm-edu" checked')
    expect(doc).toMatch(/<label for="pm-edu" class="mod mod-free">[\s\S]*?<span class="mod-price">Free<\/span>/)
    expect(doc).not.toContain('id="pm-pos"')
    expect(doc).toMatch(/<li class="mod mod-soon">[\s\S]*?owlERP[\s\S]*?Coming soon/)
    expect(doc).toContain('Comes with Checkout.') // the inbox brings checkout
    // a module named as its suite reads once
    expect(doc).toContain('<span class="mod-head" id="pm-live-n"><span class="mod-name">owlLIVE</span></span>')
    expect(doc).not.toContain('<span class="mod-suite">owlLIVE</span>')
  })

  it('prices in taka, US dollars and Australian dollars: a currency switch, each price in its currency’s class', () => {
    expect(doc).toContain('<input type="radio" name="currency" id="cur-bdt" value="BDT" checked><label for="cur-bdt">BDT')
    expect(doc).toContain('<input type="radio" name="currency" id="cur-usd" value="USD"><label for="cur-usd">USD')
    expect(doc).toContain('<input type="radio" name="currency" id="cur-aud" value="AUD"><label for="cur-aud">AUD')
    expect(doc).toContain('<span class="c-bdt">Tk 1,490<span class="per"> a month</span></span><span class="c-usd">US$19<span class="per"> a month</span></span><span class="c-aud">A$29<span class="per"> a month</span></span>')
    // the tax sentence per currency, from the catalogue's own label (P2-05: tax-inclusive)
    expect(doc).toContain('<span class="c-bdt">Prices include VAT 5%.</span>')
    expect(doc).toContain('<span class="c-aud">Prices include GST 10%.</span>')
    expect(doc).toContain('<span class="c-usd">Tax: GST-free export.</span>')
    expect(css).toContain('.pricing .c-usd,.pricing .c-aud{display:none}')
    expect(css).toContain('.pricing:has(#cur-usd:checked) .c-bdt,.pricing:has(#cur-usd:checked) .c-aud{display:none}')
    expect(css).toContain('.pricing:has(#cur-aud:checked) .c-aud{display:revert}')
  })

  it('a pre-computed total for every distinct selection, equal to the quote rule, shown by one generated rule each', () => {
    const sel = closedSelections(bdt)!
    expect(doc.match(/<div class="tot tot-\d+">/g)).toHaveLength(sel.length)
    // base + social seller: Tk 6,280 a month, the bundle named, a year at 10 months
    const social = totalOf(['checkout', 'closer', 'shield'])
    expect(social).toContain('<p class="tot-amount">Tk 6,280<span class="per"> a month</span></p>')
    expect(social).toContain('Social seller bundle applied: you save Tk 1,180 a month.')
    expect(social).toContain('Or Tk 62,800 a year, 2 months free.')
    expect(social).toContain('<p class="tot-amount">US$78<span class="per"> a month</span></p>')
    expect(totalOf([])).toContain('<p class="tot-amount">Tk 1,490<span class="per"> a month</span></p>')
    // the rule for the inbox and shield: those two checked (checkout free to be either), nothing else
    const i = sel.findIndex((s) => s.join(',') === 'checkout,closer,shield')
    expect(css).toContain(`.cfg:has(#pm-closer:checked):has(#pm-shield:checked):not(:has(#pm-connect:checked,#pm-pulse:checked,#pm-live:checked,#pm-play:checked,#pm-try:checked)) .tot-${i}{display:block}`)
    expect(css.match(/ \.tot-\d+\{display:block\}/g)).toHaveLength(sel.length)
    for (const s of sel) expect(maximal(bdt, s).length).toBeLessThanOrEqual(s.length)
    expect(priceSelection(bdt, ['closer', 'shield']).monthly_minor).toBe(628_000)
  })

  it('shows what a pick brings with it (the inbox brings checkout; live brings both)', () => {
    expect(css).toContain('.cfg:has(#pm-closer:checked,#pm-live:checked) .mod-checkout{--on:1}')
    expect(css).toContain('.cfg:has(#pm-closer:checked,#pm-live:checked) .req-checkout{display:inline-flex}')
    expect(css).toContain('.cfg:has(#pm-live:checked) .mod-closer{--on:1}')
    expect(doc).toContain('<span class="mod-req req-checkout">Included with your picks</span>')
  })

  it('bundles with their price per currency and the list price struck through', () => {
    expect(doc).toMatch(/<li class="bundle">\s*<h3>Social seller<\/h3>/)
    expect(doc).toContain('<span class="c-bdt"><span class="now">Tk 4,790<span class="per"> a month</span></span> <s>Tk 5,970</s></span>')
    expect(doc).toContain('<span class="c-aud"><span class="now">A$149<span class="per"> a month</span></span> <s>A$')
  })

  it('premium positioning, owlEDU free, buyers pay the merchant (D-587), the issuer line (B-01), terms in draft', () => {
    expect(doc).toContain('Pay for what your shop uses. Nothing it doesn’t.')
    expect(doc).toContain('premium software for shops that take selling seriously')
    expect(doc).toContain('<h3>owlEDU is free</h3>')
    expect(doc).toContain('Owletly never holds your buyers’ money')
    expect(doc).toContain('Invoiced by Lumetrix · Owletly team.')
    expect(doc).toContain('<a href="/legal/terms/">terms of service</a> (in draft)')
    expect(doc).not.toMatch(/patihash/i)
  })

  it('proposed prices say so and are not indexed; approved prices are indexed without the note', () => {
    expect(doc).toContain('<strong>Proposed prices.</strong>')
    expect(doc).toContain('<meta name="robots" content="noindex">')
    const final = renderSite({ legalDir, stylesheets: [], pricing: approved }).get('pricing/index.html')!
    expect(final).not.toContain('Proposed prices')
    expect(final).not.toContain('noindex')
  })

  it('too many modules to enumerate: no running total, a sentence instead (never an exponential page)', () => {
    const many: PricingData = {
      ...data,
      catalogs: data.catalogs.map((c) => ({
        ...c,
        modules: [
          ...c.modules,
          ...Array.from({ length: 6 }, (_, i) => ({ ...c.modules.find((m) => m.code === 'play')!, code: `extra${i}`, name: `owlXR Extra ${i}`, suite: 'owlXR' })),
        ],
      })),
    }
    const p = pricingPage(many)
    expect(p.body.value).not.toContain('class="tot ')
    expect(p.body.value).toContain('bundles apply automatically')
    expect(pricingCss(many.catalogs, null)).not.toContain('.tot-')
  })

  // Review 2 (S3): "Every price includes the VAT or GST of your country. The total you see is the total you pay." was
  // shown for every market, while the international (USD) view is a GST-free export where a business abroad may owe its
  // own VAT under reverse charge (ToS 5.2, founders P1-07). The note is per currency now.
  it('the tax note is per market: included in taka and Australian dollars, a GST-free export with reverse charge abroad', () => {
    const notes = /<li><h3>([\s\S]*?)<\/h3><p>([\s\S]*?)<\/p><\/li>/.exec(doc.slice(doc.indexOf('id="notes-title"')))!
    expect(notes[1]).toContain('<span class="c-bdt">Tax included</span>')
    expect(notes[2]).toContain('<span class="c-bdt">Every price includes VAT 5%. The total you see is the total you pay.</span>')
    expect(notes[2]).toContain('<span class="c-aud">Every price includes GST 10%. The total you see is the total you pay.</span>')
    const usd = /<span class="c-usd">([^<]*)<\/span>/.exec(notes[2]!)![1]!
    expect(usd).toMatch(/GST-free export/)
    expect(usd).toMatch(/reverse charge/)
    expect(usd).not.toMatch(/total you see is the total you pay|includes/)
    expect(doc).not.toMatch(/of your country/)
    // nothing on the page promises tax included for every market
    expect(doc).not.toMatch(/total with tax included/)
    // nor a start before payment (the console's configurator says when a module starts; review 2)
    expect(doc).toContain('Add a product and it starts as soon as it is paid, charged only for the rest of your period.')
    expect(taxNote({ tax_label: 'plus VAT 15%', tax_inclusive: false })).toBe('Prices are before VAT 15%, which is added and shown before you pay.')
    expect(taxNote({ tax_label: '', tax_inclusive: true })).toBe('Every price includes the tax we must charge. The total you see is the total you pay.')
  })

  it('names and tax sentences', () => {
    expect(splitName({ name: 'owlKEEPER Inbox & AI agent', suite: 'owlKEEPER' })).toEqual({ suite: 'owlKEEPER', name: 'Inbox & AI agent' })
    expect(splitName({ name: 'Owletly connect', suite: 'Owletly' })).toEqual({ suite: 'Owletly', name: 'connect' })
    expect(splitName({ name: 'Standalone', suite: 'owlERP' })).toEqual({ suite: 'owlERP', name: 'Standalone' })
    expect(splitName({ name: 'owlLIVE', suite: 'owlLIVE' })).toEqual({ suite: '', name: 'owlLIVE' })
    expect(taxSentence({ tax_label: '', tax_inclusive: true })).toBe('Prices include tax.')
  })
})
