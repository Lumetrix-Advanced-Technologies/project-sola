#!/usr/bin/env node
/**
 * Points one finished build of the console, ops or checkout at an API and at its sibling apps, on the host, without
 * rebuilding (kb/architecture/hosting-topology.md WEB-2; kb/runbooks/web-hosting.md §3.3):
 *
 *   node deploy/web/configure.mjs <dist> [--api-url URL] [--console-url URL] [--site-url URL] [--checkout-url URL]
 *                                        [--hosts DIR] [--check]
 *
 *  - <dist>/owletly-config.json, the runtime configuration the app reads before it creates its API client
 *    (packages/sdk/src/runtime.ts): each flag given replaces its key, the others keep the value the file has (every
 *    build writes the file with the build's own values, deploy/web/vite.ts). An empty value ('') is allowed: '' for the
 *    API means the page's own origin (a reverse proxy).
 *  - The page's Content-Security-Policy: browsers enforce the `<meta http-equiv>` policy in index.html even when the
 *    host sends a looser header, so the API origin in `connect-src` must move with the file. The build's API origin
 *    (the page's, see below) is taken out of every `connect-src` and the new one put in right after 'self', unless the
 *    directive already allows it ('self' for '', https: for an https origin: the checkout). That is exactly the policy
 *    a build against the new origin writes (deploy/web/configure.test.ts builds both and compares them, for every app):
 *    index.html, dist/_headers, and with --hosts the host configs a build wrote with OWLETLY_EDGE_OUT
 *    (nginx.conf, Caddyfile, envoy.yaml, site.caddy, _headers in DIR and below).
 *  - index.html's `<meta name="owletly-api-origin">`: the API the page itself names, which the app prefers over every
 *    other source (packages/sdk/src/runtime.ts), so a configured build never falls back to the API it was built for
 *    when the runtime file cannot be fetched. It moves with the policy; an index.html without it (a build from before
 *    2026-12-28) is refused. The origin taken out of the policies is the one this tag names, so a file whose apiUrl was
 *    edited by hand never leaves the page's old API in a policy; and `configure.mjs <dist>` with no flag applies such
 *    an edit (the page, its policies and the host configs follow the file's apiUrl).
 *  - The console's service worker (dist/sw.js) precaches index.html under a content hash: the hash is updated, so tills
 *    pick up the new policy with the next service worker instead of keeping the old index.html.
 *
 * Idempotent: running it again with the same values changes nothing. --check writes nothing and exits 1 when a file
 * would change (a host's deploy step can assert that what it serves is configured). Plain Node (no dependencies, any
 * Node ≥ 18), so a static host's build step, an nginx or Caddy image or a CI job can run it.
 */
