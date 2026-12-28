// @vitest-environment node
/**
 * deploy/web: the security headers of the console, ops, checkout and the owletly.com site. Runs with the ops workspace's tests
 * (apps/ops/vitest.config.ts includes deploy/web). The reference host configs in deploy/web/hosts/ are file
 * snapshots: after an intended policy change run `npx vitest run -u ../../deploy/web` in apps/ops and review the diff.
 */
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import type { Plugin, UserConfig } from 'vite'
import { consolePolicy } from '../../apps/console/src/csp'
import { FB_SDK_URL, META_ORIGINS } from '../../apps/console/src/modules/connect/lib/metaSdk'
import {
  ASSET_CACHE,
  HEADER_ONLY_DIRECTIVES,
  HSTS,
  HTML_CACHE,
  PAGES_DEFAULT_CACHE,
  WEB_APPS,
  cspString,
  headerDirectives,
  metaDirectives,
  parseCsp,
  securityHeaders,
  type Directives,
  type Stage,
  type WebApp,
} from './headers'
import { NOT_FOUND_PAGE, OPS_API_PROXY, PRODUCTION_DOMAINS, REFERENCE_API, SERVING, hostTarget, referenceTarget, renderAll, renderCaddy, renderCaddySite, renderEnvoy, renderHeadersFile, renderNginx } from './hosts'
import { PLUGIN_NAME, owletlyHeaders } from './vite'

const header = (h: [string, string][], name: string) => h.find(([n]) => n.toLowerCase() === name.toLowerCase())?.[1]
const without = (d: Directives, names: readonly string[]) => d.filter(([n]) => !names.includes(n))
const directive = (d: Directives, name: string) => d.find(([n]) => n === name)?.[1]

/** `_headers` back into rules: path → [name, value][] (the format Netlify and Cloudflare Pages read). */
function parseHeadersFile(text: string): Map<string, [string, string][]> {
  const rules = new Map<string, [string, string][]>()
  let current: [string, string][] | null = null
  for (const line of text.split('\n')) {
    if (!line.trim() || line.startsWith('#')) continue
    if (!line.startsWith(' ')) rules.set(line.trim(), (current = []))
    else {
      const i = line.indexOf(':')
      current!.push([line.slice(0, i).trim(), line.slice(i + 1).trim()])
    }
  }
  return rules
}

// ───────────────────────── the plugin, as the apps' vite configs use it ─────────────────────────

type Hook = (...args: unknown[]) => unknown
const call = (p: Plugin, name: keyof Plugin, self: unknown, ...args: unknown[]) => {
  const h = p[name] as Hook | { handler: Hook } | undefined
  return typeof h === 'function' ? h.apply(self, args) : h?.handler.apply(self, args)
}

/** Runs the plugin's hooks like `vite build`: the meta tag it injects and the dist/_headers it emits. */
function build(p: Plugin, env: Record<string, string> = {}) {
  call(p, 'configResolved', null, { env, root: '/x', build: { outDir: 'dist' } })
  const tags = call(p, 'transformIndexHtml', null, '<html></html>', { path: '/index.html', filename: '/x/index.html' }) as { attrs: Record<string, string> }[]
  const emitted: Record<string, string> = {}
  call(p, 'generateBundle', { emitFile: (f: { fileName: string; source: string }) => (emitted[f.fileName] = f.source), info: () => undefined }, {}, {}, false)
  return { meta: tags.map((t) => t.attrs).find((a) => a['http-equiv'] === 'Content-Security-Policy')?.content, headersFile: emitted._headers }
}

/** The headers a dev or preview server sends (the middleware the plugin installs). */
function served(p: Plugin, stage: 'dev' | 'preview', env: Record<string, string> = {}) {
  call(p, 'configResolved', null, { env, root: '/x', build: { outDir: 'dist' } })
  let mw: ((req: unknown, res: unknown, next: () => void) => void) | undefined
  call(p, stage === 'dev' ? 'configureServer' : 'configurePreviewServer', null, { middlewares: { use: (fn: typeof mw) => (mw = fn) } })
  const sent: [string, string][] = []
  let nexted = false
  mw!({}, { setHeader: (n: string, v: string) => sent.push([n, v]) }, () => (nexted = true))
  expect(nexted).toBe(true)
  return sent
}

const flat = (xs: unknown[]): unknown[] => xs.flatMap((x) => (Array.isArray(x) ? flat(x) : [x]))

