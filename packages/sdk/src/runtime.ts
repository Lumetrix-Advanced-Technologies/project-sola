/**
 * The web apps' runtime configuration (kb/architecture/hosting-topology.md WEB-2, WEB-8; kb/runbooks/web-hosting.md §3.3):
 * one build of the console, ops or checkout runs against any API and links to any site, console or checkout, because
 * those addresses are read when the page starts, not baked into the bundle.
 *
 *  - `/owletly-config.json` (next to the app's index.html, under its BASE_URL) holds `{apiUrl, consoleUrl, siteUrl,
 *    checkoutUrl}`. Every build writes it with the build's own values (deploy/web/vite.ts), and
 *    `node deploy/web/configure.mjs <dist> --api-url …` rewrites it on the host, together with the page's
 *    Content-Security-Policy, so the two always name the same API.
 *  - The app awaits `loadRuntimeConfig` before it creates its API client (src/app/runtime.ts in each app). The file is
 *    fetched same-origin, never from a cache (`no-store`), with a short timeout.
 *  - Fallbacks, per key: the file's value, else the build's (VITE_OWLETLY_API_URL, VITE_OWLETLY_CONSOLE_URL,
 *    VITE_OWLETLY_SITE_URL, VITE_OWLETLY_CHECKOUT_URL), else ''. When the file cannot be fetched at all (offline: a
 *    till starting without a network, kb/runbooks/pos.md; or a host too slow to answer in time), the last file this
 *    browser read is used, so an offline start never falls back to another API than the one the till synced with.
 *  - The API URL, before all of these: the one the page itself names, `<meta name="owletly-api-origin">` in index.html
 *    (`pageApiOrigin`). Every build writes it next to its `<meta http-equiv="Content-Security-Policy">`, and
 *    configure.mjs moves both together, so it is the one API the page's policy lets it call. A configured build
 *    therefore never falls back to the API it was built for (that origin is still in the bundle, but no longer in its
 *    policy), however the file fetch fails. So the file's apiUrl decides nothing on its own: it is changed with
 *    configure.mjs, which moves the page's tag and policy with it.
 *  - A file fetched now that names another API than the page: the page's API is kept (the one its policy allows), and
 *    the loader re-reads the host's index.html past any service worker (`pageUrl`, with a query no precache entry
 *    matches, `no-store`) to say why. The host's page names the file's API: this page is an older copy (a till's
 *    precached index.html from before the API moved), `stale`, and a reload fixes it. The host's page names another
 *    one: the host's file and page disagree (the file was edited by hand instead of with configure.mjs),
 *    `configMismatch`, which only the site's operator can fix. When the host's page cannot be read, a page a service
 *    worker served (`servedByWorker`) is taken as stale, any other as a mismatch.
 *
 * Every value is '' or an absolute http(s) URL with no query, fragment or user info, its trailing slashes trimmed; the
 * API URL is an origin (owletly-core sits at the root of its own origin, hosting-topology.md EDGE-13). An invalid value
 * is ignored (the fallback applies) and reported in `ignored`.
 */

/** The file's name, relative to the app's base path. */
export const RUNTIME_CONFIG_FILE = 'owletly-config.json'

/** The `<meta name>` in index.html that names the page's own API origin (deploy/web/vite.ts writes it, configure.mjs moves it). */
export const PAGE_API_META = 'owletly-api-origin'

/** The API origin this page names (its `<meta name="owletly-api-origin">`), or undefined when it names none (dev, tests). */
export function pageApiOrigin(doc: Pick<Document, 'querySelector'> | undefined = globalThis.document): string | undefined {
  const content = doc?.querySelector(`meta[name="${PAGE_API_META}"]`)?.getAttribute('content')
  return content ?? undefined
}