import { createHash } from 'node:crypto'
import { existsSync, readFileSync, readdirSync, statSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { pathToFileURL } from 'node:url'

export const CONFIG_FILE = 'owletly-config.json'
/** The `<meta name>` of index.html naming the page's API (packages/sdk/src/runtime.ts PAGE_API_META; configure.test.ts checks they agree). */
export const PAGE_API_META = 'owletly-api-origin'
export const CONFIG_KEYS = ['apiUrl', 'consoleUrl', 'siteUrl', 'checkoutUrl']
const FLAGS = { '--api-url': 'apiUrl', '--console-url': 'consoleUrl', '--site-url': 'siteUrl', '--checkout-url': 'checkoutUrl' }

/**
 * The same rule as packages/sdk/src/runtime.ts `runtimeUrl` (configure.test.ts checks they agree): '' or an absolute
 * http(s) URL with no query, fragment or user info, trailing slashes trimmed; the API URL is an origin.
 */
export function configUrl(value, { origin = false } = {}) {
  if (typeof value !== 'string') return undefined
  const v = value.trim()
  if (v === '') return ''
  let u
  try {
    u = new URL(v)
  } catch {
    return undefined
  }
  if ((u.protocol !== 'https:' && u.protocol !== 'http:') || !u.host || u.search || u.hash || u.username || u.password) return undefined
  if (/[?#]/.test(v)) return undefined
  const path = u.pathname.replace(/\/+$/, '')
  if (origin && path !== '') return undefined
  return `${u.origin}${path}`
}

/** The file as every build and this script write it: the four keys in order, two-space JSON, a final newline. */
export function renderConfig(values) {
  const out = {}
  for (const k of CONFIG_KEYS) out[k] = values[k] ?? ''
  return `${JSON.stringify(out, null, 2)}\n`
}

/** One directive's sources with the API origin moved from `from` to `to` (see the file comment). */
export function retargetSources(sources, from, to) {
  const out = from ? sources.filter((s) => s !== from) : [...sources]
  const covered = !to || out.includes(to) || (to.startsWith('https:') && out.includes('https:'))
  if (!covered) out.splice(out.indexOf("'self'") + 1, 0, to)
  return out
}

/** Every `connect-src` of a policy in plain text (a header line, a host config), retargeted. */
export function retargetPolicyText(text, from, to) {
  return text.replace(/connect-src((?:[ \t]+[^\s;"]+)+)/g, (_m, list) => `connect-src ${retargetSources(list.trim().split(/[ \t]+/), from, to).join(' ')}`)
}

const decode = (s) => s.replace(/&#39;/g, "'").replace(/&quot;/g, '"').replace(/&amp;/g, '&')
// what Vite writes into an attribute: ' as &#39;, " as &quot;, & as &amp;
const encode = (s) => s.replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/'/g, '&#39;')

const PAGE_API_TAG = new RegExp(`(<meta name="${PAGE_API_META}" content=")([^"]*)(")`, 'g')

/** Whether index.html names its API (the `<meta name="owletly-api-origin">` tag every build writes). */
export function namesPageApi(html) {
  return new RegExp(`<meta name="${PAGE_API_META}" content="`).test(html)
}

/** The API origin index.html names (its `<meta name="owletly-api-origin">`), or undefined when it names none or no valid one. */
export function pageApiOf(html) {
  const m = new RegExp(`<meta name="${PAGE_API_META}" content="([^"]*)"`).exec(html)
  return m ? configUrl(decode(m[1]), { origin: true }) : undefined
}

/**
 * index.html for the API `to`: the policy of its `<meta http-equiv="Content-Security-Policy">` tag retargeted (entities
 * kept as Vite writes them) and its `<meta name="owletly-api-origin">` set to `to`.
 */
export function retargetIndexHtml(html, from, to) {
  return html
    .replace(/(<meta http-equiv="Content-Security-Policy" content=")([^"]*)(")/g, (_m, a, policy, b) => `${a}${encode(retargetPolicyText(decode(policy), from, to))}${b}`)
    .replace(PAGE_API_TAG, (_m, a, _old, b) => `${a}${encode(to)}${b}`)
}

const md5 = (text) => createHash('md5').update(text).digest('hex')

/**
 * The service worker's precache entry for `file` with the hash of its new content (workbox writes
 * `{url:"index.html",revision:"<md5>"}`; either key order and either quote are understood). Throws when the worker
 * precaches the file under a form it cannot read, rather than leaving a stale entry.
 */
export function updatePrecache(sw, file, content) {
  const name = file.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  const patterns = [
    new RegExp(`(["']?url["']?\\s*:\\s*["']${name}["']\\s*,\\s*["']?revision["']?\\s*:\\s*["'])[0-9a-f]+(["'])`, 'g'),
    new RegExp(`(["']?revision["']?\\s*:\\s*["'])[0-9a-f]+(["']\\s*,\\s*["']?url["']?\\s*:\\s*["']${name}["'])`, 'g'),
  ]
  let found = false
  let out = sw
  for (const re of patterns) {
    out = out.replace(re, (_m, a, b) => {
      found = true
      return `${a}${md5(content)}${b}`
    })
  }
  if (!found && new RegExp(`["']${name}["']`).test(sw)) throw new Error(`configure: the service worker precaches ${file} in a form this script cannot update`)
  return out
}

function walk(dir) {
  return readdirSync(dir).flatMap((f) => {
    const p = join(dir, f)
    return statSync(p).isDirectory() ? walk(p) : [p]
  })
}

/**
 * Configures <dist> (and the host configs under `hosts`). Returns the files that changed (or would change, with
 * check). Throws on a missing owletly-config.json (not a build of the console, ops or checkout) or an invalid value.
 */
export function configure(dist, given = {}, { hosts, check = false } = {}) {
  const file = join(dist, CONFIG_FILE)
  if (!existsSync(file)) throw new Error(`configure: ${file} is missing: <dist> must be a build of the console, ops or checkout (npm run build -w @owletly/<app>)`)
  let current
  try {
    current = JSON.parse(readFileSync(file, 'utf8'))
  } catch (e) {
    throw new Error(`configure: ${file} is not JSON: ${e.message}`)
  }
  const next = {}
  for (const k of CONFIG_KEYS) {
    const raw = k in given && given[k] !== undefined ? given[k] : (current[k] ?? '')
    const v = configUrl(raw, { origin: k === 'apiUrl' })
    if (v === undefined) throw new Error(`configure: ${k} must be '' or an absolute http(s) URL${k === 'apiUrl' ? ' with no path (the API sits at the root of its own origin)' : ''} with no query or fragment, got ${JSON.stringify(raw)}`)
    next[k] = v
  }
  // the origin to take out of every policy: the one the page names (its policy's API, whatever the file says: a file
  // edited by hand names another), else the file's (a dist without index.html)
  const index = join(dist, 'index.html')
  const indexBefore = existsSync(index) ? readFileSync(index, 'utf8') : undefined
  if (indexBefore !== undefined && !namesPageApi(indexBefore)) throw new Error(`configure: ${index} has no <meta name="${PAGE_API_META}">: rebuild it with this release's deploy/web/vite.ts`)
  const from = (indexBefore !== undefined ? pageApiOf(indexBefore) : undefined) ?? configUrl(current.apiUrl ?? '', { origin: true }) ?? ''
  const to = next.apiUrl
  const changed = []
  const write = (path, before, after) => {
    if (before === after) return
    changed.push(path)
    if (!check) writeFileSync(path, after)
  }

  write(file, readFileSync(file, 'utf8'), renderConfig(next))
  let indexAfter
  if (indexBefore !== undefined) {
    indexAfter = retargetIndexHtml(indexBefore, from, to)
    write(index, indexBefore, indexAfter)
  }
  const headers = join(dist, '_headers')
  if (existsSync(headers)) {
    const before = readFileSync(headers, 'utf8')
    write(headers, before, retargetPolicyText(before, from, to))
  }
  const sw = join(dist, 'sw.js')
  if (existsSync(sw) && indexAfter !== undefined) {
    const before = readFileSync(sw, 'utf8')
    write(sw, before, updatePrecache(before, 'index.html', indexAfter))
  }
  if (hosts) {
    if (!existsSync(hosts)) throw new Error(`configure: no such directory: ${hosts}`)
    for (const path of walk(hosts)) {
      const before = readFileSync(path, 'utf8')
      write(path, before, retargetPolicyText(before, from, to))
    }
  }
  return { config: next, changed }
}

/** The command line: `configure.mjs <dist> [--api-url URL] … [--hosts DIR] [--check]`. */
export function parseArgs(argv) {
  const given = {}
  let dist
  let hosts
  let check = false
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i]
    const [flag, inline] = a.startsWith('--') && a.includes('=') ? [a.slice(0, a.indexOf('=')), a.slice(a.indexOf('=') + 1)] : [a, undefined]
    const value = () => {
      if (inline !== undefined) return inline
      if (i + 1 >= argv.length) throw new Error(`configure: ${flag} needs a value`)
      return argv[++i]
    }
    if (flag in FLAGS) given[FLAGS[flag]] = value()
    else if (flag === '--hosts') hosts = value()
    else if (flag === '--check') check = true
    else if (flag === '-h' || flag === '--help') return { help: true }
    else if (flag.startsWith('-')) throw new Error(`configure: unknown option ${flag}`)
    else if (dist === undefined) dist = flag
    else throw new Error(`configure: one <dist> only, got ${flag} too`)
  }
  if (!dist) throw new Error('configure: usage: configure.mjs <dist> [--api-url URL] [--console-url URL] [--site-url URL] [--checkout-url URL] [--hosts DIR] [--check]')
  return { dist, given, hosts, check }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  try {
    const args = parseArgs(process.argv.slice(2))
    if (args.help) {
      console.log(readFileSync(new URL(import.meta.url), 'utf8').split('*/')[0].replace(/^#!.*\n/, ''))
      process.exit(0)
    }
    const { config, changed } = configure(args.dist, args.given, { hosts: args.hosts, check: args.check })
    console.log(`configure: ${args.dist}: ${JSON.stringify(config)}`)
    for (const f of changed) console.log(`  ${args.check ? 'would change' : 'changed'} ${f}`)
    if (args.check && changed.length) process.exit(1)
  } catch (e) {
    console.error(e.message)
    process.exit(2)
  }
}
