import { defineConfig, type Plugin, type ProxyOptions } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import { VitePWA } from 'vite-plugin-pwa'
import { owletlyHeaders } from '../../deploy/web/vite.js'
import { isBuildAsset, keepInPrecache, navigationRules, posShellFiles, type ShellChunk } from './src/pos/precache.js'

/** owletly-core in dev (contract §3). Override with OWLETLY_API_URL=http://host:port. */
const api = process.env.OWLETLY_API_URL ?? 'http://localhost:8080'
// /mcp: the MCP server (open-platform.md §4), so the Developer page's curl check works against the dev server.
const proxy: Record<string, ProxyOptions> = Object.fromEntries(
  ['/v1', '/public', '/hooks', '/mcp'].map((p) => [p, { target: api, changeOrigin: false }]),
)

/**
 * The POS app's offline shell (track B4, kb/runbooks/pos.md): this plugin notes which scripts the /pos route tree
 * needs (src/pos/precache.ts) while the bundle is written, and the service worker below precaches those, index.html,
 * the styles and the icons. vite-plugin-pwa writes the worker after the bundle, so the set is complete by then.
 */
const shell = new Set<string>()
const posShell: Plugin = {
  name: 'owletly:pos-shell',
  apply: 'build',
  generateBundle(_opts, bundle) {
    shell.clear()
    for (const f of posShellFiles(bundle as unknown as Record<string, ShellChunk>)) shell.add(f)
  },
}

/**
 * Security headers (deploy/web/headers.ts, the one source of truth; kb/runbooks/web-hosting.md): sent by the dev and
 * preview servers, the CSP injected as a meta tag into production builds, dist/_headers written for Netlify /
 * Cloudflare Pages. The console's CSP itself lives in src/csp.ts (the Facebook JS SDK origins live Meta connect needs,
 * meta.md §4-§5); the host adds frame-ancestors 'none' and COOP same-origin-allow-popups (Meta's login popup).
 *
 * The service worker (vite-plugin-pwa, added for the POS app, B4) is registered by the POS app only
 * (src/pos/lib/sw.ts), never reloads a page in the middle of a sale and keeps public/site.webmanifest as the manifest.
 * It answers navigations under /pos only, with the precached index.html (the till starts offline, on the version its
 * precache holds); every other console page loads index.html from the network, so a deploy reaches it at once
 * (navigateFallbackAllowlist, and no directory index: "/" is never answered from the precache); under a base path
 * (`--base /app/`) both lists follow it (src/pos/precache.ts navigationRules). API calls are never
 * cached (no runtime route for them): the POS app keeps its own data in IndexedDB. kb/runbooks/web-hosting.md §6.
 */
export default defineConfig({
  plugins: [
    react(),
    tailwindcss(),
    owletlyHeaders('console'),
    posShell,
    VitePWA({
      injectRegister: false,
      // a build under a path (vite build --base /app/; hosting-topology.md WEB-7): the navigation rules follow the base
      integration: { configureOptions: (vite, o) => void (o.workbox = { ...o.workbox, ...navigationRules(vite.base) }) },
      registerType: 'prompt',
      manifest: false,
      workbox: {
        globPatterns: ['**/*.{js,css,html,svg,png,ico,webmanifest}'],
        manifestTransforms: [(entries) => ({ manifest: entries.filter((e) => keepInPrecache(e.url, shell)), warnings: [] })],
        navigateFallback: 'index.html',
        // replaced for the build's base below (the root: /pos and below; never an API path)
        ...navigationRules('/'),
        directoryIndex: null,
        runtimeCaching: [
          {
            // <base>assets/ under any base: the worker reads the base from its own URL (src/pos/precache.ts)
            urlPattern: isBuildAsset,
            handler: 'CacheFirst',
            options: { cacheName: 'owletly-assets', expiration: { maxEntries: 400 } },
          },
        ],
        cleanupOutdatedCaches: true,
        maximumFileSizeToCacheInBytes: 3 * 1024 * 1024,
      },
    }),
  ],
  server: { port: 5173, strictPort: true, proxy },
  preview: { port: 5173, strictPort: true, proxy },
  build: { target: 'es2022', chunkSizeWarningLimit: 700 },
})
