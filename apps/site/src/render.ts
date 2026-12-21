/**
 * owletly.com, pre-rendered: every page as a complete HTML document, built by `vite build` (prerender/plugin.ts) and served
 * by the dev server the same way. No page carries a script; the policy (deploy/web/headers.ts, app `site`) forbids one.
 */
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { cspString, metaDirectives } from '../../../deploy/web/headers.js'
import { owl, wordmark } from './brand.js'
import {
  COMPANY,
  FAMILY,
  LEGAL_PAGES,
  PRINCIPLES,
  PRIVACY_EMAIL,
  SUPPORT_EMAIL,
  SUPPORT_HOURS,
  WAITLIST_HREF,
  legalPath,
  mailto,
  type LegalPage,
} from './content.js'
import { html, raw, type Html } from './html.js'
import { renderMarkdown, splitDraft, type Heading } from './markdown.js'
import { readSnapshot, type PricingData } from './pricing/catalog.js'
import { pricingPage } from './pricing/page.js'

export interface SiteOptions {
  /** The site's host (canonical links; the console is app.<domain>). Default owletly.com. */
  domain?: string
  /** Stylesheets to link (the built, hashed CSS; /src/site.css in dev). */
  stylesheets: string[]
  /** kb/legal/drafts. */
  legalDir: string
  /** The copyright year (default: this year). */
  year?: number
  /** The pricing page's catalogue (prerender/plugin.ts loads it; default: the committed snapshot). */
  pricing?: PricingData
}

/** Output path (relative to dist/) → the document. */
export type Site = Map<string, string>

interface PageSpec {
  path: string
  title: string
  description: string
  body: Html
  /** noindex: drafts and the tester agreement. */
  noindex?: boolean
  /** The page's canonical path ('' for the 404 page, which has none). */
  canonical?: string
  /** Stylesheets of this page only, after the site's (the pricing page's generated rules). */
  stylesheets?: string[]
}

const CSP = cspString(metaDirectives('site'))

function document(o: SiteOptions & { domain: string }, p: PageSpec): string {
  const canonical = p.canonical ? `https://${o.domain}${p.canonical}` : ''
  return html`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="${CSP}">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>${p.title}</title>
<meta name="description" content="${p.description}">
${p.noindex ? raw('<meta name="robots" content="noindex">\n') : ''}${canonical ? html`<link rel="canonical" href="${canonical}">\n` : ''}<meta name="theme-color" content="#F3F8F7" media="(prefers-color-scheme: light)">
<meta name="theme-color" content="#0E2E32" media="(prefers-color-scheme: dark)">
<meta property="og:site_name" content="Owletly">
<meta property="og:title" content="${p.title}">
<meta property="og:description" content="${p.description}">
<link rel="icon" href="/favicon.svg" type="image/svg+xml">
<link rel="icon" href="/favicon-32.png" sizes="32x32" type="image/png">
<link rel="apple-touch-icon" href="/apple-touch-icon.png">
${[...o.stylesheets, ...(p.stylesheets ?? [])].map((s) => html`<link rel="stylesheet" href="${s}">\n`)}</head>
<body>
<a class="skip" href="#main">Skip to content</a>
${header(o.domain)}
<main id="main">
${p.body}
</main>
${footer(o)}
</body>
</html>
`.value
}

function header(domain: string): Html {
  return html`<header class="top">
  <div class="wrap top-row">
    <a class="brand" href="/" aria-label="Owletly home">${wordmark({ label: 'Owletly' })}</a>
    <nav aria-label="Main">
      <a href="/#products">Products</a>
      <a href="/pricing/">Pricing</a>
      <a href="/legal/">Legal</a>
      <a class="nav-signin" href="https://app.${domain}/">Tester sign-in</a>
    </nav>
  </div>
</header>`
}

