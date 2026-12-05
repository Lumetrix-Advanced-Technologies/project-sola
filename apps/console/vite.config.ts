import { defineConfig, type ProxyOptions } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'
import { owletlyHeaders } from '../../deploy/web/vite.js'

/** owletly-core in dev (contract §3). Override with OWLETLY_API_URL=http://host:port. */
const api = process.env.OWLETLY_API_URL ?? 'http://localhost:8080'
// /mcp: the MCP server (open-platform.md §4), so the Developer page's curl check works against the dev server.
const proxy: Record<string, ProxyOptions> = Object.fromEntries(
  ['/v1', '/public', '/hooks', '/mcp'].map((p) => [p, { target: api, changeOrigin: false }]),
)

/**
 * Security headers (deploy/web/headers.ts, the one source of truth; kb/runbooks/web-hosting.md): sent by the dev and
 * preview servers, the CSP injected as a meta tag into production builds, dist/_headers written for Netlify /
 * Cloudflare Pages. The console's CSP itself lives in src/csp.ts (the Facebook JS SDK origins live Meta connect needs,
 * meta.md §4-§5); the host adds frame-ancestors 'none' and COOP same-origin-allow-popups (Meta's login popup).
 */
export default defineConfig({
  plugins: [react(), tailwindcss(), owletlyHeaders('console')],
  server: { port: 5173, strictPort: true, proxy },
  preview: { port: 5173, strictPort: true, proxy },
  build: { target: 'es2022', chunkSizeWarningLimit: 700 },
})