/** The plugin instance an app's real vite.config.ts registers. */
async function pluginOf(app: WebApp): Promise<Plugin> {
  const mod = (await import(`../../apps/${app}/vite.config.ts`)) as { default: UserConfig }
  const plugins = flat(mod.default.plugins ?? []).filter((x): x is Plugin => Boolean(x && typeof x === 'object' && 'name' in x))
  const mine = plugins.filter((x) => x.name === PLUGIN_NAME)
  expect(mine, `${app}/vite.config.ts registers owletlyHeaders once`).toHaveLength(1)
  return mine[0]!
}

describe('one source of truth per app', () => {
  it.each(WEB_APPS)('%s: the vite config uses deploy/web and sets no CSP of its own', async (app) => {
    const src = readFileSync(fileURLToPath(new URL(`../../apps/${app}/vite.config.ts`, import.meta.url)), 'utf8')
    const code = src.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/.*$/gm, '') // comments may explain the policy
    expect(code).toContain(`owletlyHeaders('${app}')`)
    expect(code).not.toMatch(/http-equiv|-src|frame-ancestors|Opener-Policy|setHeader/)
    await pluginOf(app)
  })

  it('apps/console/src/csp.ts tells where its policy goes: through deploy/web/headers.ts, not vite.config.ts', () => {
    const src = readFileSync(fileURLToPath(new URL('../../apps/console/src/csp.ts', import.meta.url)), 'utf8')
    const doc = src.slice(0, src.indexOf('*/')).replace(/\s*\n\s*\*\s?/g, ' ')
    expect(doc).toContain('deploy/web/headers.ts is the one source of truth')
    expect(doc).toMatch(/dev and preview servers/)
    // the story from before deploy/web: vite.config.ts injecting the meta tag, no CSP in dev, COOP left to the host
    expect(doc).not.toMatch(/vite\.config\.ts injects|Dev has none|host must not send/)
  })

  it('the console sends exactly the policy apps/console/src/csp.ts pins (Meta SDK origins included)', () => {
    expect(cspString(metaDirectives('console'))).toBe(consolePolicy())
    expect(cspString(metaDirectives('console', { apiOrigin: 'https://api.owletly.com' }))).toBe(consolePolicy({ apiOrigin: 'https://api.owletly.com' }))
    const h = parseCsp(header(securityHeaders('console'), 'Content-Security-Policy')!)
    expect(directive(h, 'script-src')).toContain(new URL(FB_SDK_URL).origin + '/en_US/')
    for (const o of META_ORIGINS) {
      expect(directive(h, 'frame-src')).toContain(o)
      expect(directive(h, 'connect-src')).toContain(o)
    }
  })
})