function footer(o: SiteOptions & { domain: string }): Html {
  const year = o.year ?? new Date().getFullYear()
  return html`<footer class="foot">
  <div class="wrap foot-grid">
    <div class="foot-brand">
      ${owl({ ears: true, className: 'foot-owl' })}
      <p>Owletly is the business operating system for shops that sell in conversations.</p>
    </div>
    <nav aria-label="Legal" class="foot-links">
      <h2>Legal</h2>
      <ul>${LEGAL_PAGES.filter((l) => l.listed).map((l) => html`<li><a href="${legalPath(l.slug)}">${l.label}</a></li>`)}</ul>
    </nav>
    <div class="foot-links">
      <h2>Contact</h2>
      <ul>
        <li><a href="${mailto(SUPPORT_EMAIL)}">${SUPPORT_EMAIL}</a></li>
        <li><a href="${mailto(PRIVACY_EMAIL)}">${PRIVACY_EMAIL}</a></li>
        <li class="muted">We reply ${SUPPORT_HOURS}.</li>
      </ul>
    </div>
  </div>
  <div class="wrap foot-legal">
    <p>&copy; ${year} ${COMPANY}</p>
  </div>
</footer>`
}

function landing(): Html {
  return html`<section class="hero">
  <div class="wrap hero-grid">
    <div class="hero-copy">
      <p class="pill"><span class="dot" aria-hidden="true"></span>Private alpha · invite only</p>
      <h1>The premium business operating system for shops that sell in conversations.</h1>
      <p class="lede">Owletly brings your chats, orders, stock, delivery and books into one calm place, with an AI shopkeeper that never sleeps.</p>
      <p class="lede-bn" lang="bn">আপনার এআই দোকানদার, যে কখনো ঘুমায় না।</p>
      <div class="hero-actions">
        <a class="btn btn-primary" href="${WAITLIST_HREF}">Join the waitlist</a>
        <a class="btn btn-ghost" href="#products">See the products</a>
      </div>
      <p class="fine">We are testing Owletly with a small group of shops. Public sign-up opens later; the waitlist is an email to ${SUPPORT_EMAIL}.</p>
    </div>
    <div class="hero-art" aria-hidden="true">
      <div class="halo"></div>
      ${owl({ ears: true, className: 'owl owl-hero' })}
      <ul class="orbit">${FAMILY.map((p) => html`<li class="orbit-${p.id}">${owl({ ears: false, className: `owl owl-dot p-${p.id}` })}</li>`)}</ul>
    </div>
  </div>
</section>

<section class="family" id="products" aria-labelledby="products-title">
  <div class="wrap">
    <p class="eyebrow">The owl family</p>
    <h2 id="products-title">Five products, one business.</h2>
    <p class="section-lede">Each product does one job well. Together they run the shop, from the first message to the last taka in the books.</p>
    <ul class="cards">${FAMILY.map(
      (p) => html`
      <li class="card p-${p.id}">
        ${owl({ ears: false, className: `owl owl-card p-${p.id}` })}
        <h3><span class="owl-word">owl</span><span class="suffix">${p.suffix}</span></h3>
        <p class="tagline">${p.tagline}<span lang="bn">${p.taglineBn}</span></p>
        <p>${p.does}</p>
      </li>`,
    )}
    </ul>
  </div>
</section>

<section class="principles" aria-labelledby="principles-title">
  <div class="wrap">
    <p class="eyebrow">How Owletly works for you</p>
    <h2 id="principles-title">A dashboard for the owner. Never a middleman.</h2>
    <ul class="grid4">${PRINCIPLES.map((p) => html`<li><h3>${p.title}</h3><p>${p.text}</p></li>`)}</ul>
  </div>
</section>

<section class="cta" aria-labelledby="cta-title">
  <div class="wrap cta-box">
    ${owl({ ears: true, className: 'owl owl-cta' })}
    <div>
      <h2 id="cta-title">Want to run your shop on Owletly?</h2>
      <p>Tell us about your business and we will write when there is a place for you. We reply ${SUPPORT_HOURS}.</p>
    </div>
    <a class="btn btn-primary" href="${WAITLIST_HREF}">Join the waitlist</a>
  </div>
</section>`
}

function draftNote(): Html {
  return html`<aside class="draft" role="note" aria-label="Draft">
  <p><strong>Draft for review.</strong> This page is not in force yet: the founders have not approved it, it is not legal advice, and the marked <mark class="todo">[TODO]</mark> details are still to be filled in.</p>
</aside>`
}

function toc(items: Heading[]): Html {
  if (items.length < 4) return html``
  return html`<nav class="toc" aria-label="Contents"><h2>Contents</h2><ol>${items.map((h) => html`<li><a href="#${h.id}">${h.text}</a></li>`)}</ol></nav>`
}

