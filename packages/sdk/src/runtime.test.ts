import { describe, expect, it, vi } from 'vitest'
import { loadRuntimeConfig, pageApiOrigin, pageApiOriginIn, parseRuntimeConfig, runtimeUrl, PAGE_API_META, PAGE_CHECK_QUERY, RUNTIME_CONFIG_FILE } from './runtime'

const json = (body: unknown, status = 200, type = 'application/json') => new Response(typeof body === 'string' ? body : JSON.stringify(body), { status, headers: { 'content-type': type } })

/** A Storage stand-in: what was stored, by key. */
function memory(initial: Record<string, string> = {}) {
  const m = new Map(Object.entries(initial))
  return { getItem: (k: string) => m.get(k) ?? null, setItem: (k: string, v: string) => void m.set(k, v), map: m }
}

const BUILD = { apiUrl: 'https://api.build.example', consoleUrl: 'https://app.build.example', siteUrl: 'https://build.example', checkoutUrl: '' }

describe('runtime URLs (hosting-topology.md WEB-2, WEB-8)', () => {
  it('takes an http(s) URL or an empty value, trims trailing slashes, refuses the rest', () => {
    expect(runtimeUrl('')).toBe('')
    expect(runtimeUrl('  ')).toBe('')
    expect(runtimeUrl('https://api.example.com/')).toBe('https://api.example.com')
    expect(runtimeUrl('http://localhost:8080')).toBe('http://localhost:8080')
    expect(runtimeUrl('https://example.com/owletly//')).toBe('https://example.com/owletly')
    expect(runtimeUrl('HTTPS://API.Example.com')).toBe('https://api.example.com')
    for (const bad of ['api.example.com', 'ftp://x.example', 'javascript:alert(1)', 'https://u:p@x.example', 'https://x.example/?a=1', 'https://x.example/#f', 'https://x.example?', 42, null, {}]) {
      expect(runtimeUrl(bad), String(bad)).toBeUndefined()
    }
    // the API sits at the root of its own origin (EDGE-13)
    expect(runtimeUrl('https://api.example.com/v1', { origin: true })).toBeUndefined()
    expect(runtimeUrl('https://api.example.com/', { origin: true })).toBe('https://api.example.com')
  })

  it('keeps the valid keys of a file and names the others', () => {
    expect(parseRuntimeConfig({ apiUrl: 'https://api.x.example/', siteUrl: 'nope', other: 'ignored', checkoutUrl: '' })).toEqual({
      values: { apiUrl: 'https://api.x.example', checkoutUrl: '' },
      ignored: ['siteUrl'],
    })
    expect(parseRuntimeConfig({ apiUrl: 'https://api.x.example/v1' }).ignored).toEqual(['apiUrl'])
    for (const raw of [null, 'x', [], 3]) expect(parseRuntimeConfig(raw)).toEqual({ values: {}, ignored: [] })
  })
})

