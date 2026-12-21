import { defineConfig } from 'vite'
import { owletlyHeaders } from '../../deploy/web/vite.js'
import { owletlySite } from './prerender/plugin.js'

/**
 * owletly.com (founders NEW-2: the site on the apex): pre-rendered pages, no client script (prerender/plugin.ts). Security
 * headers come from deploy/web/headers.ts, the one source of truth (app `site`; kb/runbooks/web-hosting.md): sent by the
 * dev and preview servers, dist/_headers for Netlify / Cloudflare Pages, and with OWLETLY_EDGE_OUT the host configs,
 * including the Caddy site body the single-server edge imports. Pages are static, so unknown paths are a 404.
 */
export default defineConfig({
  appType: 'mpa',
  plugins: [owletlyHeaders('site'), owletlySite()],
  server: { port: 5176, strictPort: true },
  preview: { port: 5176, strictPort: true },
  build: {
    target: 'es2022',
    // the entry only carries the stylesheet; the plugin emits the pages
    rolldownOptions: { input: 'src/entry.ts' },
  },
})
