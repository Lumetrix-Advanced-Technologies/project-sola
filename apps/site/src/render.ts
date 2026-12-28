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
  SECURITY_EMAIL,
  SECURITY_POLICY_UPDATED,
  SUPPORT_EMAIL,
  SUPPORT_HOURS,
  WAITLIST_HREF,
  legalFooterLine,
  legalPath,
  mailto,
  type LegalPage,
} from './content.js'
import { html, raw, type Html } from './html.js'
import { renderMarkdown, splitDraft, type Heading } from './markdown.js'
import { readSnapshot, type PricingData } from './pricing/catalog.js'
import { pricingPage } from './pricing/page.js'

export interface SiteOptions {
  /** The site's host (canonical links). Default owletly.com. */
  domain?: string
  /**
   * The console's URL, for the Tester sign-in link (VITE_OWLETLY_CONSOLE_URL, prerender/plugin.ts; hosting-topology.md
   * WEB-8). Default https://app.<domain>, the bundled single-host layout.
   */
  consoleUrl?: string
  /** Stylesheets to link (the built, hashed CSS; /src/site.css in dev). */
  stylesheets: string[]
  /** kb/legal/drafts. */
  legalDir: string
  /** The copyright year (default: this year). */
  year?: number
  /** When the site is built (default: now): security.txt expires six months later (RFC 9116 wants under a year). */
  builtAt?: Date
  /** The pricing page's catalogue (prerender/plugin.ts loads it; default: the committed snapshot). */
  pricing?: PricingData
}

/** Output path (relative to dist/) → the document. */
type Site = Map<string, string>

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
${header(o.consoleUrl || `https://app.${o.domain}`)}
<main id="main">
${p.body}
</main>
${footer(o)}
</body>
</html>
`.value
}

function header(consoleUrl: string): Html {
  return html`<header class="top">
  <div class="wrap top-row">
    <a class="brand" href="/" aria-label="Owletly home">${wordmark({ label: 'Owletly' })}</a>
    <nav aria-label="Main">
      <a href="/#products">Products</a>
      <a href="/pricing/">Pricing</a>
      <a href="/legal/">Legal</a>
      <a class="nav-signin" href="${`${consoleUrl.replace(/\/+$/, '')}/`}">Tester sign-in</a>
    </nav>
  </div>
</header>`
}

function footer(o: SiteOptions & { domain: string }): Html {
  const year = o.year ?? new Date().getFullYear()
  // the legal line under the issuer line (alpha plan CF-02, D-1675; the same text as the Stripe invoice footer)
  const legalLine = legalFooterLine()
  return html`<footer class="foot">
  <div class="wrap foot-grid">
    <div class="foot-brand">
      ${owl({ ears: true, className: 'foot-owl' })}
      <p>Owletly is the business operating system for shops that sell in conversations.</p>
    </div>
    <nav aria-label="Legal" class="foot-links">
      <h2>Legal</h2>
      <ul>${LEGAL_PAGES.filter((l) => l.listed).map((l) => html`<li><a href="${legalPath(l.slug)}">${l.label}</a></li>`)}<li><a href="${SECURITY_PATH}">${SECURITY_LABEL}</a></li></ul>
    </nav>
    <div class="foot-links">
      <h2>Contact</h2>
      <ul>
        <li><a href="${mailto(SUPPORT_EMAIL)}">${SUPPORT_EMAIL}</a></li>
        <li><a href="${mailto(PRIVACY_EMAIL)}">${PRIVACY_EMAIL}</a></li>
        <li><a href="${mailto(SECURITY_EMAIL)}">${SECURITY_EMAIL}</a></li>
        <li class="muted">We reply ${SUPPORT_HOURS}.</li>
      </ul>
    </div>
  </div>
  <div class="wrap foot-legal">
    <p>&copy; ${year} ${COMPANY}</p>
    ${legalLine ? html`<p class="legal-line">${legalLine}</p>\n` : ''}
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

function legalDoc(o: SiteOptions, page: LegalPage): PageSpec & { draft: boolean } {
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
  )}<li><a href="${SECURITY_PATH}"><span class="doc-name">${SECURITY_LABEL}</span><span class="doc-sum">${SECURITY_SUMMARY}</span></a></li></ul>
