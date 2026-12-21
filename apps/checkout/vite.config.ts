import { defineConfig, type Plugin, type ProxyOptions } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'

/** owletly-core in dev (contract §3). Override with OWLETLY_API_URL=http://host:port. */
const api = process.env.OWLETLY_API_URL ?? 'http://localhost:8080'
const proxy: Record<string, ProxyOptions> = Object.fromEntries(
  ['/v1', '/public', '/hooks', '/ops'].map((p) => [p, { target: api, changeOrigin: false }]),
)

/** Cross-origin API (VITE_OWLETLY_API_URL at build time) must be allowed by connect-src. */
const apiOrigin = process.env.VITE_OWLETLY_API_URL ? new URL(process.env.VITE_OWLETLY_API_URL).origin : ''

/**
 * Strict CSP for production builds only (dev needs Vite's inline HMR preamble).
 * The try page loads merchant assets straight from their CDN (https only, see try.md §10): models and
 * decoders over connect-src (plus blob:/data: for embedded textures), posters and photos over img-src. model-viewer's Draco / KTX2 decoders
 * compile WebAssembly inside blob: workers, hence 'wasm-unsafe-eval' and worker-src blob: (no 'unsafe-eval').
 */
function csp(): Plugin {
  const policy = [
    "default-src 'self'",
    "script-src 'self' 'wasm-unsafe-eval'",
    "worker-src 'self' blob:",
    "style-src 'self' 'unsafe-inline' https://fonts.googleapis.com",
    "font-src 'self' https://fonts.gstatic.com",
    "img-src 'self' data: blob: https:",
    // blob: / data: — three.js reads a model's embedded textures back through fetch() (ImageBitmapLoader).
    `connect-src 'self' https: blob: data:${apiOrigin && !apiOrigin.startsWith('https:') ? ` ${apiOrigin}` : ''}`,
    "base-uri 'self'",
    "form-action 'self'",
    "object-src 'none'",
  ].join('; ')
  return {
    name: 'owletly-csp',
    apply: 'build',
    transformIndexHtml: () => [{ tag: 'meta', attrs: { 'http-equiv': 'Content-Security-Policy', content: policy }, injectTo: 'head-prepend' }],
  }
}

export default defineConfig({
  plugins: [react(), tailwindcss(), csp()],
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
