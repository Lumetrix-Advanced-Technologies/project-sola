/**
 * npm run demo:build: the shareable demo as one static site in apps/demo/dist (kb/runbooks/demo.md §1).
 *
 *   /        apps/site: owletly.com (the landing, the pricing page, the draft legal pages), with the demo banner
 *   /app/    apps/console, built with VITE_OWLETLY_DEMO=1 under /app/ (the demo shop owner, signed in)
 *   /ops/    apps/ops, under /ops/ (the demo platform operator, signed in)
 *   /pay/    apps/checkout, under /pay/ (opens the demo payment link)
 *
 * The apps are their normal production builds plus the demo hook in each entry file (src/runtime): msw answers their API
 * from apps/demo/fixtures, so the site works on any static host. Next to the pages (scripts/lib/host.ts):
 *  - _headers: each app's own security headers (deploy/web/headers.ts, as its build wrote them) on its own path, the
 *    site's on the site's paths, noindex on everything;
 *  - _redirects: the apps' deep links, the shopper pages' own paths (/o/…, /try/…, /play/…) into /pay/, and the
 *    not-in-the-demo problem for any API request that reaches the host;
 *  - robots.txt (Disallow: /) and each app's mockServiceWorker.js (from the installed msw, so they always match).
 *
 * The console's policy is built without live Meta connect's origins (OWLETLY_WEB_META=off): the demo loads no Meta SDK.
 */
import { execFileSync } from 'node:child_process'
import { existsSync, readFileSync, readdirSync, rmSync, statSync, writeFileSync } from 'node:fs'
import { join, relative } from 'node:path'
import { DEMO_APPS, notInDemoProblem } from '../src/fixtures.ts'
import { BANNER_SHORT, BANNER_TEXT, DEMO_PARTS } from '../src/runtime/parts.ts'
import { NOT_IN_DEMO_FILE, PREFIX, headersOf, patchWorker, renderHeaders, renderRedirects, type Header } from './lib/host.ts'

const ROOT = join(import.meta.dirname, '../../..')
const DEMO = join(ROOT, 'apps/demo')
const DIST = join(DEMO, 'dist')
// Vite's own entry run by this Node: node_modules/.bin/vite is a shell script, which Windows cannot execute
const VITE = join(ROOT, 'node_modules/vite/bin/vite.js')
const log = (line: string) => console.log(`[demo:build] ${line}`)

function git(...args: string[]): string {
  try {
    return execFileSync('git', args, { cwd: ROOT, encoding: 'utf8', stdio: ['ignore', 'pipe', 'ignore'] }).trim()
  } catch {
    return ''
  }
}

function vite(app: string, args: string[], env: Record<string, string>): void {
  execFileSync(process.execPath, [VITE, 'build', '--logLevel', 'warn', ...args], { cwd: join(ROOT, 'apps', app), env: { ...process.env, ...env }, stdio: 'inherit' })
}

function walk(dir: string): string[] {
  return readdirSync(dir).flatMap((f) => {
    const p = join(dir, f)
    return statSync(p).isDirectory() ? walk(p) : [p]
  })
}

/** The site's demo banner: plain HTML styled by a stylesheet of its own (the site's policy allows no script, no inline style). */
function siteBanner(): string {
  const nav = DEMO_PARTS.map((p) => `<a href="${p.href}"${p.app === 'site' ? ' aria-current="page"' : ''}>${p.label}</a>`).join('')
  return `<div class="owl-demo-bar" role="region" aria-label="Demo notice"><span class="owl-demo-bar__dot" aria-hidden="true"></span><span class="owl-demo-bar__text"><span class="owl-demo-bar__long">${BANNER_TEXT}</span><span class="owl-demo-bar__short">${BANNER_SHORT}</span></span><nav class="owl-demo-bar__nav" aria-label="Demo parts">${nav}</nav></div>`
}

