// @vitest-environment node
/**
 * deploy/web/configure.mjs: one build, any API (kb/architecture/hosting-topology.md WEB-2; kb/runbooks/web-hosting.md
 * §3.3). The drift check of headers.test.ts holds for a configured build too: configuring a build made against origin A
 * for origin B gives exactly what a build against B gives (the meta policy, dist/_headers, the host configs, the runtime
 * file and the console's service worker), checked on the generated text for every app and on real `vite build` output
 * for the console, ops and checkout. Runs with the ops workspace's tests, like headers.test.ts.
 */
import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { cpSync, existsSync, mkdtempSync, mkdirSync, readFileSync, readdirSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { afterAll, describe, expect, it } from 'vitest'
import type { Plugin } from 'vite'
import { PAGE_API_META as SDK_PAGE_API_META, pageApiOriginIn, runtimeUrl } from '../../packages/sdk/src/runtime'
import { CONFIG_FILE, PAGE_API_META, configUrl, configure, namesPageApi, pageApiOf, parseArgs, renderConfig, retargetIndexHtml, retargetPolicyText, retargetSources, updatePrecache } from './configure.mjs'
import { WEB_APPS, cspString, metaDirectives, type WebApp } from './headers'
import { hostTarget, renderAll, renderCaddySite } from './hosts'
import { URL_VARIABLES, owletlyHeaders, runtimeConfigOf } from './vite'

const ROOT = fileURLToPath(new URL('../..', import.meta.url))
const ORIGINS = ['', 'https://api.owletly.com', 'https://api.example.com', 'http://localhost:8080', 'http://10.0.0.5:8080']
const SCRIPTED: WebApp[] = ['console', 'ops', 'checkout']

type Hook = (...args: unknown[]) => unknown
const call = (p: Plugin, name: keyof Plugin, self: unknown, ...args: unknown[]) => {
  const h = p[name] as Hook | { handler: Hook } | undefined
  return typeof h === 'function' ? h.apply(self, args) : h?.handler.apply(self, args)
}

/** What the plugin emits for a build in this environment: dist/_headers and dist/owletly-config.json (or none). */
function emitted(app: WebApp, env: Record<string, string>) {
  const p = owletlyHeaders(app)
  call(p, 'configResolved', null, { env, root: '/x', build: { outDir: 'dist' } })
  const files: Record<string, string> = {}
  call(p, 'generateBundle', { emitFile: (f: { fileName: string; source: string }) => (files[f.fileName] = f.source), info: () => undefined }, {}, {}, false)
  return files
}

describe('the runtime file every build writes (dist/owletly-config.json)', () => {
  it('the console, ops and checkout carry the build API origin and the three app URLs; the site (no script) none', () => {
    for (const app of SCRIPTED) {
      const f = emitted(app, { VITE_OWLETLY_API_URL: 'https://api.owletly.com/', VITE_OWLETLY_SITE_URL: 'https://owletly.com/', VITE_OWLETLY_CONSOLE_URL: 'https://app.owletly.com' })
      expect(JSON.parse(f[CONFIG_FILE]!)).toEqual({ apiUrl: 'https://api.owletly.com', consoleUrl: 'https://app.owletly.com', siteUrl: 'https://owletly.com', checkoutUrl: '' })
      expect(f[CONFIG_FILE]).toBe(renderConfig({ apiUrl: 'https://api.owletly.com', consoleUrl: 'https://app.owletly.com', siteUrl: 'https://owletly.com' }))
      expect(JSON.parse(emitted(app, {})[CONFIG_FILE]!)).toEqual({ apiUrl: '', consoleUrl: '', siteUrl: '', checkoutUrl: '' })
    }
    expect(emitted('site', { VITE_OWLETLY_API_URL: 'https://api.owletly.com' })[CONFIG_FILE]).toBeUndefined()
    expect(Object.values(URL_VARIABLES)).toEqual(['VITE_OWLETLY_CONSOLE_URL', 'VITE_OWLETLY_SITE_URL', 'VITE_OWLETLY_CHECKOUT_URL'])
  })

  it('a build refuses an API URL with a path and an app URL that is not one (instead of shipping a broken file)', () => {
    expect(() => emitted('console', { VITE_OWLETLY_API_URL: 'https://api.example.com/v1' })).toThrow(/no path/)
    expect(() => emitted('console', { VITE_OWLETLY_API_URL: 'api.example.com' })).toThrow()
    expect(() => runtimeConfigOf('', { VITE_OWLETLY_SITE_URL: 'owletly.com' })).toThrow(/VITE_OWLETLY_SITE_URL/)
  })

  it('configure.mjs and the SDK name the page meta tag alike', () => {
    expect(PAGE_API_META).toBe(SDK_PAGE_API_META)
    expect(namesPageApi('<meta name="owletly-api-origin" content="">')).toBe(true)
    expect(namesPageApi('<meta http-equiv="Content-Security-Policy" content="x">')).toBe(false)
  })

  it('configure.mjs and the SDK read URLs by the same rule', () => {
    const values = ['', ' ', 'https://api.example.com', 'https://api.example.com/', 'HTTPS://X.example', 'http://localhost:8080', 'https://x.example/a/b/', 'x.example', 'ftp://x', 'https://u@x.example', 'https://x.example/?q', 'https://x.example#f', 'https://x.example/v1', 7, null]
    for (const v of values) {
      expect(configUrl(v), String(v)).toBe(runtimeUrl(v))
      expect(configUrl(v, { origin: true }), String(v)).toBe(runtimeUrl(v, { origin: true }))
    }
  })
})

describe('the apps read their addresses from the runtime configuration only', () => {
  it('no source of the console, ops or checkout reads a VITE_OWLETLY_*_URL but the runtime loader (WEB-2, WEB-8)', () => {
    // where the build value is the loader's fallback: src/app/runtime.ts (console, ops), src/main.tsx (checkout)
    const allowed = new Set(['apps/console/src/app/runtime.ts', 'apps/ops/src/app/runtime.ts', 'apps/checkout/src/main.tsx'])
    const offenders: string[] = []
    for (const app of SCRIPTED) {
      const src = join(ROOT, 'apps', app, 'src')
      for (const f of readdirSync(src, { recursive: true, encoding: 'utf8' })) {
        const rel = `apps/${app}/src/${f}`
        if (!/\.tsx?$/.test(f) || /\.test\.tsx?$|vite-env\.d\.ts$/.test(f) || allowed.has(rel)) continue
        if (/import\.meta\.env\.VITE_OWLETLY_(API|CONSOLE|SITE|CHECKOUT)_URL/.test(readFileSync(join(src, f), 'utf8'))) offenders.push(rel)
      }
    }
    expect(offenders).toEqual([])
  })
})

describe('moving the API origin in a policy', () => {
  it('takes the old origin out and puts the new one after self, unless the directive already allows it', () => {
    const meta = ['https://graph.facebook.com']
    expect(retargetSources(["'self'", ...meta], '', 'https://api.x')).toEqual(["'self'", 'https://api.x', ...meta])
    expect(retargetSources(["'self'", 'https://api.x', ...meta], 'https://api.x', 'https://api.y')).toEqual(["'self'", 'https://api.y', ...meta])
    expect(retargetSources(["'self'", 'https://api.x'], 'https://api.x', '')).toEqual(["'self'"])
    expect(retargetSources(["'self'", 'https:', 'blob:'], '', 'https://api.x')).toEqual(["'self'", 'https:', 'blob:']) // https: covers it
    expect(retargetSources(["'self'", 'http://10.0.0.5', 'https:'], 'http://10.0.0.5', 'http://10.0.0.6')).toEqual(["'self'", 'http://10.0.0.6', 'https:'])
    expect(retargetSources(["'self'", 'https://api.x'], 'https://api.x', 'https://api.x')).toEqual(["'self'", 'https://api.x'])
  })

  it.each(WEB_APPS)('%s: configuring a build for B equals building for B — meta policy, _headers and every host config', (app) => {
    for (const a of ORIGINS) {
      for (const b of ORIGINS) {
        const label = `${app}: ${a || "''"} → ${b || "''"}`
        expect(retargetPolicyText(cspString(metaDirectives(app, { apiOrigin: a })), a, b), label).toBe(cspString(metaDirectives(app, { apiOrigin: b })))
        const fa = emitted(app, { VITE_OWLETLY_API_URL: a })
        const fb = emitted(app, { VITE_OWLETLY_API_URL: b })
        expect(retargetPolicyText(fa._headers!, a, b), label).toBe(fb._headers)
        const ta = hostTarget(app, { apiOrigin: a })
        const tb = hostTarget(app, { apiOrigin: b })
        const ra: Record<string, string> = { ...renderAll(ta), 'site.caddy': renderCaddySite(ta) }
        const rb: Record<string, string> = { ...renderAll(tb), 'site.caddy': renderCaddySite(tb) }
        for (const file of Object.keys(ra)) expect(retargetPolicyText(ra[file]!, a, b), `${label} ${file}`).toBe(rb[file])
        // the meta tags as Vite writes them into index.html, entities and all: the policy and the page's API
        const tag = (o: string) => `<meta http-equiv="Content-Security-Policy" content="${cspString(metaDirectives(app, { apiOrigin: o })).replace(/'/g, '&#39;')}">\n    <meta name="owletly-api-origin" content="${o}">`
        expect(retargetIndexHtml(`<head>\n    ${tag(a)}\n`, a, b), label).toBe(`<head>\n    ${tag(b)}\n`)
      }
    }
  })

  it('a service worker precache entry follows the new index.html; an entry it cannot read stops the script', () => {
    const sw = 'e([{url:"assets/a.js",revision:null},{url:"index.html",revision:"0123456789abcdef0123456789abcdef"},{url:"x.css",revision:"aa"}])'
    const out = updatePrecache(sw, 'index.html', 'new')
    expect(out).toBe(sw.replace('0123456789abcdef0123456789abcdef', '22af645d1859cb5ca6da0c484f1f37ea'))
    expect(updatePrecache('{"revision":"ab","url":"index.html"}', 'index.html', 'new')).toBe('{"revision":"22af645d1859cb5ca6da0c484f1f37ea","url":"index.html"}')
    expect(updatePrecache('nothing here', 'index.html', 'new')).toBe('nothing here')
    expect(() => updatePrecache('{url:"index.html",revision:null}', 'index.html', 'new')).toThrow(/cannot update/)
  })
})

describe('configure.mjs on a dist directory', () => {
  const work = mkdtempSync(join(tmpdir(), 'owletly-configure-'))
  afterAll(() => rmSync(work, { recursive: true, force: true }))

  /** A dist as the plugin writes it for `app` against `origin`, plus a host-config directory. */
  function fakeDist(name: string, app: WebApp, origin: string) {
    const dir = join(work, name)
    mkdirSync(join(dir, 'hosts', app), { recursive: true })
    const f = emitted(app, { VITE_OWLETLY_API_URL: origin })
    for (const [file, text] of Object.entries(f)) writeFileSync(join(dir, file), text)
    writeFileSync(join(dir, 'index.html'), `<!doctype html><html><head><meta http-equiv="Content-Security-Policy" content="${cspString(metaDirectives(app, { apiOrigin: origin })).replace(/'/g, '&#39;')}"><meta name="owletly-api-origin" content="${origin}"></head></html>\n`)
    const t = hostTarget(app, { apiOrigin: origin })
    for (const [file, text] of Object.entries({ ...renderAll(t), 'site.caddy': renderCaddySite(t) })) writeFileSync(join(dir, 'hosts', app, file), text)
    return dir
  }

  it('rewrites the runtime file, the policy and the host configs; keeps the keys not given; is idempotent; --check reports', () => {
    const dir = fakeDist('console', 'console', 'https://api.owletly.com')
    const before = readFileSync(join(dir, CONFIG_FILE), 'utf8')
    const r = configure(dir, { apiUrl: 'https://api.example.com/', siteUrl: 'https://example.com' }, { hosts: join(dir, 'hosts') })
    expect(r.config).toEqual({ apiUrl: 'https://api.example.com', consoleUrl: '', siteUrl: 'https://example.com', checkoutUrl: '' })
    expect(r.changed.map((f) => f.slice(dir.length + 1)).sort()).toEqual(['_headers', 'hosts/console/Caddyfile', 'hosts/console/_headers', 'hosts/console/envoy.yaml', 'hosts/console/nginx.conf', 'hosts/console/site.caddy', 'index.html', CONFIG_FILE])
    expect(readFileSync(join(dir, CONFIG_FILE), 'utf8')).not.toBe(before)
    const html = readFileSync(join(dir, 'index.html'), 'utf8')
    expect(html).toContain('connect-src &#39;self&#39; https://api.example.com https://www.facebook.com')
    expect(html).not.toContain('api.owletly.com')
    expect(html).toContain('<meta name="owletly-api-origin" content="https://api.example.com">')
    // again: nothing changes; a key not given keeps its value
    expect(configure(dir, {}, { hosts: join(dir, 'hosts') }).changed).toEqual([])
    expect(configure(dir, { consoleUrl: 'https://app.example.com' }, { check: true }).changed.map((f) => f.slice(dir.length + 1))).toEqual([CONFIG_FILE])
    expect(JSON.parse(readFileSync(join(dir, CONFIG_FILE), 'utf8')).consoleUrl).toBe('') // --check wrote nothing
    // back to same-origin ('' = the page's own origin)
    configure(dir, { apiUrl: '' })
    expect(readFileSync(join(dir, 'index.html'), 'utf8')).toContain('connect-src &#39;self&#39; https://www.facebook.com')
    expect(readFileSync(join(dir, 'index.html'), 'utf8')).toContain('<meta name="owletly-api-origin" content="">')
  })

  it("moves the policy from the page's own API, even when the file was edited by hand; no flag applies such an edit", () => {
    const dir = fakeDist('edited', 'console', 'https://api.owletly.com')
    const hosts = join(dir, 'hosts')
    // someone edited owletly-config.json by hand: the page (and its policies) still name api.owletly.com
    const file = JSON.parse(readFileSync(join(dir, CONFIG_FILE), 'utf8'))
    writeFileSync(join(dir, CONFIG_FILE), renderConfig({ ...file, apiUrl: 'https://api.hand.example' }))
    // --check names the mismatch: the page and its policies would change
    expect(configure(dir, {}, { hosts, check: true }).changed.map((f) => f.slice(dir.length + 1)).sort()).toEqual(['_headers', 'hosts/console/Caddyfile', 'hosts/console/_headers', 'hosts/console/envoy.yaml', 'hosts/console/nginx.conf', 'hosts/console/site.caddy', 'index.html'])
    // to B: the page's origin leaves every policy (the file's never was in one)
    configure(dir, { apiUrl: 'https://api.b.example' }, { hosts })
    for (const f of ['index.html', '_headers', 'hosts/console/nginx.conf', 'hosts/console/site.caddy']) {
      const text = readFileSync(join(dir, f), 'utf8')
      expect(text, f).not.toContain('api.owletly.com')
      expect(text, f).not.toContain('api.hand.example')
      expect(text, f).toContain('https://api.b.example')
    }
    // a hand edit applied with no flag: the page and its policies follow the file
    const again = fakeDist('edited2', 'console', 'https://api.owletly.com')
    writeFileSync(join(again, CONFIG_FILE), renderConfig({ ...file, apiUrl: 'https://api.hand.example' }))
    configure(again, {}, { hosts: join(again, 'hosts') })
    const html = readFileSync(join(again, 'index.html'), 'utf8')
    expect(html).toContain('<meta name="owletly-api-origin" content="https://api.hand.example">')
    expect(html).toContain('connect-src &#39;self&#39; https://api.hand.example https://www.facebook.com')
    expect(html).not.toContain('api.owletly.com')
    expect(configure(again, {}, { hosts: join(again, 'hosts'), check: true }).changed).toEqual([])
    expect(pageApiOf(html)).toBe('https://api.hand.example')
    expect(pageApiOf('<meta name="owletly-api-origin" content="">')).toBe('')
    expect(pageApiOf('<html></html>')).toBeUndefined()
  })

  it('refuses what is not a build of an app and values that are not URLs', () => {
    const empty = join(work, 'empty')
    mkdirSync(empty, { recursive: true })
    expect(() => configure(empty, { apiUrl: 'https://api.example.com' })).toThrow(/owletly-config\.json is missing/)
    const dir = fakeDist('ops', 'ops', '')
    expect(() => configure(dir, { apiUrl: 'https://api.example.com/v1' })).toThrow(/apiUrl must be .*no path/)
    expect(() => configure(dir, { siteUrl: 'example.com' })).toThrow(/siteUrl must be/)
    expect(() => configure(dir, {}, { hosts: join(dir, 'nope') })).toThrow(/no such directory/)
    // an index.html that does not name its API (a build from before the page meta) would fall back to its build's API
    const old = fakeDist('old', 'console', 'https://api.owletly.com')
    writeFileSync(join(old, 'index.html'), readFileSync(join(old, 'index.html'), 'utf8').replace(/<meta name="owletly-api-origin"[^>]*>/, ''))
    const oldFile = readFileSync(join(old, CONFIG_FILE), 'utf8')
    expect(() => configure(old, { apiUrl: 'https://api.example.com' })).toThrow(/no <meta name="owletly-api-origin">/)
    expect(readFileSync(join(old, CONFIG_FILE), 'utf8')).toBe(oldFile) // refused before anything was written
    writeFileSync(join(dir, CONFIG_FILE), '{')
    expect(() => configure(dir, {})).toThrow(/not JSON/)
  })

  it('the command line', () => {
    expect(parseArgs(['dist', '--api-url', 'https://a.example', '--site-url=https://s.example', '--hosts', 'h', '--check'])).toEqual({
      dist: 'dist',
      given: { apiUrl: 'https://a.example', siteUrl: 'https://s.example' },
      hosts: 'h',
      check: true,
    })
    expect(parseArgs(['dist', '--api-url', ''])).toMatchObject({ given: { apiUrl: '' } })
    expect(() => parseArgs([])).toThrow(/usage/)
    expect(() => parseArgs(['dist', '--api'])).toThrow(/unknown option/)
    expect(() => parseArgs(['dist', '--api-url'])).toThrow(/needs a value/)
    expect(() => parseArgs(['a', 'b'])).toThrow(/one <dist>/)
    const dir = fakeDist('cli', 'checkout', '')
    const run = (...args: string[]) => {
      try {
        return { code: 0, out: execFileSync(process.execPath, [join(ROOT, 'deploy/web/configure.mjs'), ...args], { encoding: 'utf8', stdio: 'pipe' }) }
      } catch (e) {
        const err = e as { status: number; stdout: string; stderr: string }
        return { code: err.status, out: err.stdout + err.stderr }
      }
    }
    expect(run(dir, '--api-url', 'http://10.0.0.5:8080', '--check')).toMatchObject({ code: 1 })
    expect(run(dir, '--api-url', 'http://10.0.0.5:8080')).toMatchObject({ code: 0 })
    expect(run(dir, '--api-url', 'http://10.0.0.5:8080', '--check')).toMatchObject({ code: 0 })
    expect(readFileSync(join(dir, '_headers'), 'utf8')).toContain("connect-src 'self' http://10.0.0.5:8080 https: blob: data:")
    expect(run(dir, '--api-url', 'nope').code).toBe(2)
    expect(run('--help').out).toContain('Points one finished build')
  })
})

/**
 * Real builds: `vite build` of each app against A and against B, then A configured for B must equal B where the API
 * origin lives: the runtime file and dist/_headers byte for byte, the meta policy tag and the page's API tag of
 * index.html exactly as Vite wrote them, and, for the console, the service worker's precache entry for index.html (the hash of the configured file,
 * so tills fetch it again). The bundles differ only by the build's fallback value (VITE_OWLETLY_API_URL, which the
 * page's API tag overrides), so the rest of index.html (the hashed entry's name) is compared with A's instead.
 */
describe('real builds: configured for B is built for B', () => {
  const work = mkdtempSync(join(tmpdir(), 'owletly-configure-build-'))
  afterAll(() => rmSync(work, { recursive: true, force: true }))
  const vite = join(ROOT, 'node_modules/vite/bin/vite.js')
  const build = (app: WebApp, out: string, env: Record<string, string>) => {
    const clean = Object.fromEntries(Object.entries(process.env).filter(([k]) => !k.startsWith('VITE_OWLETLY_') && !k.startsWith('OWLETLY_EDGE_') && !k.startsWith('VITEST') && k !== 'OWLETLY_WEB_META' && k !== 'NODE_ENV'))
    execFileSync(process.execPath, [vite, 'build', '--logLevel', 'error', '--outDir', out, '--emptyOutDir'], { cwd: join(ROOT, 'apps', app), env: { ...clean, ...env }, stdio: 'pipe' })
  }
  const metaTag = (html: string) => html.match(/<meta http-equiv="Content-Security-Policy" content="[^"]*">/)?.[0]
  const apiTag = (html: string) => html.match(/<meta name="owletly-api-origin" content="[^"]*">/)?.[0]
  const withoutTags = (html: string) => html.replace(metaTag(html)!, '').replace(apiTag(html)!, '')
  const md5 = (s: string) => createHash('md5').update(s).digest('hex')
  const cases: [WebApp, string, string][] = [
    ['console', 'https://api.owletly.com', 'https://api.staging.example'],
    ['ops', '', 'https://api.example.com'],
    ['checkout', 'http://10.0.0.5:8080', 'https://api.example.com'],
  ]
  it.each(cases)('%s: %s → %s', (app, a, b) => {
    const da = join(work, `${app}-a`)
    const db = join(work, `${app}-b`)
    const urls = { VITE_OWLETLY_SITE_URL: 'https://site.example', VITE_OWLETLY_CONSOLE_URL: 'https://app.example', VITE_OWLETLY_CHECKOUT_URL: 'https://pay.example' }
    build(app, da, { VITE_OWLETLY_API_URL: a, ...urls })
    build(app, db, { VITE_OWLETLY_API_URL: b, ...urls })
    const copy = join(work, `${app}-a-configured`)
    cpSync(da, copy, { recursive: true })
    configure(copy, { apiUrl: b })
    const read = (dir: string, file: string) => readFileSync(join(dir, file), 'utf8')
    for (const file of [CONFIG_FILE, '_headers']) expect(read(copy, file), `${app} ${file}`).toBe(read(db, file))
    expect(metaTag(read(copy, 'index.html'))).toBeTruthy()
    expect(metaTag(read(copy, 'index.html'))).toBe(metaTag(read(db, 'index.html')))
    if (a !== b) expect(metaTag(read(copy, 'index.html'))).not.toBe(metaTag(read(da, 'index.html')))
    // the page names the configured API (what the app prefers when the runtime file cannot be fetched)
    expect(apiTag(read(copy, 'index.html'))).toBe(`<meta name="owletly-api-origin" content="${b}">`)
    expect(apiTag(read(copy, 'index.html'))).toBe(apiTag(read(db, 'index.html')))
    expect(apiTag(read(da, 'index.html'))).toBe(`<meta name="owletly-api-origin" content="${a}">`)
    expect(withoutTags(read(copy, 'index.html'))).toBe(withoutTags(read(da, 'index.html')))
    // the SDK's re-read of the host's page (stale or configMismatch) and configure.mjs read the real tag alike
    for (const [dir, api] of [[da, a], [copy, b]] as const) {
      expect(pageApiOriginIn(read(dir, 'index.html'))).toBe(api)
      expect(pageApiOf(read(dir, 'index.html'))).toBe(api)
    }
    if (app === 'console') {
      const rev = (sw: string) => sw.match(/\{url:"index\.html",revision:"([0-9a-f]+)"\}/)?.[1]
      expect(rev(read(da, 'sw.js'))).toBe(md5(read(da, 'index.html')))
      expect(rev(read(copy, 'sw.js'))).toBe(md5(read(copy, 'index.html')))
      expect(read(copy, 'sw.js').replace(rev(read(copy, 'sw.js'))!, '')).toBe(read(da, 'sw.js').replace(rev(read(da, 'sw.js'))!, ''))
    } else expect(existsSync(join(copy, 'sw.js'))).toBe(false)
  }, 180_000)
})