describe('the meta-tag CSP and the header CSP never drift apart', () => {
  it.each(WEB_APPS)('%s: the header is the meta policy plus frame-ancestors, at every API origin', (app) => {
    for (const apiOrigin of ['', 'https://api.owletly.com', 'http://localhost:8080']) {
      const meta = metaDirectives(app, { apiOrigin })
      for (const stage of ['preview', 'production'] as Stage[]) {
        const h = parseCsp(header(securityHeaders(app, { apiOrigin, stage }), 'Content-Security-Policy')!)
        expect(without(h, HEADER_ONLY_DIRECTIVES)).toEqual(meta)
        expect(h.map(([n]) => n).filter((n) => !meta.some(([m]) => m === n))).toEqual([...HEADER_ONLY_DIRECTIVES])
      }
      // a meta policy ignores frame-ancestors: it must never be put there
      expect(directive(meta, 'frame-ancestors')).toBeUndefined()
    }
  })

  it.each(WEB_APPS)('%s: what the real vite config builds — the index.html meta tag equals dist/_headers minus frame-ancestors', async (app) => {
    const envs: Record<string, string>[] = [{}, { VITE_OWLETLY_API_URL: 'https://api.owletly.com/' }, { VITE_OWLETLY_API_URL: 'http://localhost:8080' }]
    for (const env of envs) {
      const { meta, headersFile } = build(await pluginOf(app), env)
      expect(meta).toBeTruthy()
      const all = parseHeadersFile(headersFile!).get('/*')!
      const sent = parseCsp(header(all, 'Content-Security-Policy')!)
      expect(without(sent, HEADER_ONLY_DIRECTIVES)).toEqual(parseCsp(meta!))
      expect(directive(sent, 'frame-ancestors')).toEqual(["'none'"])
      expect(all).toEqual(securityHeaders(app, { apiOrigin: env.VITE_OWLETLY_API_URL ? new URL(env.VITE_OWLETLY_API_URL).origin : '', stage: 'production' }))
    }
  })

  it('a cross-origin API reaches connect-src (console and ops) from the build environment', () => {
    for (const app of ['console', 'ops'] as const) {
      const { meta } = build(owletlyHeaders(app), { VITE_OWLETLY_API_URL: 'https://api.example.com/' })
      expect(directive(parseCsp(meta!), 'connect-src')).toContain('https://api.example.com')
      expect(directive(parseCsp(meta!), 'script-src')).not.toContain('https://api.example.com')
    }
    // checkout: an https API is already allowed by https:, a plain-http one (a LAN test host) is added
    expect(directive(metaDirectives('checkout', { apiOrigin: 'https://api.example.com' }), 'connect-src')).not.toContain('https://api.example.com')
    expect(directive(metaDirectives('checkout', { apiOrigin: 'http://10.0.0.5:8080' }), 'connect-src')).toContain('http://10.0.0.5:8080')
  })

  it('dev and preview servers send the same headers as the build (dev adds only what HMR needs)', () => {
    for (const app of WEB_APPS) {
      const preview = served(owletlyHeaders(app), 'preview')
      expect(preview).toEqual(securityHeaders(app, { stage: 'preview' }))
      expect(header(preview, 'Strict-Transport-Security')).toBeUndefined()
      expect(securityHeaders(app, { stage: 'production' }).filter(([n]) => n !== 'Strict-Transport-Security')).toEqual(preview)

      const dev = served(owletlyHeaders(app), 'dev')
      const prodCsp = parseCsp(header(preview, 'Content-Security-Policy')!)
      const devCsp = parseCsp(header(dev, 'Content-Security-Policy')!)
      expect(devCsp.map(([n]) => n)).toEqual(prodCsp.map(([n]) => n))
      for (const [name, sources] of devCsp) {
        const extra = sources.filter((s) => !directive(prodCsp, name)!.includes(s))
        expect(extra).toEqual(name === 'script-src' ? ["'unsafe-inline'"] : name === 'connect-src' ? ['ws:', 'wss:'] : [])
      }
      expect(dev.filter(([n]) => n !== 'Content-Security-Policy')).toEqual(preview.filter(([n]) => n !== 'Content-Security-Policy'))
    }
  })

  it('OWLETLY_DEV_CSP=off drops only the dev CSP', () => {
    process.env.OWLETLY_DEV_CSP = 'off'
    try {
      const dev = served(owletlyHeaders('console'), 'dev')
      expect(header(dev, 'Content-Security-Policy')).toBeUndefined()
      expect(header(dev, 'Cross-Origin-Opener-Policy')).toBe('same-origin-allow-popups')
      expect(header(served(owletlyHeaders('console'), 'preview'), 'Content-Security-Policy')).toBeTruthy()
    } finally {
      delete process.env.OWLETLY_DEV_CSP
    }
  })
})

