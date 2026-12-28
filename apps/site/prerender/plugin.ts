/**
 * Pre-renders owletly.com (src/render.ts) as static pages:
 *
 *  - `vite build`: src/entry.ts brings site.css and its fonts through Vite (content-hashed under /assets/); the entry's
 *    JS chunk is then dropped (the pages carry no script, and the policy forbids one) and every page is emitted as an
 *    HTML file linking the hashed CSS: index.html, legal/index.html, legal/<page>/index.html, legal/security/index.html
 *    and 404.html, plus security.txt at /.well-known/security.txt and /security.txt (RFC 9116);
 *  - `vite` (dev): the same pages rendered per request (an edit to a legal draft shows on reload), the CSS straight
 *    from src/site.css; any other path answers the 404 page with status 404, as the production host does.
 *
 * The legal pages come from kb/legal/drafts (OWLETLY_LEGAL_DIR overrides it). The host name for canonical links is
 * OWLETLY_EDGE_DOMAIN (the one deploy/web reads for the host configs), owletly.com by default; the Tester sign-in link
 * is VITE_OWLETLY_CONSOLE_URL (the console's runtime key, hosting-topology.md WEB-8), https://app.<domain> by default.
 * The pricing page's catalogue is owletly-core's public catalogue, read once per build from OWLETLY_PRICING_API when
 * set (a local preview; a failure stops the build), otherwise the committed snapshot (src/pricing/catalog.ts), which is
 * what the release builds and what ops → Pricing compares with; its generated stylesheet is emitted next to the pages
 * (assets/pricing-<hash>.css).
 */
import { resolve } from 'node:path'
import type { Plugin } from 'vite'
import { configUrl } from '../../../deploy/web/configure.mjs'
import { loadPricing, readSnapshot, type PricingData } from '../src/pricing/catalog.js'
import { pageFor, renderSite, type SiteOptions } from '../src/render.js'

const SITE_PLUGIN = 'owletly-site'

export function siteOptions(root: string, env: Record<string, string | undefined> = process.env): Omit<SiteOptions, 'stylesheets'> {
  const opts: Omit<SiteOptions, 'stylesheets'> = {
    legalDir: env.OWLETLY_LEGAL_DIR ? resolve(env.OWLETLY_LEGAL_DIR) : resolve(root, '../../kb/legal/drafts'),
    domain: env.OWLETLY_EDGE_DOMAIN || 'owletly.com',
  }
  // the console's address is configuration, like the apps' runtime keys (hosting-topology.md WEB-8)
  const consoleUrl = configUrl(env.VITE_OWLETLY_CONSOLE_URL ?? '')
  if (consoleUrl === undefined) throw new Error(`VITE_OWLETLY_CONSOLE_URL must be empty or an absolute http(s) URL, got ${JSON.stringify(env.VITE_OWLETLY_CONSOLE_URL)}`)
  if (consoleUrl) opts.consoleUrl = consoleUrl
  return opts
}

/** Content type of a dev-server response by the file's extension (the pages, the generated stylesheet, security.txt). */
export function contentTypeOf(path: string): string {
  if (path.endsWith('.css')) return 'text/css; charset=utf-8'
  if (path.endsWith('.txt')) return 'text/plain; charset=utf-8'
  return 'text/html; charset=utf-8'
}

export function owletlySite(): Plugin {
  let opts: Omit<SiteOptions, 'stylesheets'> = siteOptions(process.cwd())
  let pricing: PricingData | undefined
  return {
    name: SITE_PLUGIN,
    enforce: 'post',
    configResolved(config) {
      opts = siteOptions(config.root, { ...process.env, ...config.env })
    },
    async buildStart() {
      pricing = await loadPricing()
    },
    configureServer(server) {
      server.middlewares.use((req, res, next) => {
        const url = req.url ?? '/'
        if ((req.method !== 'GET' && req.method !== 'HEAD') || /^\/(@|src\/|node_modules\/|favicon|apple-touch)/.test(url)) return next()
        // dev: the API when OWLETLY_PRICING_API is set (read once at start), else the snapshot as it is now
        const site = renderSite({ ...opts, stylesheets: ['/src/site.css'], pricing: pricing ?? readSnapshot() })
        const page = pageFor(site, url)
        // a path with an extension that is not a page is a file for Vite (public/ and the fonts)
        if (!page && /\.[a-z0-9]+(?:[?#].*)?$/i.test(url) && !url.endsWith('.html')) return next()
        res.statusCode = page ? 200 : 404
        res.setHeader('Content-Type', contentTypeOf(page ?? '404.html'))
        res.setHeader('Cache-Control', 'no-cache')
        res.end(req.method === 'HEAD' ? undefined : site.get(page ?? '404.html'))
      })
    },
    generateBundle(_options, bundle) {
      const css = new Set<string>()
      for (const [name, out] of Object.entries(bundle)) {
        if (out.type !== 'chunk') continue
        for (const file of out.viteMetadata?.importedCss ?? []) css.add(file)
        delete bundle[name]
      }
      if (css.size === 0) this.error('owletly-site: the build produced no stylesheet (src/entry.ts must import site.css)')
      const site = renderSite({ ...opts, stylesheets: [...css].map((f) => `/${f}`), pricing })
      for (const [fileName, source] of site) this.emitFile({ type: 'asset', fileName, source })
    },
  }
}
