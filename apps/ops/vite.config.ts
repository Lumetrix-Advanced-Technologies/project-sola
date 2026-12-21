import { defineConfig, type ProxyOptions } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import { owletlyHeaders } from '../../deploy/web/vite.js'

/** owletly-core in dev (contract §3). Override with OWLETLY_API_URL=http://host:port. */
const api = process.env.OWLETLY_API_URL ?? 'http://localhost:8080'
const proxy: Record<string, ProxyOptions> = Object.fromEntries(
  ['/v1', '/public', '/hooks', '/ops', '/mcp'].map((p) => [p, { target: api, changeOrigin: false }]),
)

/**
 * Security headers and the CSP (deploy/web/headers.ts, the one source of truth; kb/runbooks/web-hosting.md): sent by
 * the dev and preview servers, the CSP injected as a meta tag into production builds, dist/_headers written for
 * Netlify / Cloudflare Pages. Same-origin only (plus Google Fonts), never framed, COOP same-origin, not indexed.
 */
export default defineConfig({
  plugins: [react(), tailwindcss(), owletlyHeaders('ops')],
  server: { port: 5174, strictPort: true, proxy },
  preview: { port: 5174, strictPort: true, proxy },
  build: { target: 'es2022', chunkSizeWarningLimit: 700 },
})