describe('framing and opener policy per app', () => {
  it.each(WEB_APPS)('%s: never framed (frame-ancestors none, X-Frame-Options DENY for old WebViews)', (app) => {
    for (const stage of ['dev', 'preview', 'production'] as Stage[]) {
      const h = securityHeaders(app, { stage })
      expect(directive(headerDirectives(app, { stage }), 'frame-ancestors')).toEqual(["'none'"])
      expect(header(h, 'X-Frame-Options')).toBe('DENY')
      expect(header(h, 'X-Content-Type-Options')).toBe('nosniff')
    }
  })

  it('console: COOP keeps Meta’s login popup (same-origin-allow-popups, never same-origin)', () => {
    for (const stage of ['dev', 'preview', 'production'] as Stage[]) expect(header(securityHeaders('console', { stage }), 'Cross-Origin-Opener-Policy')).toBe('same-origin-allow-popups')
  })

  it('ops and checkout open no popups: COOP same-origin', () => {
    expect(header(securityHeaders('ops'), 'Cross-Origin-Opener-Policy')).toBe('same-origin')
    expect(header(securityHeaders('checkout'), 'Cross-Origin-Opener-Policy')).toBe('same-origin')
  })

  it('referrers, powerful features, indexing and HSTS', () => {
    expect(header(securityHeaders('checkout'), 'Referrer-Policy')).toBe('no-referrer') // the link token is in the path
    expect(header(securityHeaders('ops'), 'Referrer-Policy')).toBe('same-origin')
    expect(header(securityHeaders('console'), 'Referrer-Policy')).toBe('strict-origin-when-cross-origin')
    for (const app of WEB_APPS) {
      const pp = header(securityHeaders(app), 'Permissions-Policy')!
      for (const f of ['microphone', 'geolocation', 'payment', 'serial', 'hid']) expect(pp).toContain(`${f}=()`)
      // the console's POS app scans barcodes with the camera and prints on a USB receipt printer (B4), on its own
      // origin only; no other app asks for either
      expect(pp).toContain(app === 'console' ? 'camera=(self)' : 'camera=()')
      expect(pp).toContain(app === 'console' ? 'usb=(self)' : 'usb=()')
      expect(pp).toContain(app === 'checkout' ? 'xr-spatial-tracking=(self)' : 'xr-spatial-tracking=()') // the try page's AR
      expect(header(securityHeaders(app), 'Strict-Transport-Security')).toBe(HSTS)
      expect(HSTS).toMatch(/max-age=(\d{8,})/)
      // the console's sign-in page and the owletly.com site may be indexed; ops and the shopper pages never
      expect(header(securityHeaders(app), 'X-Robots-Tag')).toBe(app === 'console' || app === 'site' ? undefined : 'noindex, nofollow')
    }
    expect(header(securityHeaders('site'), 'Referrer-Policy')).toBe('strict-origin-when-cross-origin')
    expect(header(securityHeaders('site'), 'Cross-Origin-Opener-Policy')).toBe('same-origin')
  })

  it('site: no script, no connection, no form, no plugin; only its own styles, fonts and images', () => {
    for (const stage of ['dev', 'preview', 'production'] as Stage[]) {
      const csp = headerDirectives('site', { stage })
      expect(directive(csp, 'default-src')).toEqual(["'none'"])
      // nothing may widen scripts or connections, not even in dev (the dev server serves the same static pages)
      expect(directive(csp, 'script-src')).toBeUndefined()
      expect(directive(csp, 'connect-src')).toBeUndefined()
      expect(directive(csp, 'form-action')).toEqual(["'none'"])
      expect(directive(csp, 'base-uri')).toEqual(["'none'"])
      for (const d of ['style-src', 'font-src']) expect(directive(csp, d)).toEqual(["'self'"])
      expect(directive(csp, 'img-src')).toEqual(["'self'", 'data:'])
      expect(cspString(csp)).not.toMatch(/unsafe|https:|\*/)
    }
  })
})