</section>`,
  }
}

// --- Security disclosure (beta E11; kb/runbooks/security-testing.md) -----------------------------------------------

/** The disclosure policy's path, name and one-line summary (the footer, the legal index and security.txt point here). */
export const SECURITY_PATH = '/legal/security/'
const SECURITY_LABEL = 'Security'
const SECURITY_SUMMARY = 'How to report a security problem to Owletly, what we test, and what you can expect from us.'

/**
 * /.well-known/security.txt (RFC 9116; also at /security.txt, the older place): the contact, where the policy is, and
 * an expiry six months after the build so a stale copy is never trusted (the release rebuilds the site; the
 * security-testing runbook checks the date).
 */
export function securityTxt(domain: string, builtAt: Date): string {
  const expires = new Date(Date.UTC(builtAt.getUTCFullYear(), builtAt.getUTCMonth() + 6, builtAt.getUTCDate()))
  return [
    `# Owletly security contact (RFC 9116). How we handle reports: https://${domain}${SECURITY_PATH}`,
    `Contact: mailto:${SECURITY_EMAIL}`,
    `Expires: ${expires.toISOString().replace(/\.\d{3}Z$/, 'Z')}`,
    'Preferred-Languages: en, bn',
    `Canonical: https://${domain}/.well-known/security.txt`,
    `Policy: https://${domain}${SECURITY_PATH}`,
    '',
  ].join('\n')
}

/**
 * The disclosure policy. Engineering's statement of how reports are handled (owner: the Owletly team; not one of the
 * founders' legal drafts, so no draft banner and indexed): where to write, what is in scope, the rules that keep a
 * researcher and our merchants' shoppers safe, and the times we hold ourselves to (SEV1 cover 10:00-22:00 Dhaka,
 * D-1692; triage and fix targets from kb/runbooks/security-testing.md).
 */
