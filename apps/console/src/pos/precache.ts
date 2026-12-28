/**
 * The POS app's precached shell (track B4, D-1680; kb/runbooks/pos.md §3). The console's service worker (vite-plugin-pwa,
 * vite.config.ts) precaches index.html, the styles, the icons and only the scripts a till needs to start offline: the
 * entry and every chunk the /pos route tree loads, with what they import. The rest of the console (the books, the
 * diagram renderer, …) is not downloaded onto every till; it is cached at runtime when it is used online.
 *
 * Pure on purpose: vite.config.ts hands it the bundle at build time, and pos/precache.test.ts checks it.
 */

/** The part of a Rollup / Rolldown output chunk this needs. */
export interface ShellChunk {
  type: 'chunk' | 'asset'
  fileName: string
  isEntry?: boolean
  facadeModuleId?: string | null
  imports?: readonly string[]
  dynamicImports?: readonly string[]
}

/**
 * The navigations the service worker answers from the precache: /pos and below (the till starts offline). Every other
 * console page is loaded from the network, so a deploy reaches it at once (web-hosting.md §6).
 */
export const POS_NAVIGATION = /^\/pos(?:\/|$)/

/** The API's paths (owletly-core's mounts), which a navigation fallback must never answer with index.html. */
export const API_PATHS = ['v1', 'public', 'hooks', 'mcp'] as const

const escape = (s: string) => s.replace(/[.*+?^${}()|[\]\\/]/g, '\\$&')
/** The build's base path ('/', '/app/'), always with one leading and one trailing slash ('./' and '' are the root). */
const normaliseBase = (base: string) => (base.startsWith('.') ? '/' : `/${base.replace(/^\/+|\/+$/g, '')}/`.replace(/^\/\/$/, '/'))

/**
 * The service worker's navigation rules for a build served under `base` (Vite's `base`, import.meta.env.BASE_URL;
 * hosting-topology.md WEB-7): the precached index.html answers /pos and below of this base only, and never an API
 * path, neither under the base nor at the origin's root (where a reverse proxy mounts owletly-core). At the root base
 * these are exactly POS_NAVIGATION and the root API paths.
 */
export function navigationRules(base = '/'): { navigateFallbackAllowlist: RegExp[]; navigateFallbackDenylist: RegExp[] } {
  const b = normaliseBase(base)
  const api = `(${API_PATHS.join('|')})\\/`
  const deny = [new RegExp(`^\\/${api}`)]
  if (b !== '/') deny.push(new RegExp(`^${escape(b)}${api}`))
  return { navigateFallbackAllowlist: [b === '/' ? POS_NAVIGATION : new RegExp(`^${escape(b)}pos(?:\\/|$)`)], navigateFallbackDenylist: deny }
}

/**
 * The runtime-caching rule for the build's hashed scripts and styles (vite.config.ts `runtimeCaching`): a same-origin
 * request under `<base>assets/`, whatever the base (hosting-topology.md WEB-7). vite-plugin-pwa writes it into sw.js
 * as source text, so it reads nothing but its argument and the worker's own `location`: sw.js sits at the top of the
 * build, so its directory is the base.
 */
export const isBuildAsset = ({ url, sameOrigin }: { url: URL; sameOrigin: boolean }): boolean => sameOrigin && url.pathname.startsWith(new URL('assets/', location.href).pathname)

/** A module of the POS app: anything under src/pos/ (Windows paths too). */
function isPosModule(id: string | null | undefined): boolean {
  return Boolean(id && /[\\/]src[\\/]pos[\\/]/.test(id))
}

/**
 * The script files of the shell: the entry chunks and every chunk whose entry module is part of the POS app (each lazy
 * page of the /pos tree is one), with everything they import statically. A POS chunk's own dynamic imports are followed
 * too (the zxing barcode reader the camera loads only where the browser has no BarcodeDetector, the ESC/POS printer
 * code): a till must have them offline. The entry's dynamic imports are not: it lazily imports every console page (the
 * route table), and those stay out.
 */
export function posShellFiles(bundle: Record<string, ShellChunk>): Set<string> {
  const chunks = Object.values(bundle).filter((c) => c.type === 'chunk')
  const byName = new Map(chunks.map((c) => [c.fileName, c]))
  const out = new Set<string>()
  const visit = (name: string) => {
    if (out.has(name)) return
    const c = byName.get(name)
    if (!c) return
    out.add(name)
    for (const i of c.imports ?? []) visit(i)
    if (isPosModule(c.facadeModuleId)) for (const i of c.dynamicImports ?? []) visit(i)
  }
  for (const c of chunks) if (c.isEntry || isPosModule(c.facadeModuleId)) visit(c.fileName)
  return out
}

/** Keeps a precache entry: what is not a script under assets/ always (html, css, icons), a script when in the shell. */
export function keepInPrecache(url: string, shell: ReadonlySet<string>): boolean {
  const path = url.replace(/^\/+/, '')
  if (!/\.m?js$/.test(path)) return true
  return shell.has(path)
}