describe('host configs', () => {
  /** Every [name, value] a rendered config sets, read back with the format's own quoting. */
  const readBack: Record<string, (text: string) => [string, string][]> = {
    _headers: (t) => parseHeadersFile(t).get('/*')!,
    'nginx.conf': (t) => [...t.matchAll(/^ {4}add_header (\S+) +"([^"]*)" always;$/gm)].map((m) => [m[1]!, m[2]!]),
    Caddyfile: (t) => [...t.slice(t.indexOf('header {'), t.indexOf('-Server')).matchAll(/^\t\t(\S+) "([^"]*)"$/gm)].map((m) => [m[1]!, m[2]!]),
    'envoy.yaml': (t) =>
      [...t.slice(0, t.indexOf('  routes:')).matchAll(/key: ("[^"]*")\n\s+value: ("(?:[^"\\]|\\.)*")/g)].map((m) => [JSON.parse(m[1]!) as string, JSON.parse(m[2]!) as string]),
  }

  it.each(WEB_APPS)('%s: every format sets the full production header set, exactly once, with its value intact', (app) => {
    const t = referenceTarget(app)
    const files = renderAll(t)
    expect(Object.keys(files)).toEqual(Object.keys(readBack))
    for (const [file, text] of Object.entries(files)) expect(readBack[file]!(text), file).toEqual(t.headers)
    expect(header(t.headers, 'Strict-Transport-Security')).toBe(HSTS)
    expect(files['nginx.conf']).toContain(`server_name ${PRODUCTION_DOMAINS[app]};`)
    expect(files.Caddyfile).toContain(`${PRODUCTION_DOMAINS[app]} {`)
    expect(files['envoy.yaml']).toContain(`domains: ["${PRODUCTION_DOMAINS[app]}"]`)
  })

  /**
   * The Cache-Control a 200 response for `path` carries under a rendered config, read back with that host's own rules
   * (undefined: the config sets none, so the host's default applies). dist/ holds index.html and assets/<hashed>.js;
   * any other path is a deep link of the SPA, answered with index.html.
   */
  const cacheOf: Record<string, (text: string, path: string) => string | undefined> = {
    // Netlify and Cloudflare Pages apply every rule whose path matches, joining the values of a header set twice
    _headers: (t, path) => {
      const values = [...parseHeadersFile(t)]
        .filter(([rule]) => (rule.endsWith('*') ? path.startsWith(rule.slice(0, -1)) : rule === path))
        .flatMap(([, hs]) => hs.filter(([n]) => n.toLowerCase() === 'cache-control').map(([, v]) => v))
      return values.length ? values.join(', ') : undefined
    },
    // nginx: the location with the longest matching prefix. `expires` writes a Cache-Control of its own (1y:
    // max-age=31536000, epoch: no-cache); a server-level add_header with a variable sends what the location set it to
    'nginx.conf': (t, path) => {
      const server = t.slice(0, t.indexOf('\n    location '))
      const loc = [...t.matchAll(/^ {4}location (\/\S*) \{\n([\s\S]*?)^ {4}\}$/gm)]
        .map((m) => ({ prefix: m[1]!, body: m[2]! }))
        .filter((l) => path.startsWith(l.prefix))
        .sort((a, b) => b.prefix.length - a.prefix.length)[0]!
      const values: string[] = []
      const expires = loc.body.match(/^\s+expires (\S+);$/m)?.[1]
      if (expires) values.push(expires === 'epoch' ? 'no-cache' : expires === '1y' ? 'max-age=31536000' : `expires ${expires}`)
      for (const [, v] of server.matchAll(/^ {4}add_header Cache-Control (\S+?)(?: always)?;$/gm)) {
        const set = (scope: string) => scope.match(new RegExp(`^\\s+set \\${v} "([^"]*)";$`, 'm'))?.[1]
        values.push((v!.startsWith('$') ? (set(loc.body) ?? set(server)) : (JSON.parse(v!) as string)) ?? '')
      }
      return values.length ? values.join(', ') : undefined
    },
    // Caddy: the `handle` block whose path matcher matches, the bare one otherwise; its `header … Cache-Control`
    'Caddyfile': (t, path) => {
      const blocks = [...t.matchAll(/^\thandle(?: (\S+))? \{\n([\s\S]*?)^\t\}$/gm)].map((m) => ({ matcher: m[1], body: m[2]! }))
      const block = blocks.find((b) => b.matcher && (b.matcher.endsWith('*') ? path.startsWith(b.matcher.slice(0, -1)) : b.matcher === path)) ?? blocks.find((b) => !b.matcher)
      const values = [...(block?.body ?? '').matchAll(/^\t+header (?:\S+ )?Cache-Control "([^"]*)"$/gm)].map((m) => m[1]!)
      return values.length ? values.join(', ') : undefined
    },
    // Envoy: the first route that matches, and the Cache-Control it adds
    'envoy.yaml': (t, path) => {
      const route = t
        .slice(t.indexOf('  routes:'))
        .split('\n  - match:')
        .slice(1)
        .find((r) => {
          const [, kind, value] = r.match(/^\s+(path|prefix): ("[^"]*")$/m)!
          return kind === 'path' ? path === JSON.parse(value!) : path.startsWith(JSON.parse(value!) as string)
        })
      const m = route?.match(/key: "Cache-Control"\n\s+value: ("(?:[^"\\]|\\.)*")/)
      return m ? (JSON.parse(m[1]!) as string) : undefined
    },
  }
  const HASHED = '/assets/index-B7q2xZ9c.js'
  const PAGES = ['/', '/index.html', '/tenants/01a23fac-20e0-75a0-95ff-467ed45a9cf0']

  it.each(WEB_APPS)('%s: every format sends exactly the documented Cache-Control: hashed assets for a year, the HTML revalidates', (app) => {
    const files = renderAll(referenceTarget(app))
    expect(Object.keys(files)).toEqual(Object.keys(cacheOf))
    for (const [file, text] of Object.entries(files)) {
      expect(cacheOf[file]!(text, HASHED), `${file} ${HASHED}`).toBe(ASSET_CACHE)
      // _headers cannot carry no-cache (a rule cannot leave out /assets/, and overlapping values are joined): the
      // host's own default applies, which revalidates every use as well
      for (const page of PAGES) expect(cacheOf[file]!(text, page), `${file} ${page}`).toBe(file === '_headers' ? undefined : HTML_CACHE)
    }
    expect(ASSET_CACHE).toBe('public, max-age=31536000, immutable')
    expect(HTML_CACHE).toBe('no-cache')
    expect(PAGES_DEFAULT_CACHE).toMatch(/\bmax-age=0\b.*\bmust-revalidate\b/)
  })

  it('a missing hashed file is a plain 404 (nginx, Caddy): never index.html, never cached for a year', () => {
    const t = referenceTarget('console')
    const nginx = renderNginx(t)
    // a location's own add_header would drop the server-level security headers: a location only sets the variable
    expect(nginx.slice(nginx.indexOf('\n    location '))).not.toContain('add_header')
    expect(nginx).toMatch(/location \/assets\/ \{[^}]*\n\s+try_files \$uri =404;\n/)
    // without `always` nginx adds it to 200, 201, 204, 206, 301, 302, 303, 304, 307 and 308 only: never to the 404
    expect(nginx).toMatch(/^ {4}add_header Cache-Control \$owletly_cache_control;$/m)
    const caddy = renderCaddy(t)
    const assets = caddy.match(/^\thandle \/assets\/\* \{\n([\s\S]*?)^\t\}$/m)?.[1] ?? ''
    expect(assets).toMatch(/^\t\t@hashed file\n\t\theader @hashed Cache-Control "/m) // only a file that exists
    expect(assets).toMatch(/^\t\t@missing not file\n\t\trespond @missing 404$/m) // a response, so the security headers apply
    expect(assets).not.toContain('try_files')
    // Envoy: the cluster serves the files; its contract says so
    expect(renderEnvoy(t)).toMatch(/a missing file under \/assets\/ is\n# a 404/)
  })

  it('the static site: a missing page is its 404 page with status 404, never the landing page; the SPAs keep their fallback', () => {
    expect(SERVING).toEqual({ console: 'spa', ops: 'spa', checkout: 'spa', site: 'static' })
    const site = referenceTarget('site')
    const nginx = renderNginx(site)
    expect(nginx).toMatch(/^ {4}error_page 404 \/404\.html;\n {4}location = \/404\.html \{\n {8}internal;\n {4}\}$/m)
    expect(nginx).toMatch(/location \/ \{\n {8}try_files \$uri \$uri\/ =404;\n/)
    expect(nginx).not.toContain('/index.html;')
    const caddy = renderCaddy(site)
    expect(caddy).toMatch(/^\t@nopage not file \{path\} \{path\}\/index\.html\n\thandle @nopage \{\n\t\trewrite \* \/404\.html\n\t\tfile_server \{\n\t\t\tstatus 404\n\t\t\}\n\t\}$/m)
    // the 404 is a normal response (the deferred security header block applies) and carries no Cache-Control
    expect(caddy.match(/^\thandle @nopage \{\n([\s\S]*?)^\t\}$/m)?.[1]).not.toContain('Cache-Control')
    expect(caddy).not.toContain('try_files {path} /index.html')
    expect(renderEnvoy(site)).toContain('answers a path that is not a page with /404.html and status 404')
    expect(NOT_FOUND_PAGE).toBe('/404.html')
    for (const app of ['console', 'ops', 'checkout'] as const) {
      expect(renderNginx(referenceTarget(app))).toContain('try_files $uri $uri/ /index.html;')
      expect(renderCaddy(referenceTarget(app))).toContain('try_files {path} /index.html')
      expect(renderCaddy(referenceTarget(app))).not.toContain('@nopage')
    }
    expect(PRODUCTION_DOMAINS.site).toBe('owletly.com')
  })

  it('never serves the _headers file', () => {
    const t = referenceTarget('console')
    expect(renderNginx(t)).toMatch(/location = \/_headers \{\s+return 404;/)
    expect(renderCaddy(t)).toMatch(/^\thandle \/_headers \{\n\t\trespond 404\n\t\}$/m)
    expect(renderEnvoy(t)).toMatch(/path: "\/_headers"\n\s+direct_response:\n\s+status: 404/)
  })

  it('kb/runbooks/web-hosting.md documents the caching the configs send', () => {
    const doc = readFileSync(fileURLToPath(new URL('../../kb/runbooks/web-hosting.md', import.meta.url)), 'utf8')
    for (const value of [ASSET_CACHE, HTML_CACHE, PAGES_DEFAULT_CACHE]) expect(doc).toContain(`\`${value}\``)
  })

  it('refuses a value it cannot quote safely', () => {
    const bad = { ...hostTarget('ops'), headers: [['X-Test', 'a"b'] as [string, string]] }
    expect(() => renderNginx(bad)).toThrow(/cannot be written safely/)
    expect(() => renderCaddy({ ...bad, headers: [['X-Test', '{path}']] })).toThrow(/cannot be written safely/)
    expect(() => renderHeadersFile({ app: 'ops', headers: [['X-Test', 'a\nb']] })).toThrow(/cannot be written safely/)
  })

  // hosting-topology WEB-3, EDGE-4, DEP-5: the reference used to build ops against https://api.owletly.com, which
  // answers 404 for /ops. Ops is same-origin only (A-13): its policy names no API, and every standalone config forwards
  // the three paths it calls to one upstream; the console and the checkout name the API's own origin and forward nothing
  it('ops is same-origin only: its reference configs forward /ops, /v1 and /public; the console and checkout call api.', () => {
    expect(REFERENCE_API).toEqual({ console: 'https://api.owletly.com', ops: '', checkout: 'https://api.owletly.com', site: 'https://api.owletly.com' })
    const ops = referenceTarget('ops')
    const csp = parseCsp(header(ops.headers, 'Content-Security-Policy')!)
    expect(directive(csp, 'connect-src')).toEqual(["'self'"])
    expect(OPS_API_PROXY.paths).toEqual(['/ops/', '/v1/', '/public/'])
    const files = renderAll(ops)
    expect(files['nginx.conf']).toMatch(/^upstream owletly_ops_api \{\n {4}server 127\.0\.0\.1:8080;\n\}$/m)
    for (const path of OPS_API_PROXY.paths) {
      expect(files['nginx.conf']).toMatch(new RegExp(`location ${path} \\{\\n {8}set \\$owletly_cache_control "";\\n {8}client_max_body_size 16m;\\n(?: {8}proxy_set_header .*\\n)+ {8}proxy_pass http://owletly_ops_api;\\n {4}\\}`))
      expect(files.Caddyfile).toContain(`\thandle ${path}* {\n\t\treverse_proxy {$OWLETLY_OPS_API_UPSTREAM:127.0.0.1:8080}\n\t}\n`)
      expect(files['envoy.yaml']).toContain(`  - match:\n      prefix: "${path}"\n    route:\n      cluster: "owletly-ops-api"\n`)
    }
    // Envoy takes the first route that matches: the API's before the app's catch-all
    const envoy = files['envoy.yaml'] ?? ''
    expect(envoy.indexOf('prefix: "/ops/"')).toBeLessThan(envoy.indexOf('prefix: "/"'))
    for (const f of ['nginx.conf', 'Caddyfile', 'envoy.yaml']) expect(files[f], f).toMatch(/same-origin only \(A-13\)[\s\S]*sign-in gate, a VPN or an IP allow-list/)
    // site.caddy is imported by an edge that routes the API itself (deploy/prod/caddy/Caddyfile, the web stack)
    expect(renderCaddySite(ops)).not.toContain('reverse_proxy')
    for (const app of ['console', 'checkout', 'site'] as const) {
      const all = Object.values(renderAll(referenceTarget(app))).join('\n')
      expect(all, app).not.toMatch(/reverse_proxy|proxy_pass|owletly-ops-api/)
    }
    expect(directive(parseCsp(header(referenceTarget('console').headers, 'Content-Security-Policy')!), 'connect-src')).toContain('https://api.owletly.com')
    // a build of ops writes the same configs as before: only the reference forwards (OWLETLY_EDGE_OUT sits behind the bundled edge)
    expect(renderCaddy(hostTarget('ops'))).not.toContain('reverse_proxy')
  })

  it.each(WEB_APPS)('%s: the reference files in deploy/web/hosts/ match the generator (vitest -u after an intended change)', async (app) => {
    for (const [file, text] of Object.entries(renderAll(referenceTarget(app)))) await expect(text).toMatchFileSnapshot(`./hosts/${app}/${file}`)
  })
})
