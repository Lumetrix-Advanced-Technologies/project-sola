// @vitest-environment node
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { cspString, metaDirectives } from '../../../deploy/web/headers'
import { PRODUCTS } from '../../../packages/ui/src/brand/products'
import { COMPANY, FAMILY, LEGAL_PAGES, SUPPORT_EMAIL } from './content'
import { pageFor, renderSite } from './render'

const legalDir = fileURLToPath(new URL('../../../kb/legal/drafts', import.meta.url))
const site = renderSite({ legalDir, stylesheets: ['/assets/site-abc.css'], year: 2026 })
const pages = [...site].filter(([path]) => path.endsWith('.html'))
const page = (p: string) => site.get(p)!
/** What a visitor reads: the markup without tags, attributes and the inline SVG. */
const visible = (doc: string) =>
  doc
    .replace(/<head>[\s\S]*?<\/head>/, '')
    .replace(/<svg[\s\S]*?<\/svg>/g, '')
    .replace(/<[^>]+>/g, ' ')
    .replace(/&amp;/g, '&')
    .replace(/&#39;/g, "'")
const decode = (s: string) => s.replace(/&#39;/g, "'").replace(/&quot;/g, '"').replace(/&amp;/g, '&')

describe('owletly.com pages', () => {
  it('builds the landing, the pricing page and its stylesheet, the legal index, every legal page and the 404 page', () => {
    const css = [...site.keys()].filter((k) => k.endsWith('.css'))
    expect(css).toHaveLength(1)
    expect(css[0]).toMatch(/^assets\/pricing-[0-9a-f]{10}\.css$/)
    expect([...site.keys()].filter((k) => !k.endsWith('.css')).sort()).toEqual(
      ['404.html', 'index.html', 'pricing/index.html', 'legal/index.html', ...LEGAL_PAGES.map((l) => `legal/${l.slug}/index.html`)].sort(),
    )
  })

  it('every page: the site policy as a meta tag (deploy/web, app site), no script, no inline style, the stylesheet linked', () => {
    for (const [path, doc] of pages) {
      const meta = /<meta http-equiv="Content-Security-Policy" content="([^"]+)">/.exec(doc)?.[1]
      expect(decode(meta ?? ''), path).toBe(cspString(metaDirectives('site')))
      expect(doc, path).not.toMatch(/<script|\son[a-z]+=|style=|<style|javascript:/i)
      expect(doc, path).toContain('<link rel="stylesheet" href="/assets/site-abc.css">')
      expect(doc, path).toMatch(/^<!doctype html>\n<html lang="en">/)
      expect(doc, path).toContain('<a class="skip" href="#main">')
    }
  })

  it('B-01: "Owletly" in running text, the issuer line "Lumetrix · Owletly team", never patiHash', () => {
    for (const [path, doc] of pages) {
      expect(doc, path).not.toMatch(/patihash/i)
      expect(visible(doc), path).not.toMatch(/(^|[^@.\w/-])owletly(?![.\w@-])/) // only owletly.com, emails and the logo are lower-case
      expect(doc, path).toContain(`&copy; 2026 ${COMPANY}`)
    }
    expect(COMPANY).toBe('Lumetrix · Owletly team')
  })

  it('the landing: the brand promise, the five products with their colours and taglines, the waitlist by email', () => {
    const home = page('index.html')
    expect(home).toContain('The premium business operating system for shops that sell in conversations.')
    expect(home).toContain('Private alpha · invite only')
    expect(FAMILY.map((p) => p.name)).toEqual(['owlERP', 'owlKEEPER', 'owlLIVE', 'owlEDU', 'owlXR'])
    for (const p of FAMILY) {
      expect(home).toContain(`<li class="card p-${p.id}">`)
      expect(home).toContain(`<span class="owl-word">owl</span><span class="suffix">${p.suffix}</span>`)
      expect(home).toContain(p.tagline)
      expect(home).toContain(p.taglineBn)
    }
    // the waitlist and contact are an email to the support mailbox (no form: form-action 'none')
    expect(home).toMatch(new RegExp(`href="mailto:${SUPPORT_EMAIL}\\?subject=Owletly%20waitlist&amp;body=`))
    expect(home).not.toContain('<form')
    // D-587: the owner's buyers pay the owner
    expect(visible(home)).toMatch(/never holds your buyers’ money/)
  })

  it('the legal pages: rendered from kb/legal/drafts with a clear draft note, noindex while drafts, no drafting notes', () => {
    for (const l of LEGAL_PAGES) {
      const doc = page(`legal/${l.slug}/index.html`)
      const src = readFileSync(`${legalDir}/${l.file}`, 'utf8')
      expect(doc, l.slug).toContain('<aside class="draft" role="note" aria-label="Draft">')
      expect(doc, l.slug).toContain('<strong>Draft for review.</strong>')
      expect(doc, l.slug).toContain('<meta name="robots" content="noindex">')
      expect(doc, l.slug).not.toMatch(/NOTE \(|Counsel status|Drafted by engineering|publish once|publish until/)
      // the page's own title, from the draft's first heading after the header
      const title = /^---[ \t]*$[\s\S]*?^# (.+)$/m.exec(src)![1]!.trim()
      expect(doc, l.slug).toContain(`<h1>${title.replace(/&/g, '&amp;')}</h1>`)
      expect(doc, l.slug).toContain(`<link rel="canonical" href="https://owletly.com/legal/${l.slug}/">`)
    }
    // the data-deletion page publishes the catalog paragraph that is true today: NEW-16 is built (P2i), the catalog
    // connection is disconnected at once and reviewed within 7 days; the not-built "reviews that connection" wording and
    // the [A]/[B] variant markers are gone from the draft (revised 2026-12-08)
    const del = page('legal/data-deletion/index.html')
    expect(del).toContain('Owletly disconnects that catalog connection straight away')
    expect(del).toContain('within 7')
    expect(del).not.toContain('reviews that connection within')
    expect(del).not.toMatch(/\[A\]|\[B\]|publish (once|until) NEW-16/)
    // cross-links between the drafts point at their pages
    expect(page('legal/privacy/index.html')).toContain('href="/legal/alpha-tester-agreement/"')
    expect(page('legal/terms/index.html')).toContain('href="/legal/acceptable-use/"')
  })

  it('the tester agreement is for testers: not in the footer or the legal index, never indexed', () => {
    const tester = LEGAL_PAGES.find((l) => l.slug === 'alpha-tester-agreement')!
    expect(tester.listed).toBe(false)
    expect(page('index.html')).not.toContain('/legal/alpha-tester-agreement/')
    expect(page('legal/index.html')).not.toContain('/legal/alpha-tester-agreement/')
    expect(page('legal/alpha-tester-agreement/index.html')).toContain('<meta name="robots" content="noindex">')
  })

  // Review 2 (S4): robots.txt disallowed the tester agreement, so a crawler could never fetch it to read its noindex and
  // the bare URL could still be indexed from an outside link. A noindex page must stay crawlable.
  it('robots.txt never blocks a noindex page (a crawler must fetch the page to read its noindex)', () => {
    const robots = readFileSync(new URL('../public/robots.txt', import.meta.url), 'utf8')
    const disallowed = [...robots.matchAll(/^Disallow:\s*(\S*)/gim)].map((m) => m[1]!).filter(Boolean)
    const noindex = pages.filter(([, doc]) => doc.includes('<meta name="robots" content="noindex">')).map(([path]) => `/${path.replace(/index\.html$/, '')}`)
    expect(noindex).toContain('/legal/alpha-tester-agreement/')
    for (const path of noindex) for (const d of disallowed) expect(path.startsWith(d), `${path} is noindex but robots.txt disallows ${d}`).toBe(false)
  })

  it('the legal index lists the public documents with their draft badge', () => {
    const idx = page('legal/index.html')
    for (const l of LEGAL_PAGES.filter((x) => x.listed)) expect(idx).toContain(`<a href="/legal/${l.slug}/"><span class="doc-name">${l.label}</span><span class="badge">Draft</span>`)
  })

  it('links to the console on the same domain (OWLETLY_EDGE_DOMAIN), canonical links on the site domain', () => {
    expect(page('index.html')).toContain('<a class="nav-signin" href="https://app.owletly.com/">Tester sign-in</a>')
    const staging = renderSite({ legalDir, stylesheets: [], domain: 'owletly.test' })
    expect(staging.get('index.html')).toContain('href="https://app.owletly.test/"')
    expect(staging.get('index.html')).toContain('<link rel="canonical" href="https://owletly.test/">')
    expect(page('404.html')).not.toContain('rel="canonical"')
  })

  it('maps request paths to pages like a static host (directories, trailing slashes, a miss)', () => {
    expect(pageFor(site, '/')).toBe('index.html')
    expect(pageFor(site, '/legal/')).toBe('legal/index.html')
    expect(pageFor(site, '/legal/terms/')).toBe('legal/terms/index.html')
    expect(pageFor(site, '/legal/terms')).toBe('legal/terms/index.html')
    expect(pageFor(site, '/legal/terms/?x=1#a')).toBe('legal/terms/index.html')
    expect(pageFor(site, '/nope')).toBeNull()
  })
})

describe('site.css', () => {
  const css = readFileSync(new URL('./site.css', import.meta.url), 'utf8')
  const block = (re: RegExp) => {
    const m = re.exec(css)!
    return Object.fromEntries([...css.slice(m.index, css.indexOf('}', m.index)).matchAll(/(--[\w-]+):\s*([^;]+);/g)].map((x) => [x[1]!, x[2]!.trim().toLowerCase()]))
  }
  const light = block(/^:root \{/m)
  const dark = block(/@media \(prefers-color-scheme: dark\) \{\n {2}:root \{/m)

  it('wears the brand product colours (owl mark, text-safe and on-dark), owlXR violet included (B-06)', () => {
    for (const id of ['erp', 'keeper', 'live', 'edu', 'xr'] as const) {
      expect(light[`--p-${id}-mark`], id).toBe(PRODUCTS[id].color.toLowerCase())
      expect(light[`--p-${id}-text`], id).toBe(PRODUCTS[id].text.toLowerCase())
      expect(dark[`--p-${id}-mark`], id).toBe(PRODUCTS[id].onDark.toLowerCase())
      expect(dark[`--p-${id}-text`], id).toBe(PRODUCTS[id].onDark.toLowerCase())
    }
    expect(light['--p-xr-mark']).toBe('#7a3edb')
  })

  it('self-hosts its fonts and stops every animation for people who ask for less motion', () => {
    expect(css).not.toMatch(/fonts\.googleapis|fonts\.gstatic|https?:\/\//)
    expect(css).toMatch(/@media \(prefers-reduced-motion: reduce\) \{[\s\S]*animation: none !important;/)
  })
})
