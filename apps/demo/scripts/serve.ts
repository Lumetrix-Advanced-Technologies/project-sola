/**
 * npm run demo:serve: serves apps/demo/dist on http://localhost:8765 the way Netlify does (kb/runbooks/demo.md §3), to
 * check a demo build before it is deployed: existing files first, then the `_redirects` rules in order (200 rewrites,
 * 301/302 redirects, 404 answers, `*` and `:splat`), and the `_headers` rules joined as Netlify joins them. Only the
 * parts of Netlify's syntax the demo's own files use. PORT=… picks another port.
 */
import { createReadStream, existsSync, readFileSync, statSync } from 'node:fs'
import { createServer } from 'node:http'
import { extname, join, normalize } from 'node:path'

const DIST = join(import.meta.dirname, '../dist')
const PORT = Number(process.env.PORT ?? 8765)

const TYPES: Record<string, string> = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.mjs': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.json': 'application/json',
  '.svg': 'image/svg+xml',
  '.png': 'image/png',
  '.ico': 'image/x-icon',
  '.webmanifest': 'application/manifest+json',
  '.woff': 'font/woff',
  '.woff2': 'font/woff2',
  '.txt': 'text/plain; charset=utf-8',
  '.glb': 'model/gltf-binary',
  '.wasm': 'application/wasm',
}

interface Redirect {
  from: string
  to: string
  status: number
}

/** A Netlify path pattern as a regular expression (`*` is the splat). */
function pattern(p: string): RegExp {
  const esc = p.replace(/[.+?^${}()|[\]\\]/g, '\\$&').replace(/\*/g, '(.*)')
  return new RegExp(`^${esc}$`)
}

function loadRedirects(): Redirect[] {
  const f = join(DIST, '_redirects')
  if (!existsSync(f)) return []
  return readFileSync(f, 'utf8')
    .split('\n')
    .map((l) => l.trim())
    .filter((l) => l && !l.startsWith('#'))
    .map((l) => {
      const [from, to, status] = l.split(/\s+/)
      return { from: from!, to: to!, status: Number(status ?? 301) }
    })
}

function loadHeaders(): { re: RegExp; headers: [string, string][] }[] {
  const f = join(DIST, '_headers')
  if (!existsSync(f)) return []
  const rules: { re: RegExp; headers: [string, string][] }[] = []
  let current: { re: RegExp; headers: [string, string][] } | null = null
  for (const line of readFileSync(f, 'utf8').split('\n')) {
    if (!line.trim() || line.trimStart().startsWith('#')) continue
    if (!line.startsWith(' ')) {
      current = { re: pattern(line.trim()), headers: [] }
      rules.push(current)
    } else if (current) {
      const i = line.indexOf(':')
      current.headers.push([line.slice(0, i).trim(), line.slice(i + 1).trim()])
    }
  }
  return rules
}

function fileFor(path: string): string | null {
  const p = normalize(join(DIST, decodeURIComponent(path)))
  if (!p.startsWith(DIST)) return null
  if (existsSync(p) && statSync(p).isFile()) return p
  const index = join(p, 'index.html')
  if (existsSync(index)) return index
  return null
}

const redirects = loadRedirects()
const headerRules = loadHeaders()

createServer((req, res) => {
  const url = new URL(req.url ?? '/', 'http://localhost')
  const path = url.pathname
  let status = 200
  // a directory without its slash is answered with its index.html as it is, no redirect: Netlify treats /app and /app/
  // as one path (a redirect rule between them never fires), and the apps must cope with that (src/runtime/parts.ts)
  let file = fileFor(path)
  if (!file) {
    for (const r of redirects) {
      const m = pattern(r.from).exec(path)
      if (!m) continue
      const to = r.to.replace(':splat', m[1] ?? '')
      if (r.status === 301 || r.status === 302) {
        res.writeHead(r.status, { Location: `${to}${url.search}` }).end()
        return
      }
      file = fileFor(to)
      status = r.status
      break
    }
  }
  if (!file) {
    file = join(DIST, '404.html')
    status = 404
  }
  const headers: Record<string, string> = { 'Content-Type': TYPES[extname(file)] ?? 'application/octet-stream' }
  // Netlify joins the values of every rule that matches the request path
  for (const r of headerRules) {
    if (!r.re.test(url.pathname)) continue
    for (const [n, v] of r.headers) headers[n] = headers[n] && n !== 'Content-Type' ? `${headers[n]}, ${v}` : v
  }
  res.writeHead(status, headers)
  createReadStream(file).pipe(res)
}).listen(PORT, () => console.log(`[demo:serve] http://localhost:${PORT} (apps/demo/dist, Netlify rules)`))
