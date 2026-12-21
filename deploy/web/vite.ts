/**
 * The Vite side of deploy/web/headers.ts, used by apps/{console,ops,checkout}/vite.config.ts:
 *
 *  - `vite` (dev): every response carries the app's headers; the CSP is the production one plus what HMR needs
 *    ('unsafe-inline' script for React Fast Refresh's preamble, ws: / wss: for the HMR socket). OWLETLY_DEV_CSP=off
 *    drops the dev CSP only (the other headers stay) when debugging something CSP-related by elimination;
 *  - `vite build`: the meta-tag CSP in index.html, and dist/_headers (Netlify / Cloudflare Pages) with the production
 *    set; with OWLETLY_EDGE_OUT=<dir> also <dir>/<app>/{_headers,nginx.conf,Caddyfile,envoy.yaml} for this build
 *    (OWLETLY_EDGE_DOMAIN overrides the production host name);
 *  - `vite preview`: the production set without HSTS (preview is plain http).
 *
 * The API origin is the build's VITE_OWLETLY_API_URL (shell or .env files, exactly what the client gets).
 */
import { mkdirSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import type { Plugin } from 'vite'
import { apiOriginOf, cspString, metaDirectives, securityHeaders, type Stage, type WebApp } from './headers.js'
import { hostTarget, renderAll, renderHeadersFile } from './hosts.js'

export const PLUGIN_NAME = 'owletly-headers'

type Res = { setHeader(name: string, value: string): unknown }
type Use = { middlewares: { use(fn: (req: unknown, res: Res, next: () => void) => void): unknown } }

export function owletlyHeaders(app: WebApp): Plugin {
  let apiOrigin = ''
  const headersFor = (stage: Stage) => {
    const all = securityHeaders(app, { apiOrigin, stage })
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
    },
    configureServer(server) {
      send(server, 'dev')
    },
    configurePreviewServer(server) {
      send(server, 'preview')
    },
    // production builds only: dev has the header (Vite's inline HMR preamble could not run under the meta policy)
    transformIndexHtml(_html, ctx) {
      if (ctx.server) return
      return [{ tag: 'meta', attrs: { 'http-equiv': 'Content-Security-Policy', content: cspString(metaDirectives(app, { apiOrigin })) }, injectTo: 'head-prepend' }]
    },
    generateBundle() {
      this.emitFile({ type: 'asset', fileName: '_headers', source: renderHeadersFile({ app, headers: securityHeaders(app, { apiOrigin, stage: 'production' }) }) })
      const out = process.env.OWLETLY_EDGE_OUT
      if (out) {
        const dir = join(resolve(out), app)
        mkdirSync(dir, { recursive: true })
        for (const [file, text] of Object.entries(renderAll(hostTarget(app, { apiOrigin, domain: process.env.OWLETLY_EDGE_DOMAIN })))) writeFileSync(join(dir, file), text)
        this.info(`host configs for this build written to ${dir}`)
      }
    },
  }
}
