/**
 * Pre-renders owletly.com (src/render.ts) as static pages:
 *
 *  - `vite build`: src/entry.ts brings site.css and its fonts through Vite (content-hashed under /assets/); the entry's
 *    JS chunk is then dropped (the pages carry no script, and the policy forbids one) and every page is emitted as an
 *    HTML file linking the hashed CSS: index.html, legal/index.html, legal/<page>/index.html and 404.html;
 *  - `vite` (dev): the same pages rendered per request (an edit to a legal draft shows on reload), the CSS straight
 *    from src/site.css; any other path answers the 404 page with status 404, as the production host does.
 *
 * The legal pages come from kb/legal/drafts (OWLETLY_LEGAL_DIR overrides it). The host name for canonical links and
 * the console link is OWLETLY_EDGE_DOMAIN (the one deploy/web reads for the host configs), owletly.com by default.
 */
import { resolve } from 'node:path'
import type { Plugin } from 'vite'
import { pageFor, renderSite, type SiteOptions } from '../src/render.js'

export const SITE_PLUGIN = 'owletly-site'

export function siteOptions(root: string, env: Record<string, string | undefined> = process.env): Omit<SiteOptions, 'stylesheets'> {
  return {
    legalDir: env.OWLETLY_LEGAL_DIR ? resolve(env.OWLETLY_LEGAL_DIR) : resolve(root, '../../kb/legal/drafts'),
    domain: env.OWLETLY_EDGE_DOMAIN || 'owletly.com',
  }
}

export function owletlySite(): Plugin {
  let opts: Omit<SiteOptions, 'stylesheets'> = siteOptions(process.cwd())
  return {
    name: SITE_PLUGIN,
    enforce: 'post',
    configResolved(config) {
      opts = siteOptions(config.root)
    },
    configureServer(server) {
      server.middlewares.use((req, res, next) => {
        const url = req.url ?? '/'
        if ((req.method !== 'GET' && req.method !== 'HEAD') || /^\/(@|src\/|node_modules\/|favicon|apple-touch)/.test(url)) return next()
        const site = renderSite({ ...opts, stylesheets: ['/src/site.css'] })
        const page = pageFor(site, url)
        // a path with an extension that is not a page is a file for Vite (public/ and the fonts)
        if (!page && /\.[a-z0-9]+(?:[?#].*)?$/i.test(url) && !url.endsWith('.html')) return next()
        res.statusCode = page ? 200 : 404
        res.setHeader('Content-Type', 'text/html; charset=utf-8')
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
      const site = renderSite({ ...opts, stylesheets: [...css].map((f) => `/${f}`) })
      for (const [fileName, source] of site) this.emitFile({ type: 'asset', fileName, source })
    },
  }
}