/** The API origin an index.html's text names (the same tag, as deploy/web/vite.ts writes it), or undefined. */
export function pageApiOriginIn(html: string): string | undefined {
  const content = new RegExp(`<meta name="${PAGE_API_META}" content="([^"]*)"`).exec(html)?.[1]
  if (content === undefined) return undefined
  return runtimeUrl(content.replace(/&#39;/g, "'").replace(/&quot;/g, '"').replace(/&amp;/g, '&'), { origin: true })
}

/** The query the host's index.html is re-read with: no service worker precache entry matches it. */
export const PAGE_CHECK_QUERY = 'owletly-page-check=1'

export interface RuntimeConfig {
  /** owletly-core's origin; '' = the page's own origin (a reverse proxy, or the dev server's proxy). */
  apiUrl: string
  /** The merchant console's URL (links from the site and the checkout); '' = unknown. */
  consoleUrl: string
  /** The public site's URL (the console's legal pages); '' = unknown. */
  siteUrl: string
  /** The shopper pages' URL (links the console shows for a relative path); '' = unknown. */
  checkoutUrl: string
}

export const RUNTIME_CONFIG_KEYS = ['apiUrl', 'consoleUrl', 'siteUrl', 'checkoutUrl'] as const satisfies readonly (keyof RuntimeConfig)[]

/** Where the values came from: the file, the last file this browser read (the file could not be fetched), the build. */
export type RuntimeConfigSource = 'file' | 'cached' | 'build'

export interface LoadedRuntimeConfig extends RuntimeConfig {
  source: RuntimeConfigSource
  /** Keys whose value was not a valid URL and was left out (the fallback applies). */
  ignored: string[]
  /**
   * The file fetched now names another API than the page does, and the host now serves a page naming the file's API:
   * this page is an older copy (a precached index.html from before the API moved). `apiUrl` is the page's; reloading
   * the newer version fixes it.
   */
  stale: boolean
  /**
   * The file fetched now names another API than the page does, and so does the host's own page: the host's file and
   * page disagree (the file edited by hand, not with configure.mjs). `apiUrl` is the page's; a reload does not help,
   * the site's operator must run configure.mjs.
   */
  configMismatch: boolean
}

/**
 * A runtime URL: '' stays '', an absolute http(s) URL with no query, fragment or user info comes back with its trailing
 * slashes trimmed; anything else is undefined. `origin: true` also refuses a path (the API URL).
 */
export function runtimeUrl(value: unknown, { origin = false }: { origin?: boolean } = {}): string | undefined {
  if (typeof value !== 'string') return undefined
  const v = value.trim()
  if (v === '') return ''
  let u: URL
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

/** The valid keys of a parsed file (or of a build's values), and the ones that were not valid. */
export function parseRuntimeConfig(raw: unknown): { values: Partial<RuntimeConfig>; ignored: string[] } {
  const values: Partial<RuntimeConfig> = {}
  const ignored: string[] = []
  if (raw === null || typeof raw !== 'object' || Array.isArray(raw)) return { values, ignored }
  const r = raw as Record<string, unknown>
  for (const key of RUNTIME_CONFIG_KEYS) {
    if (!(key in r) || r[key] === undefined) continue
    const v = runtimeUrl(r[key], { origin: key === 'apiUrl' })
    if (v === undefined) ignored.push(key)
    else values[key] = v
  }
  return { values, ignored }
}

type StorageLike = Pick<Storage, 'getItem' | 'setItem'>

export interface LoadRuntimeConfigOptions {
  /** The build's values (import.meta.env), used for every key the file does not set. */
  build: Partial<Record<keyof RuntimeConfig, string | undefined>>
  /** The file's URL (`${import.meta.env.BASE_URL}owletly-config.json`); undefined = do not fetch (dev, tests, the demo). */
  url?: string
  /** The API origin the page names (`pageApiOrigin()`): it wins over every other source; undefined = the page names none. */
  page?: string
  /**
   * This app's index.html on the host (`${import.meta.env.BASE_URL}index.html`), re-read only when the file names
   * another API than `page`, to tell an older page (`stale`) from a host whose file and page disagree (`configMismatch`).
   */
  pageUrl?: string
  /** This page came from a service worker (navigator.serviceWorker.controller): when pageUrl cannot be read, a mismatch is taken as stale. */
  servedByWorker?: boolean
  fetch?: typeof fetch
  /** Where the last file read is kept for an offline start (localStorage); null = nowhere. */
  storage?: StorageLike | null
  storageKey?: string
  /** Default 3000 ms: a host that does not answer never holds the page longer than that. */
  timeoutMs?: number
}

const localStore = (): StorageLike | null => {
  try {
    return globalThis.localStorage ?? null
  } catch {
    return null
  }
}

/** Reads the runtime configuration (see the file comment). Never throws. */
export async function loadRuntimeConfig(o: LoadRuntimeConfigOptions): Promise<LoadedRuntimeConfig> {
  const build = parseRuntimeConfig(o.build)
  const storage = o.storage === undefined ? localStore() : o.storage
  const key = o.storageKey ?? 'owletly.runtime-config'
  const page = o.page === undefined ? undefined : runtimeUrl(o.page, { origin: true })
  const result = (source: RuntimeConfigSource, file: Partial<RuntimeConfig>, ignored: string[]): LoadedRuntimeConfig => {
    const out = { source, ignored: [...build.ignored.map((k) => `build:${k}`), ...(o.page !== undefined && page === undefined ? ['page:apiUrl'] : []), ...ignored], stale: false, configMismatch: false } as LoadedRuntimeConfig
    for (const k of RUNTIME_CONFIG_KEYS) out[k] = file[k] ?? build.values[k] ?? ''
    if (page !== undefined) out.apiUrl = page
    return out
  }
  if (!o.url) return result('build', {}, [])

  const doFetch = o.fetch ?? globalThis.fetch?.bind(globalThis)
  /** A same-origin GET that never waits longer than the timeout, past the HTTP cache. */
  const get = async (url: string, accept: string): Promise<Response> => {
    if (!doFetch) throw new Error('no fetch')
    const ctl = typeof AbortController === 'undefined' ? undefined : new AbortController()
    const timer = ctl ? setTimeout(() => ctl.abort(), o.timeoutMs ?? 3000) : undefined
    try {
      return await doFetch(url, { cache: 'no-store', credentials: 'same-origin', headers: { Accept: accept }, signal: ctl?.signal })
    } finally {
      if (timer) clearTimeout(timer)
    }
  }
  /** Why a file fetched now names another API than this page (see the file comment). */
  const mismatch = async (fileApi: string): Promise<'stale' | 'config'> => {
    if (o.pageUrl) {
      try {
        const res = await get(`${o.pageUrl}${o.pageUrl.includes('?') ? '&' : '?'}${PAGE_CHECK_QUERY}`, 'text/html')
        const hostPage = res.ok ? pageApiOriginIn(await res.text()) : undefined
        if (hostPage !== undefined) return hostPage === fileApi ? 'stale' : 'config'
      } catch {
        // the host's page could not be read: decided below
      }
    }
    return o.servedByWorker ? 'stale' : 'config'
  }
  let res: Response
  try {
    res = await get(o.url, 'application/json')
  } catch {
    // no network (or the host did not answer in time): the last file this browser read, else the build's values (the
    // page's own API first in either case; a stored file may be older than the page, so it says nothing about either)
    let cached: unknown
    try {
      const text = storage?.getItem(key)
      cached = text ? JSON.parse(text) : undefined
    } catch {
      cached = undefined
    }
    if (cached === undefined) return result('build', {}, [])
    const c = parseRuntimeConfig(cached)
    return result('cached', c.values, c.ignored)
  }
  // an answer that is not the file (a 404, or a single-page host's index.html): this host has none, the build's values apply
  let raw: unknown
  try {
    if (!res.ok || !(res.headers.get('content-type') ?? '').includes('json')) return result('build', {}, [])
    raw = JSON.parse(await res.text())
  } catch {
    return result('build', {}, [])
  }
  const file = parseRuntimeConfig(raw)
  try {
    storage?.setItem(key, JSON.stringify(file.values))
  } catch {
    // a private window without storage: the next offline start uses the build's values
  }
  const out = result('file', file.values, file.ignored)
  if (page !== undefined && file.values.apiUrl !== undefined && file.values.apiUrl !== page) {
    if ((await mismatch(file.values.apiUrl)) === 'stale') out.stale = true
    else out.configMismatch = true
  }
  return out
}