function main(): void {
  for (const app of DEMO_APPS) {
    if (!existsSync(join(DEMO, 'fixtures', `${app}.json`))) throw new Error(`apps/demo/fixtures/${app}.json is missing: run npm run demo:record first`)
  }
  rmSync(DIST, { recursive: true, force: true })
  const build = `demo-${git('rev-parse', '--short', 'HEAD') || 'local'}`

  // 1. the site at the root (static pages, no script)
  log('site → /')
  vite('site', ['--outDir', DIST, '--emptyOutDir'], {})
  const siteHeaders = headersOf(readFileSync(join(DIST, '_headers'), 'utf8'))

  // 2. the apps under their paths, each with the demo hook switched on
  const appHeaders: Partial<Record<(typeof DEMO_APPS)[number], Header[]>> = {}
  const worker = patchWorker(readFileSync(join(ROOT, 'node_modules/msw/lib/mockServiceWorker.js'), 'utf8'))
  for (const app of DEMO_APPS) {
    const prefix = PREFIX[app]
    const out = join(DIST, prefix)
    log(`${app} → ${prefix}`)
    vite(app, ['--base', prefix, '--outDir', out, '--emptyOutDir'], {
      VITE_OWLETLY_DEMO: '1',
      VITE_OWLETLY_BUILD: build,
      VITE_OWLETLY_API_URL: '',
      OWLETLY_WEB_META: 'off',
    })
    appHeaders[app] = headersOf(readFileSync(join(out, '_headers'), 'utf8'))
    rmSync(join(out, '_headers'))
    writeFileSync(join(out, 'mockServiceWorker.js'), worker)
    // the web app manifest's icons, start and scope are root paths in production
    const manifest = join(out, 'site.webmanifest')
    if (existsSync(manifest)) writeFileSync(manifest, readFileSync(manifest, 'utf8').replace(/"(src|start_url|scope)": "\//g, `"$1": "${prefix}`))
    // every page of the demo stays out of search engines
    const index = join(out, 'index.html')
    const html = readFileSync(index, 'utf8')
    if (!/<meta name="robots"/.test(html)) writeFileSync(index, html.replace('<head>', '<head>\n    <meta name="robots" content="noindex, nofollow" />'))
  }

  // 3. the site's pages: noindex, the console link pointing at this site's console, the demo banner
  const css = readFileSync(join(DEMO, 'src/runtime/demo.css'), 'utf8')
  writeFileSync(join(DIST, 'assets', 'demo-site.css'), css)
  const appDirs = Object.values(PREFIX).map((p) => join(DIST, p))
  const pages = walk(DIST).filter((f) => f.endsWith('.html') && !appDirs.some((d) => f.startsWith(d)))
  for (const page of pages) {
    const html = readFileSync(page, 'utf8')
      .replace(/<html([^>]*)>/, (m, attrs: string) => (attrs.includes('class=') ? m : `<html${attrs} class="owl-demo">`))
      .replace('</head>', '  <meta name="robots" content="noindex, nofollow" />\n    <link rel="stylesheet" href="/assets/demo-site.css" />\n  </head>')
      .replace(/<body([^>]*)>/, (m) => `${m}\n${siteBanner()}`)
      .replace(/https:\/\/app\.owletly\.com\/?/g, PREFIX.console)
    writeFileSync(page, html)
  }

  // 4. host rules
  const sitePaths = ['/', '/assets/*']
  for (const page of pages) {
    const rel = `/${relative(DIST, page).replace(/\\/g, '/')}`
    sitePaths.push(rel)
    if (rel.endsWith('/index.html') && rel !== '/index.html') {
      const dir = rel.slice(0, -'index.html'.length)
      sitePaths.push(dir.slice(0, -1), dir)
    }
  }
  writeFileSync(join(DIST, NOT_IN_DEMO_FILE.slice(1)), `${JSON.stringify(notInDemoProblem('GET', '/').body)}\n`)
  writeFileSync(join(DIST, 'robots.txt'), 'User-agent: *\nDisallow: /\n')
  for (const f of readdirSync(DIST)) if (statSync(join(DIST, f)).isFile() && !f.startsWith('_')) sitePaths.push(`/${f}`)
  writeFileSync(join(DIST, '_headers'), renderHeaders({ site: { headers: siteHeaders, paths: sitePaths }, apps: appHeaders }))
  writeFileSync(join(DIST, '_redirects'), renderRedirects())

  const files = walk(DIST)
  const size = files.reduce((n, f) => n + statSync(f).size, 0)
  log(`done: ${relative(ROOT, DIST)} (${(size / 1024 / 1024).toFixed(1)} MiB, ${files.length} files, build ${build})`)
}

main()