export function legalDoc(o: SiteOptions, page: LegalPage): PageSpec & { draft: boolean } {
  const md = readFileSync(join(o.legalDir, page.file), 'utf8')
  const d = splitDraft(md)
  const byFile = new Map(LEGAL_PAGES.map((l) => [l.file, legalPath(l.slug)]))
  const r = renderMarkdown(d.body, { pageFor: (f) => byFile.get(f) ?? null, markTodos: true })
  const title = r.title || page.label
  return {
    path: `legal/${page.slug}/index.html`,
    canonical: legalPath(page.slug),
    title: `${title} · Owletly`,
    description: page.summary,
    noindex: d.draft || !page.listed,
    draft: d.draft,
    body: html`<article class="legal wrap-narrow">
  <p class="crumbs"><a href="/legal/">Legal</a></p>
  <h1>${title}</h1>
  ${d.draft ? draftNote() : ''}
  ${toc(r.toc)}
  <div class="prose">
${raw(r.html)}
  </div>
</article>`,
  }
}

function legalIndex(o: SiteOptions): PageSpec {
  const docs = LEGAL_PAGES.filter((l) => l.listed).map((l) => ({ l, draft: splitDraft(readFileSync(join(o.legalDir, l.file), 'utf8')).draft }))
  return {
    path: 'legal/index.html',
    canonical: '/legal/',
    title: 'Legal · Owletly',
    description: 'Owletly’s terms of service, privacy policy, acceptable use policy and data deletion instructions.',
    body: html`<section class="legal wrap-narrow">
  <h1>Legal</h1>
  <p class="section-lede">The documents that govern Owletly. Questions about them: <a href="${mailto(PRIVACY_EMAIL)}">${PRIVACY_EMAIL}</a>.</p>
  <ul class="doc-list">${docs.map(
    ({ l, draft }) => html`<li><a href="${legalPath(l.slug)}"><span class="doc-name">${l.label}</span>${draft ? html`<span class="badge">Draft</span>` : ''}<span class="doc-sum">${l.summary}</span></a></li>`,
  )}</ul>
</section>`,
  }
}

function notFound(): PageSpec {
  return {
    path: '404.html',
    title: 'Page not found · Owletly',
    description: 'This page does not exist.',
    noindex: true,
    body: html`<section class="lost wrap-narrow">
  ${owl({ ears: true, className: 'owl owl-lost' })}
  <h1>This page flew away.</h1>
  <p class="section-lede">The address may be mistyped, or the page has moved.</p>
  <p><a class="btn btn-primary" href="/">Back to Owletly</a></p>
</section>`,
  }
}

/** Every page of owletly.com, plus the pricing page's generated stylesheet (assets/pricing-<hash>.css). */
export function renderSite(opts: SiteOptions): Site {
  const o = { ...opts, domain: opts.domain || 'owletly.com' }
  const pricing = pricingPage(opts.pricing ?? readSnapshot())
  const pages: PageSpec[] = [
    {
      path: 'index.html',
      canonical: '/',
      title: 'Owletly · the business operating system for conversation shops',
      description: 'Owletly runs a conversation-driven shop from one place: chats, orders, stock, delivery and books, with an AI shopkeeper that never sleeps.',
      body: landing(),
    },
    {
      path: 'pricing/index.html',
      canonical: '/pricing/',
      title: 'Pricing · Owletly',
      description: pricing.description,
      // proposed prices are not indexed, like the legal drafts
      noindex: pricing.proposal,
      stylesheets: [`/${pricing.cssPath}`],
      body: pricing.body,
    },
    legalIndex(o),
    ...LEGAL_PAGES.map((l) => legalDoc(o, l)),
    notFound(),
  ]
  return new Map<string, string>([...pages.map((p) => [p.path, document(o, p)] as const), [pricing.cssPath, pricing.css]])
}

/** The page a dev-server request path serves ('/legal/terms/' → 'legal/terms/index.html'), or null. */
export function pageFor(site: Site, urlPath: string): string | null {
  const path = decodeURIComponent(urlPath.split(/[?#]/)[0]!).replace(/^\/+/, '')
  const candidates = path === '' ? ['index.html'] : path.endsWith('/') ? [`${path}index.html`] : [path, `${path}/index.html`]
  for (const c of candidates) if (site.has(c)) return c
  return null
}
