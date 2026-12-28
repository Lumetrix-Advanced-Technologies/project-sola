// @vitest-environment node
/**
 * deploy/web for the single-server edge (deploy/prod/caddy/Caddyfile, kb/runbooks/deploy.md §3): the Caddy site body
 * each build writes as site.caddy, and OWLETLY_WEB_META=off for a deployment without live Meta (founders NEW-15).
 * Runs with the ops workspace's tests, like headers.test.ts. deploy/web/hosts/<app>/site.caddy are file snapshots of the
 * production body (the Caddyfile validation in deploy/prod/tests/run.sh imports them).
 */
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { consolePolicy } from '../../apps/console/src/csp'
import { WEB_APPS, cspString, metaDirectives, securityHeaders, type WebApp } from './headers'
import { hostTarget, referenceTarget, renderCaddy, renderCaddySite } from './hosts'
import { metaFromEnv, owletlyHeaders } from './vite'

const header = (h: [string, string][], name: string) => h.find(([n]) => n.toLowerCase() === name.toLowerCase())?.[1]
const body = (text: string) => text.split('\n').filter((l) => !l.startsWith('#')).join('\n')

describe('the Caddy site body the single-server edge imports', () => {
  it.each(WEB_APPS)('%s: is exactly the inside of the reference Caddy site, so both send the same headers and caching', (app) => {
    const t = referenceTarget(app)
    const site = renderCaddy(t)
    const inner = site.slice(site.indexOf(`${t.domain} {\n`) + `${t.domain} {\n`.length, site.lastIndexOf('}'))
    // the same body; the reference Caddyfile of a same-origin app (ops) also forwards its API paths (hosts.ts
    // OPS_API_PROXY), which an importing site routes itself (deploy/prod/caddy/Caddyfile, deploy/web/stack/Caddyfile)
    const own = body(renderCaddySite(t))
    expect(body(inner).startsWith(own)).toBe(true)
    expect([...body(inner).slice(own.length).matchAll(/^\thandle (\S+) \{$/gm)].map((m) => m[1])).toEqual((t.proxy?.paths ?? []).map((path) => `${path}*`))
    // nothing in the body names a host: the importing site picks the address (and the gate, and the API routes)
    expect(renderCaddySite(t)).not.toContain(t.domain)
    for (const [name, value] of t.headers) expect(renderCaddySite(t)).toContain(`\t\t${name} "${value}"\n`)
  })

  it('refuses a header value it cannot quote, like the full site', () => {
    expect(() => renderCaddySite({ ...hostTarget('ops'), headers: [['X-Test', '{path}']] })).toThrow(/cannot be written safely/)
  })

  it.each(WEB_APPS)('%s: deploy/web/hosts/%s/site.caddy matches the generator (vitest -u after an intended change)', async (app) => {
    await expect(renderCaddySite(referenceTarget(app))).toMatchFileSnapshot(`./hosts/${app}/site.caddy`)
  })

  it('the production Caddyfile imports every app body, gates ops and monitoring and gates the console by OWLETLY_GATE_CONSOLE', () => {
    const caddyfile = readFileSync(fileURLToPath(new URL('../prod/caddy/Caddyfile', import.meta.url)), 'utf8')
    // a site block at the top level, or inside its app's optional snippet (OWLETLY_EDGE_<APP>, one tab deeper), read
    // back without that indentation
    const site = (host: string) => {
      const m = caddyfile.match(new RegExp(`^(\\t?)${host.replace('.', '\\.')}\\{\\$OWLETLY_DOMAIN\\} \\{\\n([\\s\\S]*?)^\\1\\}$`, 'm'))
      return m ? m[2]!.replace(new RegExp(`^${m[1]}`, 'gm'), '') : ''
    }
    // the owletly.com site (apps/site) joins once deploy/prod builds it and its apex block imports site.caddy
    const apps: Record<Exclude<WebApp, 'site'>, string> = { console: 'app.', ops: 'ops.', checkout: 'pay.' }
    for (const [app, host] of Object.entries(apps)) expect(site(host), host).toContain(`import /etc/caddy/apps/${app}/site.caddy`)
    for (const host of ['ops.', 'mon.']) expect(site(host), host).toMatch(/^\timport gate$/m)
    // app. sits behind the gate while OWLETLY_GATE_CONSOLE=on (the alpha, A-14) and opens with off (the public beta, E5);
    // the on snippet is the gate itself, the off snippet is empty, any other value fails `caddy adapt`
    expect(site('app.')).toMatch(/^\timport console_gate_\{\$OWLETLY_GATE_CONSOLE:on\}$/m)
    expect(site('app.')).not.toMatch(/^\timport gate$/m)
    expect(caddyfile).toMatch(/^\(console_gate_on\) \{\n\timport gate\n\}$/m)
    expect(caddyfile).toMatch(/^\(console_gate_off\) \{\n\}$/m)
    // the shopper pages and the API are never gated (A-14)
    for (const host of ['pay.', 'api.']) expect(site(host), host).not.toMatch(/import gate/)
    // the ops API is reached only through ops. (behind the gate), never on api.
    expect(site('api.')).toMatch(/@private path \/ops \/ops\/\* \/metrics \/readyz/)
    expect(site('ops.')).toMatch(/handle \/ops\/\* \{\n\t\timport core\n\t\}/)
  })

  it('each app’s site block is optional: OWLETLY_EDGE_<APP> on (the default) or off, the API and the gate’s hosts always (WEB-6, DEP-6)', () => {
    const caddyfile = readFileSync(fileURLToPath(new URL('../prod/caddy/Caddyfile', import.meta.url)), 'utf8')
    const hosts: Record<WebApp, string[]> = { site: ['', 'www.'], console: ['app.'], ops: ['ops.'], checkout: ['pay.'] }
    for (const app of WEB_APPS) {
      const on = caddyfile.match(new RegExp(`^\\(edge_${app}_on\\) \\{\\n([\\s\\S]*?)^\\}$`, 'm'))?.[1] ?? ''
      for (const h of hosts[app]) expect(on, `${app}: ${h}<domain> inside its snippet`).toMatch(new RegExp(`^\\t${h.replace('.', '\\.')}\\{\\$OWLETLY_DOMAIN\\} \\{$`, 'm'))
      expect(on).toContain(`import /etc/caddy/apps/${app}/site.caddy`)
      expect(caddyfile).toMatch(new RegExp(`^\\(edge_${app}_off\\) \\{\\n\\}$`, 'm'))
      expect(caddyfile).toMatch(new RegExp(`^import edge_${app}_\\{\\$OWLETLY_EDGE_${app.toUpperCase()}:on\\}$`, 'm'))
      // the app's body is read only inside its snippet: an image without the app adapts with it off
      expect(caddyfile.split(`import /etc/caddy/apps/${app}/site.caddy`)).toHaveLength(2)
    }
    for (const h of ['api.', 'auth.', 'mon.', 'status.']) expect(caddyfile, h).toMatch(new RegExp(`^${h.replace('.', '\\.')}\\{\\$OWLETLY_DOMAIN\\} \\{$`, 'm'))
  })
})

describe('OWLETLY_WEB_META=off: the console without live Meta connect', () => {
  it('reads on / off from the environment and refuses anything else', () => {
    expect(metaFromEnv({})).toBe(true)
    expect(metaFromEnv({ OWLETLY_WEB_META: 'on' })).toBe(true)
    expect(metaFromEnv({ OWLETLY_WEB_META: 'off' })).toBe(false)
    expect(metaFromEnv({ OWLETLY_WEB_META: ' FALSE ' })).toBe(false)
    expect(() => metaFromEnv({ OWLETLY_WEB_META: 'maybe' })).toThrow(/on or off/)
  })

  it('leaves every Meta origin out of the console policy, meta tag and header alike', () => {
    const off = cspString(metaDirectives('console', { apiOrigin: 'https://api.owletly.com', meta: false }))
    expect(off).toBe(consolePolicy({ apiOrigin: 'https://api.owletly.com', meta: false }))
    expect(off).not.toMatch(/facebook/)
    expect(off).toContain('connect-src \'self\' https://api.owletly.com;')
    const csp = header(securityHeaders('console', { apiOrigin: 'https://api.owletly.com', meta: false }), 'Content-Security-Policy')!
    expect(csp).toBe(`${off}; frame-ancestors 'none'`)
    expect(renderCaddySite(hostTarget('console', { apiOrigin: 'https://api.owletly.com', meta: false }))).not.toMatch(/facebook/)
    // the default stays live Meta connect (the reference configs and the dev server do not change)
    expect(cspString(metaDirectives('console', { apiOrigin: 'https://api.owletly.com' }))).toMatch(/connect\.facebook\.net/)
  })

  it('ops, checkout and the site are unaffected', () => {
    for (const app of ['ops', 'checkout', 'site'] as const) {
      expect(securityHeaders(app, { meta: false })).toEqual(securityHeaders(app))
    }
  })

  it('the build injects the Meta-less policy when OWLETLY_WEB_META=off', () => {
    const before = process.env.OWLETLY_WEB_META
    process.env.OWLETLY_WEB_META = 'off'
    try {
      const p = owletlyHeaders('console')
      const hook = <T>(h: unknown) => (typeof h === 'function' ? h : (h as { handler: T }).handler) as (...a: unknown[]) => unknown
      hook(p.configResolved).call(null, { env: { VITE_OWLETLY_API_URL: 'https://api.owletly.com' } })
      const tags = hook(p.transformIndexHtml).call(null, '<html></html>', { path: '/index.html', filename: '/x/index.html' }) as { attrs: Record<string, string> }[]
      const meta = tags.find((t) => t.attrs['http-equiv'] === 'Content-Security-Policy')!.attrs.content!
      expect(meta).toBe(consolePolicy({ apiOrigin: 'https://api.owletly.com', meta: false }))
    } finally {
      if (before === undefined) delete process.env.OWLETLY_WEB_META
      else process.env.OWLETLY_WEB_META = before
    }
  })
})
