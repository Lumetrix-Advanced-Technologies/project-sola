/**
 * The Vite side of deploy/web/headers.ts, used by apps/{console,ops,checkout}/vite.config.ts:
 *
 *  - `vite` (dev): every response carries the app's headers; the CSP is the production one plus what HMR needs
 *    ('unsafe-inline' script for React Fast Refresh's preamble, ws: / wss: for the HMR socket). OWLETLY_DEV_CSP=off
 *    drops the dev CSP only (the other headers stay) when debugging something CSP-related by elimination;
 *  - `vite build`: the meta-tag CSP in index.html, and dist/_headers (Netlify / Cloudflare Pages) with the production
 *    set; with OWLETLY_EDGE_OUT=<dir> also <dir>/<app>/{_headers,nginx.conf,Caddyfile,envoy.yaml,site.caddy} for this
 *    build (OWLETLY_EDGE_DOMAIN overrides the production host name; site.caddy is the inside of the Caddy site, which
 *    the single-server edge imports, deploy/prod/caddy/Caddyfile);
 *  - OWLETLY_WEB_META=off (any stage): the console's policy without Meta's origins, for a deployment without live Meta
 *    (founders NEW-15: the alpha runs the simulator; kb/runbooks/deploy.md);
 *  - `vite preview`: the production set without HSTS (preview is plain http).
 *
 * The API origin is the build's VITE_OWLETLY_API_URL (shell or .env files, exactly what the client gets).
 *
 * Every build of the console, ops and checkout also names its API origin in index.html (`<meta name="owletly-api-origin">`)
 * and writes dist/owletly-config.json, the runtime configuration the app
 * reads when it starts (packages/sdk/src/runtime.ts): the build's API origin and VITE_OWLETLY_CONSOLE_URL,
 * VITE_OWLETLY_SITE_URL and VITE_OWLETLY_CHECKOUT_URL. `node deploy/web/configure.mjs <dist> --api-url …` rewrites it
 * on a host together with the policy above, so one build serves any API (hosting-topology.md WEB-2; web-hosting.md §3.3).
 */
import { mkdirSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import type { HtmlTagDescriptor, Plugin } from 'vite'
import { apiOriginOf, cspString, metaDirectives, securityHeaders, type Stage, type WebApp } from './headers.js'
import { hostTarget, renderAll, renderCaddySite, renderHeadersFile } from './hosts.js'
import { CONFIG_FILE, PAGE_API_META, configUrl, renderConfig, type ConfigKey } from './configure.mjs'

export const PLUGIN_NAME = 'owletly-headers'

/** OWLETLY_WEB_META=off|false|0 builds and serves the console's policy without live Meta connect's origins. */
export function metaFromEnv(env: Record<string, string | undefined> = process.env): boolean {
  const v = (env.OWLETLY_WEB_META ?? '').trim().toLowerCase()
  if (v === '' || v === 'on' || v === 'true' || v === '1') return true
  if (v === 'off' || v === 'false' || v === '0') return false
  throw new Error(`OWLETLY_WEB_META must be on or off, got ${JSON.stringify(env.OWLETLY_WEB_META)}`)
}

/** The build variables behind each runtime key but the API's (configure.mjs writes the same keys). */
export const URL_VARIABLES: Record<Exclude<ConfigKey, 'apiUrl'>, string> = {
  consoleUrl: 'VITE_OWLETLY_CONSOLE_URL',
  siteUrl: 'VITE_OWLETLY_SITE_URL',
  checkoutUrl: 'VITE_OWLETLY_CHECKOUT_URL',
}

/** dist/owletly-config.json of a build: its API origin and the three app URLs from the build's environment. */
export function runtimeConfigOf(apiOrigin: string, env: Record<string, string | undefined>): string {
  const values: Partial<Record<ConfigKey, string>> = { apiUrl: apiOrigin }
  for (const [key, name] of Object.entries(URL_VARIABLES) as [Exclude<ConfigKey, 'apiUrl'>, string][]) {
    const v = configUrl(env[name] ?? '')
    if (v === undefined) throw new Error(`${name} must be empty or an absolute http(s) URL with no query or fragment, got ${JSON.stringify(env[name])}`)
    values[key] = v
  }
  return renderConfig(values)
}

type Res = { setHeader(name: string, value: string): unknown }
type Use = { middlewares: { use(fn: (req: unknown, res: Res, next: () => void) => void): unknown } }

export function owletlyHeaders(app: WebApp): Plugin {
  let apiOrigin = ''
  let meta = true
  let runtime = ''
  const headersFor = (stage: Stage) => {
    const all = securityHeaders(app, { apiOrigin, meta, stage })
    return stage === 'dev' && process.env.OWLETLY_DEV_CSP === 'off' ? all.filter(([n]) => n !== 'Content-Security-Policy') : all
  }
  const send = (server: Use, stage: Stage) => {
    const headers = headersFor(stage)
    server.middlewares.use((_req, res, next) => {
      for (const [name, value] of headers) res.setHeader(name, value)
      next()
    })
  }
  return {
    name: PLUGIN_NAME,
    configResolved(config) {
      apiOrigin = apiOriginOf(config.env.VITE_OWLETLY_API_URL as string | undefined)
      meta = metaFromEnv()
      // the site has no script, so nothing would read it
      runtime = app === 'site' ? '' : runtimeConfigOf(apiOrigin, config.env as Record<string, string | undefined>)
    },
    configureServer(server) {
      send(server, 'dev')
    },
    configurePreviewServer(server) {
      send(server, 'preview')
    },
    // production builds only: dev has the header (Vite's inline HMR preamble could not run under the meta policy).
    // Next to the policy, the console, ops and checkout name the API that policy allows (<meta name="owletly-api-origin">):
    // the app prefers it over every other source and configure.mjs moves both (packages/sdk/src/runtime.ts).
    transformIndexHtml(_html, ctx) {
      if (ctx.server) return
      const tags: HtmlTagDescriptor[] = [{ tag: 'meta', attrs: { 'http-equiv': 'Content-Security-Policy', content: cspString(metaDirectives(app, { apiOrigin, meta })) }, injectTo: 'head-prepend' }]
      if (app !== 'site') tags.push({ tag: 'meta', attrs: { name: PAGE_API_META, content: apiOrigin }, injectTo: 'head-prepend' })
      return tags
    },
    generateBundle() {
      this.emitFile({ type: 'asset', fileName: '_headers', source: renderHeadersFile({ app, headers: securityHeaders(app, { apiOrigin, meta, stage: 'production' }) }) })
      if (runtime) this.emitFile({ type: 'asset', fileName: CONFIG_FILE, source: runtime })
      const out = process.env.OWLETLY_EDGE_OUT
      if (out) {
        const dir = join(resolve(out), app)
        mkdirSync(dir, { recursive: true })
        const target = hostTarget(app, { apiOrigin, meta, domain: process.env.OWLETLY_EDGE_DOMAIN })
        for (const [file, text] of Object.entries({ ...renderAll(target), 'site.caddy': renderCaddySite(target) })) writeFileSync(join(dir, file), text)
        this.info(`host configs for this build written to ${dir}`)
      }
    },
  }
}