function securityPage(domain: string): PageSpec {
  // the host blocks of deploy/prod/caddy/Caddyfile (the site build has no copy of it: render.test.ts reads the file and
  // fails when a block is added or removed without this list following)
  const hosts = ['', 'www.', 'app.', 'pay.', 'api.', 'auth.', 'ops.', 'ops-api.', 'mon.', 'mail.', 'mta-sts.', 'status.'].map((h) => `${h}${domain}`)
  return {
    path: 'legal/security/index.html',
    canonical: SECURITY_PATH,
    title: 'Security and responsible disclosure · Owletly',
    description: SECURITY_SUMMARY,
    body: html`<article class="legal wrap-narrow">
  <p class="crumbs"><a href="/legal/">Legal</a></p>
  <h1>Security and responsible disclosure</h1>
  <div class="prose">
<p><em>Last updated ${SECURITY_POLICY_UPDATED}.</em> Owletly runs other people’s shops, so a security problem in it is a problem for every business and shopper on it. If you have found one, we want to hear from you, and we will treat you as a partner, not a suspect. This page says how to reach us, what is in scope, the rules we ask you to keep, and what you can expect back. A machine-readable copy of the contact is at <a href="/.well-known/security.txt">/.well-known/security.txt</a>.</p>
<h2 id="report">How to report</h2>
<p>Write to <a href="${mailto(SECURITY_EMAIL)}">${SECURITY_EMAIL}</a>, in English or Bangla. Tell us what you found, where (the address and, for the API, the request), how to reproduce it, and what you think an attacker could do with it. Screenshots and a short proof of concept help; a whole data dump does not, and is against the rules below. If you think the problem is being exploited right now, put <strong>URGENT</strong> in the subject: the team is on cover from ${SUPPORT_HOURS} and reads urgent mail first.</p>
<p>We do not publish a PGP key yet. If your report holds details you would not send in plain email, write first without them and ask for a secure channel; we will set one up with you.</p>
<p>If you prefer, you may stay anonymous. We only need a way to answer you.</p>
<h2 id="scope">What is in scope</h2>
<p>Everything Owletly runs itself:</p>
<ul>
${hosts.map((h) => html`<li><code>${h}</code></li>\n`)}</ul>
<p>That includes the public site, the merchant console, the shopper pages (checkout links, advance-fee payments, order tracking, try-on and game links), the API (<code>/v1</code>, <code>/public</code>, <code>/hooks</code>, <code>/mcp</code>), the sign-in gate, the operators’ console and its API, our mail server, our monitoring and the public status page. We are especially interested in: reading, changing or deleting another business’s or another shopper’s data; getting into a workspace or an operator account without its credentials; forging a webhook, a payment confirmation or a signed link; making Owletly’s AI act outside the shop’s rules or reveal another shop’s information; and weaknesses in how consent is bound to the person and browser that gave it.</p>
<h2 id="out-of-scope">What is out of scope</h2>
<ul>
<li>The platforms and providers Owletly connects to (Meta, Shopify, WooCommerce, Daraz, Amazon, Whop, Google, AliExpress, bKash, Nagad, Stripe, SSLCommerz, couriers, SMS and telephone providers). Report those to them.</li>
<li>A merchant’s own website, shop or accounts. Owletly runs their shop’s pages, but their business is theirs.</li>
<li>Denial of service, volume or load testing, and anything that would slow Owletly down for the shops using it.</li>
<li>Social engineering, phishing or physical attacks on our team, our merchants or their shoppers.</li>
<li>Reports from automated scanners with no shown impact: a missing best-practice header, a version banner, a rate limit you could reach, a TLS cipher opinion. If you can show what it lets you do, it is in scope.</li>
<li>Anything that needs a stolen device or a compromised browser first.</li>
</ul>
<h2 id="rules">The rules</h2>
<ul>
<li>Test only with workspaces, accounts and shopper pages you created yourself. If you have no workspace of your own, write to us for a test one, and we will give you one on a copy of the system.</li>
<li>Never read, change or delete data that is not yours. If you reach someone else’s data by accident, stop, take nothing with you, and tell us what you saw.</li>
<li>Do not pay, order or send messages to real shoppers or merchants. Use your own test shop.</li>
<li>Do not run automated high-volume scans against the live system. Ask us for the rehearsal copy if your method needs them.</li>
<li>Give us time to fix it before you tell anyone else: 90 days from your report, or sooner if we have fixed it and agree, or longer if we ask and explain why.</li>
<li>Do not ask for payment as a condition of your report. We do not run a paid bug bounty yet.</li>
</ul>
<h2 id="promise">What you can expect from us</h2>
<ul>
<li>An acknowledgement within <strong>3 business days</strong>, and a first assessment within <strong>7</strong>.</li>
<li>Honest, regular news about what we found and when we expect to fix it. Our targets: a problem that exposes shops’ or shoppers’ data or lets someone into an account is fixed within 7 days of confirmation; other high-impact problems within 30 days; the rest within 90.</li>
<li>A note when it is fixed, and, if you want it, your name in our release notes.</li>
<li>No legal action from us, and our support against action by others, for research done in good faith within these rules. We consider research that keeps to this page to be authorised. If something is unclear, ask first.</li>
</ul>
<p>Shoppers and merchants with a question about their own data should write to <a href="${mailto(PRIVACY_EMAIL)}">${PRIVACY_EMAIL}</a> instead (see our <a href="/legal/privacy/">privacy policy</a>). This page describes how our team works; it is not a contract and does not change our <a href="/legal/terms/">terms of service</a>.</p>
  </div>
</article>`,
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

/**
 * Every page of owletly.com, plus the pricing page's generated stylesheet (assets/pricing-<hash>.css) and security.txt
 * (/.well-known/security.txt and /security.txt).
 */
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
    securityPage(o.domain),
    notFound(),
  ]
  const txt = securityTxt(o.domain, opts.builtAt ?? new Date())
  return new Map<string, string>([
    ...pages.map((p) => [p.path, document(o, p)] as const),
    [pricing.cssPath, pricing.css],
    ['.well-known/security.txt', txt],
    ['security.txt', txt],
  ])
}

/** The page a dev-server request path serves ('/legal/terms/' → 'legal/terms/index.html'), or null. */
export function pageFor(site: Site, urlPath: string): string | null {
  const path = decodeURIComponent(urlPath.split(/[?#]/)[0]!).replace(/^\/+/, '')
  const candidates = path === '' ? ['index.html'] : path.endsWith('/') ? [`${path}index.html`] : [path, `${path}/index.html`]
  for (const c of candidates) if (site.has(c)) return c
  return null
}