describe('loadRuntimeConfig', () => {
  it('without a file URL (dev, tests, the demo) uses the build values and fetches nothing', async () => {
    const fetch = vi.fn()
    const c = await loadRuntimeConfig({ build: { ...BUILD, apiUrl: undefined }, fetch: fetch as never, storage: null })
    expect(fetch).not.toHaveBeenCalled()
    expect(c).toEqual({ ...BUILD, apiUrl: '', source: 'build', ignored: [], stale: false, configMismatch: false })
  })

  it('reads the file once, same-origin and past every cache, and its keys win over the build', async () => {
    const fetch = vi.fn(async () => json({ apiUrl: 'https://api.prod.example', siteUrl: '' }))
    const storage = memory()
    const c = await loadRuntimeConfig({ build: BUILD, url: `/${RUNTIME_CONFIG_FILE}`, fetch: fetch as never, storage, storageKey: 'k' })
    expect(c).toEqual({ apiUrl: 'https://api.prod.example', consoleUrl: BUILD.consoleUrl, siteUrl: '', checkoutUrl: '', source: 'file', ignored: [], stale: false, configMismatch: false })
    expect(fetch).toHaveBeenCalledTimes(1)
    const [url, init] = fetch.mock.calls[0] as unknown as [string, RequestInit]
    expect(url).toBe('/owletly-config.json')
    expect(init).toMatchObject({ cache: 'no-store', credentials: 'same-origin' })
    // kept for an offline start
    expect(JSON.parse(storage.map.get('k')!)).toEqual({ apiUrl: 'https://api.prod.example', siteUrl: '' })
  })

  it('an invalid value in the file is left out (the build value applies) and named', async () => {
    const fetch = vi.fn(async () => json({ apiUrl: 'https://api.prod.example/v1', consoleUrl: 'https://app.prod.example' }))
    const c = await loadRuntimeConfig({ build: BUILD, url: '/owletly-config.json', fetch: fetch as never, storage: null })
    expect(c).toMatchObject({ apiUrl: BUILD.apiUrl, consoleUrl: 'https://app.prod.example', source: 'file', ignored: ['apiUrl'] })
  })

  it('a host without the file (a 404, a single-page fallback answering index.html, broken JSON) means the build values', async () => {
    for (const answer of [json({ code: 'not_found' }, 404), json('<!doctype html><html></html>', 200, 'text/html'), json('{nope', 200)]) {
      const storage = memory({ k: JSON.stringify({ apiUrl: 'https://api.cached.example' }) })
      const c = await loadRuntimeConfig({ build: BUILD, url: '/owletly-config.json', fetch: (async () => answer) as never, storage, storageKey: 'k' })
      expect(c).toMatchObject({ apiUrl: BUILD.apiUrl, source: 'build' })
    }
  })

  it('offline (fetch rejects or the host does not answer in time): the last file this browser read, else the build', async () => {
    const down = async () => {
      throw new TypeError('Failed to fetch')
    }
    const storage = memory({ k: JSON.stringify({ apiUrl: 'https://api.cached.example', consoleUrl: 'nope' }) })
    expect(await loadRuntimeConfig({ build: BUILD, url: '/owletly-config.json', fetch: down as never, storage, storageKey: 'k' })).toMatchObject({
      apiUrl: 'https://api.cached.example',
      consoleUrl: BUILD.consoleUrl,
      source: 'cached',
      ignored: ['consoleUrl'],
    })
    expect(await loadRuntimeConfig({ build: BUILD, url: '/owletly-config.json', fetch: down as never, storage: memory() })).toMatchObject({ apiUrl: BUILD.apiUrl, source: 'build' })
    // a corrupt cache entry is no cache
    expect(await loadRuntimeConfig({ build: BUILD, url: '/x.json', fetch: down as never, storage: memory({ k: '{' }), storageKey: 'k' })).toMatchObject({ source: 'build' })
    // a host that never answers holds the page for timeoutMs only
    const hang = (_u: string, init: RequestInit) =>
      new Promise<Response>((_, reject) => init.signal!.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError'))))
    const t0 = Date.now()
    expect(await loadRuntimeConfig({ build: BUILD, url: '/x.json', fetch: hang as never, storage: null, timeoutMs: 30 })).toMatchObject({ source: 'build' })
    expect(Date.now() - t0).toBeLessThan(2000)
  })

  it('a storage that throws (a private window) never stops the page', async () => {
    const broken = {
      getItem: () => {
        throw new Error('denied')
      },
      setItem: () => {
        throw new Error('denied')
      },
    }
    expect(await loadRuntimeConfig({ build: BUILD, url: '/x.json', fetch: (async () => json({ apiUrl: '' })) as never, storage: broken })).toMatchObject({ apiUrl: '', source: 'file' })
    const down = async () => {
      throw new TypeError('offline')
    }
    expect(await loadRuntimeConfig({ build: BUILD, url: '/x.json', fetch: down as never, storage: broken })).toMatchObject({ source: 'build' })
  })

  it('names an invalid build value instead of using it', async () => {
    const c = await loadRuntimeConfig({ build: { apiUrl: 'https://api.example.com/v1' }, storage: null })
    expect(c).toMatchObject({ apiUrl: '', source: 'build', ignored: ['build:apiUrl'] })
  })

  it('the API the page names wins over the file, the stored file and the build, so a failed fetch never means the build API (WEB-2)', async () => {
    const PAGE = 'https://api.configured.example'
    const down = async () => {
      throw new TypeError('Failed to fetch')
    }
    const hang = (_u: string, init: RequestInit) =>
      new Promise<Response>((_, reject) => init.signal!.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError'))))
    // first visit, the file fetch fails or is too slow: the page's API, never the build's (no longer in the page's policy)
    for (const f of [down, hang]) {
      const c = await loadRuntimeConfig({ build: BUILD, page: PAGE, url: '/x.json', fetch: f as never, storage: memory(), timeoutMs: 30 })
      expect(c).toMatchObject({ apiUrl: PAGE, consoleUrl: BUILD.consoleUrl, source: 'build', stale: false })
    }
    // the file agrees: nothing is stale; the other keys still come from the file
    const agree = await loadRuntimeConfig({ build: BUILD, page: `${PAGE}/`, url: '/x.json', fetch: (async () => json({ apiUrl: PAGE, siteUrl: 'https://s.example' })) as never, storage: null })
    expect(agree).toMatchObject({ apiUrl: PAGE, siteUrl: 'https://s.example', source: 'file', stale: false })
    // '' is a value: the page's own origin
    expect(await loadRuntimeConfig({ build: BUILD, page: '', storage: null })).toMatchObject({ apiUrl: '', stale: false })
  })

  it('a file fetched now that names another API than the page: the page keeps its own API, and the host\'s own page says why', async () => {
    const html = (api: string) => new Response(`<!doctype html><meta name="${PAGE_API_META}" content="${api}"><title>x</title>`, { status: 200, headers: { 'content-type': 'text/html' } })
    /** The host: owletly-config.json names `file`, its index.html names `hostPage` (undefined: it cannot be read). */
    const host = (file: string, hostPage?: string) => {
      const calls: string[] = []
      const f = async (u: string, init: RequestInit) => {
        calls.push(`${u} ${String(init.cache)}`)
        if (u === '/x.json') return json({ apiUrl: file })
        if (hostPage === undefined) throw new TypeError('Failed to fetch')
        return html(hostPage)
      }
      return { f, calls }
    }
    // an older copy: the host now serves a page naming the file's API (a till's precached page from before the move)
    let h = host('https://api.new.example', 'https://api.new.example')
    let c = await loadRuntimeConfig({ build: BUILD, page: 'https://api.old.example', url: '/x.json', pageUrl: '/index.html', fetch: h.f as never, storage: null })
    expect(c).toMatchObject({ apiUrl: 'https://api.old.example', source: 'file', stale: true, configMismatch: false })
    // the host's page is re-read past any service worker precache entry and the HTTP cache
    expect(h.calls).toEqual(['/x.json no-store', `/index.html?${PAGE_CHECK_QUERY} no-store`])
    // the file edited by hand: the host's own page still names the old API, so a reload cannot help (configure.mjs)
    h = host('https://api.hand.example', 'https://api.old.example')
    c = await loadRuntimeConfig({ build: BUILD, page: 'https://api.old.example', url: '/x.json', pageUrl: '/app/index.html', fetch: h.f as never, storage: null })
    expect(c).toMatchObject({ apiUrl: 'https://api.old.example', stale: false, configMismatch: true })
    // the host's page cannot be read: a page a service worker served is taken as old, any other as a mismatch
    for (const servedByWorker of [true, false]) {
      h = host('https://api.new.example')
      c = await loadRuntimeConfig({ build: BUILD, page: 'https://api.old.example', url: '/x.json', pageUrl: '/index.html', servedByWorker, fetch: h.f as never, storage: null })
      expect(c, String(servedByWorker)).toMatchObject({ apiUrl: 'https://api.old.example', stale: servedByWorker, configMismatch: !servedByWorker })
    }
    // no pageUrl: the same fallback, nothing else fetched
    h = host('https://api.new.example', 'https://api.new.example')
    c = await loadRuntimeConfig({ build: BUILD, page: 'https://api.old.example', url: '/x.json', fetch: h.f as never, storage: null })
    expect(c).toMatchObject({ stale: false, configMismatch: true })
    expect(h.calls).toEqual(['/x.json no-store'])
    // the file agrees: the host's page is never asked
    h = host('https://api.old.example', 'https://api.other.example')
    c = await loadRuntimeConfig({ build: BUILD, page: 'https://api.old.example', url: '/x.json', pageUrl: '/index.html', fetch: h.f as never, storage: null })
    expect(c).toMatchObject({ stale: false, configMismatch: false })
    expect(h.calls).toEqual(['/x.json no-store'])
    // a stored file is not evidence (it may be older than the page): an offline start is neither
    const down = async () => {
      throw new TypeError('offline')
    }
    const storage = memory({ k: JSON.stringify({ apiUrl: 'https://api.old.example' }) })
    expect(await loadRuntimeConfig({ build: BUILD, page: 'https://api.new.example', url: '/x.json', pageUrl: '/index.html', fetch: down as never, storage, storageKey: 'k' })).toMatchObject({
      apiUrl: 'https://api.new.example',
      source: 'cached',
      stale: false,
      configMismatch: false,
    })
    // a file without apiUrl says nothing about it
    expect(await loadRuntimeConfig({ build: BUILD, page: 'https://api.a.example', url: '/x.json', fetch: (async () => json({ siteUrl: '' })) as never, storage: null })).toMatchObject({ stale: false, configMismatch: false })
  })

  it('pageApiOriginIn reads the tag from an index.html text', () => {
    expect(pageApiOriginIn(`<head><meta name="${PAGE_API_META}" content="https://api.example.com/"></head>`)).toBe('https://api.example.com')
    expect(pageApiOriginIn(`<meta name="${PAGE_API_META}" content="">`)).toBe('')
    expect(pageApiOriginIn('<html></html>')).toBeUndefined()
    expect(pageApiOriginIn(`<meta name="${PAGE_API_META}" content="https://api.example.com/v1">`)).toBeUndefined()
  })

  it('an invalid page value is named and ignored', async () => {
    expect(await loadRuntimeConfig({ build: BUILD, page: 'https://api.example.com/v1', storage: null })).toMatchObject({ apiUrl: BUILD.apiUrl, ignored: ['page:apiUrl'] })
  })

  it('pageApiOrigin reads the meta tag of index.html', () => {
    expect(PAGE_API_META).toBe('owletly-api-origin')
    expect(pageApiOrigin()).toBeUndefined()
    const m = document.createElement('meta')
    m.name = PAGE_API_META
    m.content = 'https://api.example.com'
    document.head.append(m)
    try {
      expect(pageApiOrigin()).toBe('https://api.example.com')
      m.content = ''
      expect(pageApiOrigin()).toBe('')
    } finally {
      m.remove()
    }
  })
})
