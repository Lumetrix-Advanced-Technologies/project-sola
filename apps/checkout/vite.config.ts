import { defineConfig, type ProxyOptions } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import { owletlyHeaders } from '../../deploy/web/vite.js'

/** owletly-core in dev (contract §3). Override with OWLETLY_API_URL=http://host:port. */
const api = process.env.OWLETLY_API_URL ?? 'http://localhost:8080'
const proxy: Record<string, ProxyOptions> = Object.fromEntries(
  ['/v1', '/public', '/hooks', '/ops'].map((p) => [p, { target: api, changeOrigin: false }]),
)

/**
 * Security headers and the CSP (deploy/web/headers.ts, the one source of truth; kb/runbooks/web-hosting.md): sent by
 * the dev and preview servers, the CSP injected as a meta tag into production builds, dist/_headers written for
 * Netlify / Cloudflare Pages. The shopper pages are never framed (frame-ancestors 'none'), send no referrer (the link
 * token is in the path) and load merchant images and 3D assets over https (try.md §10).
 */
export default defineConfig({
  plugins: [react(), tailwindcss(), owletlyHeaders('checkout')],
  server: { port: 5175, strictPort: true, proxy },
  preview: { port: 5175, strictPort: true, proxy },
  build: {
    target: 'es2022',
    // Every browser the shopper pages support has native modulepreload; the polyfill only costs bytes.
    modulePreload: { polyfill: false },
    // The try route's model-viewer + three.js chunk is ~1 MB by nature and lazy; the checkout entry stays small.
    chunkSizeWarningLimit: 1200,
    rolldownOptions: {
      output: {
        codeSplitting: {
          // One cacheable framework chunk (React, TanStack Query, the lucide runtime) instead of several slivers
          // that each pay their own compression overhead on the checkout's critical path.
          groups: [
            {
              name: 'vendor',
              test: /[\\/]node_modules[\\/](?:react|react-dom|scheduler|@tanstack[\\/](?:query-core|react-query)|lucide-react[\\/]dist[\\/]esm[\\/](?:shared|context\.mjs|Icon\.mjs|createLucideIcon\.mjs))[\\/]?|[\\/]packages[\\/]sdk[\\/]src[\\/]problem\.ts$/,
              priority: 10,
            },
          ],
        },
      },
    },
  },
})
