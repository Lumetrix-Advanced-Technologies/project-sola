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

/** Strict CSP for production builds only (dev needs Vite's inline HMR preamble). */
function csp(): Plugin {
  const policy = [
    "default-src 'self'",
    "script-src 'self'",
    "style-src 'self' 'unsafe-inline' https://fonts.googleapis.com",
    "font-src 'self' https://fonts.gstatic.com",
    "img-src 'self' data: blob:",
    `connect-src 'self'${apiOrigin ? ` ${apiOrigin}` : ''}`,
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
  server: { port: 5174, strictPort: true, proxy },
  preview: { port: 5174, strictPort: true, proxy },
  build: { target: 'es2022', chunkSizeWarningLimit: 700 },
})
