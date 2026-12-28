// @vitest-environment node
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { cspString, metaDirectives } from '../../../deploy/web/headers'
import { PRODUCTS } from '../../../packages/ui/src/brand/products'
import { COMPANY, FAMILY, LEGAL_ENTITY, LEGAL_PAGES, SECURITY_EMAIL, SUPPORT_EMAIL, legalFooterLine } from './content'
import { SECURITY_PATH, pageFor, renderSite, securityTxt } from './render'

const legalDir = fileURLToPath(new URL('../../../kb/legal/drafts', import.meta.url))
const builtAt = new Date('2026-12-23T09:30:00Z')
const site = renderSite({ legalDir, stylesheets: ['/assets/site-abc.css'], year: 2026, builtAt })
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
  it('builds the landing, the pricing page and its stylesheet, the legal index, every legal page, the security page and security.txt, and the 404 page', () => {
    const css = [...site.keys()].filter((k) => k.endsWith('.css'))
    expect(css).toHaveLength(1)
    expect(css[0]).toMatch(/^assets\/pricing-[0-9a-f]{10}\.css$/)
    expect([...site.keys()].filter((k) => !k.endsWith('.css')).sort()).toEqual(
      [
        '404.html',
        'index.html',
        'pricing/index.html',
        'legal/index.html',
        'legal/security/index.html',
        '.well-known/security.txt',
        'security.txt',
        ...LEGAL_PAGES.map((l) => `legal/${l.slug}/index.html`),
      ].sort(),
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

  // CF-02 / D-1675 (beta E15): the legal line under the issuer line, from brand/legal-entity.json, the file billing's
  // Stripe invoice footer follows too (TestLegalFooterMatchesTheSharedFile holds the Go constants to the same templates)
  it('every page ends with "Owletly is a business name of <legal name>, ABN …" from brand/legal-entity.json', () => {
    const shared = JSON.parse(readFileSync(new URL('../../../brand/legal-entity.json', import.meta.url), 'utf8'))
    expect(shared.footer_line).toBe('Owletly is a business name of {legal_name}, ABN {abn}.')
    expect(shared.footer_line_without_abn).toBe('Owletly is a business name of {legal_name}.')
    expect(LEGAL_ENTITY.legalName).toBe(shared.legal_name)
    expect(LEGAL_ENTITY.legalName).toMatch(/^Lumetrix/)
    // the same fixtures as billing's TestLegalFooterLine
    expect(legalFooterLine({ legalName: 'Lumetrix Pty Ltd', abn: '12 345 678 901' })).toBe('Owletly is a business name of Lumetrix Pty Ltd, ABN 12 345 678 901.')
    expect(legalFooterLine({ legalName: 'Lumetrix Pty Ltd', abn: '12345678901' })).toBe('Owletly is a business name of Lumetrix Pty Ltd, ABN 12 345 678 901.')
    expect(legalFooterLine({ legalName: 'Lumetrix', abn: '' })).toBe('Owletly is a business name of Lumetrix.')
    expect(legalFooterLine({ legalName: '  Lumetrix  ', abn: '' })).toBe('Owletly is a business name of Lumetrix.')
    expect(legalFooterLine({ legalName: '', abn: '12345678901' })).toBe('')
    const line = legalFooterLine()
    expect(line).toMatch(/^Owletly is a business name of Lumetrix/)
    if (shared.abn === '') expect(line).not.toContain('ABN') // an empty ABN is never printed
    for (const [path, doc] of pages) expect(doc, path).toContain(`<p class="legal-line">${line.replace(/&/g, '&amp;')}</p>`)
  })

  // E11: the security contact (RFC 9116) and the disclosure policy, engineering's page: in force, indexed, no draft note
  it('serves security.txt at /.well-known/security.txt and /security.txt, pointing at /legal/security/', () => {
    const txt = site.get('.well-known/security.txt')!
    expect(site.get('security.txt')).toBe(txt)
    expect(txt).toBe(securityTxt('owletly.com', builtAt))
    expect(txt).toContain(`Contact: mailto:${SECURITY_EMAIL}\n`)
    expect(txt).toContain('Expires: 2027-06-23T00:00:00Z\n') // six months after the build, never a year (RFC 9116 §2.5.5)
    expect(txt).toContain('Canonical: https://owletly.com/.well-known/security.txt\n')
    expect(txt).toContain(`Policy: https://owletly.com${SECURITY_PATH}\n`)
    expect(txt).toContain('Preferred-Languages: en, bn\n')
    expect(txt.endsWith('\n')).toBe(true)
    expect(txt).not.toMatch(/<|&amp;/)
    // the expiry rolls over the year and never carries a time of day
    expect(securityTxt('owletly.test', new Date('2026-09-05T23:59:59Z'))).toContain('Expires: 2027-03-05T00:00:00Z\n')
    expect(securityTxt('owletly.test', builtAt)).toContain('Canonical: https://owletly.test/.well-known/security.txt')
    expect(pageFor(site, '/.well-known/security.txt')).toBe('.well-known/security.txt')
  })

  it('the disclosure policy page: linked from the footer and the legal index, indexed, no draft note, in scope every host of the Caddyfile', () => {
    const sec = page('legal/security/index.html')
    expect(sec).toContain('<h1>Security and responsible disclosure</h1>')
    expect(sec).not.toContain('<aside class="draft"')
    expect(sec).not.toContain('<meta name="robots" content="noindex">')
    expect(sec).toContain(`<link rel="canonical" href="https://owletly.com${SECURITY_PATH}">`)
    expect(sec).toContain(`href="mailto:${SECURITY_EMAIL}"`)
    expect(sec).toContain('<a href="/.well-known/security.txt">')
    // the scope list is the Caddyfile's host blocks (`{$OWLETLY_DOMAIN} {`, `app.{$OWLETLY_DOMAIN} {`, …, the four app
    // hosts one tab deeper inside their optional snippets), read from the repo so that a block added or removed at the
    // edge fails here until render.ts follows
    const caddyfile = readFileSync(new URL('../../../deploy/prod/caddy/Caddyfile', import.meta.url), 'utf8')
    // an app host has one block per edge mode (served here, or proxied to the web stack), so each host counts once
    const caddyHosts = [...new Set([...caddyfile.matchAll(/^\t?((?:[a-z0-9-]+\.)?)\{\$OWLETLY_DOMAIN\} \{$/gm)].map((m) => `${m[1]}owletly.com`))]
    expect(caddyHosts.length).toBeGreaterThanOrEqual(10)
    const listed = [...sec.matchAll(/<li><code>([a-z0-9.-]+)<\/code><\/li>/g)].map((m) => m[1])
    expect(listed.sort()).toEqual([...caddyHosts].sort())
    // the sentence about who may sign up lives on the landing page only, so the two never contradict each other
    expect(visible(sec)).not.toMatch(/sign-up is open/i)
    expect(visible(sec)).toMatch(/90 days/)
    expect(visible(sec)).toMatch(/3 business days/)
    for (const [path, doc] of pages) expect(doc, path).toContain(`<li><a href="${SECURITY_PATH}">Security</a></li>`)
    expect(page('legal/index.html')).toContain(`<a href="${SECURITY_PATH}"><span class="doc-name">Security</span><span class="doc-sum">`)
    expect(page('legal/index.html')).not.toMatch(new RegExp(`${SECURITY_PATH.replace(/\//g, '\\/')}"><span class="doc-name">Security</span><span class="badge">`))
    // the hosts follow the site domain
    const staging = renderSite({ legalDir, stylesheets: [], domain: 'owletly.test', builtAt })
    expect(staging.get('legal/security/index.html')).toContain('<code>api.owletly.test</code>')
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
    // a configured console elsewhere (a CDN, its own domain; WEB-8)
    const cdn = renderSite({ legalDir, stylesheets: [], domain: 'owletly.com', consoleUrl: 'https://console.example.net' })
    expect(cdn.get('index.html')).toContain('<a class="nav-signin" href="https://console.example.net/">Tester sign-in</a>')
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
