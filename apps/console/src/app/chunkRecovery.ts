/**
 * Recovers from a script of an older version that is gone (kb/runbooks/web-hosting.md §6). A page loaded before a
 * deploy lazily imports its route's chunk by the old hash; once the host serves only the new build, that import fails
 * and Vite dispatches `vite:preloadError`. The page then reloads once to the same URL: its index.html (from the network
 * outside /pos; from the waiting service worker's precache under /pos, which takes over first) names the new chunks.
 * A second failure within a minute is not retried: the route's error page shows it (no reload loop).
 */
const KEY = 'owletly.console.chunk-reload'
const WINDOW_MS = 60_000

export interface RecoveryHost {
  addEventListener: (type: 'vite:preloadError', fn: (e: Event) => void) => void
  reload: () => void
  storage: Pick<Storage, 'getItem' | 'setItem'> | null
  /** The service worker waiting to take over, when there is one. */
  waitingWorker: () => Promise<ServiceWorker | null | undefined>
  onControllerChange: (fn: () => void) => void
  now: () => number
}

function browserHost(): RecoveryHost {
  let storage: Storage | null
  try {
    storage = window.sessionStorage
  } catch {
    storage = null // blocked site data: recover without the guard's memory
  }
  const sw = typeof navigator !== 'undefined' && 'serviceWorker' in navigator ? navigator.serviceWorker : null
  return {
    addEventListener: (type, fn) => window.addEventListener(type, fn),
    reload: () => window.location.reload(),
    storage,
    waitingWorker: async () => (sw ? (await sw.getRegistration())?.waiting : null),
    onControllerChange: (fn) => sw?.addEventListener('controllerchange', fn, { once: true }),
    now: () => Date.now(),
  }
}

export function installChunkRecovery(host: RecoveryHost = browserHost()): void {
  host.addEventListener('vite:preloadError', (e) => {
    let last: number
    try {
      last = Number(host.storage?.getItem(KEY) ?? 0)
    } catch {
      last = 0
    }
    if (host.now() - last < WINDOW_MS) return // reloaded for this a moment ago: let the error surface
    e.preventDefault()
    try {
      host.storage?.setItem(KEY, String(host.now()))
    } catch {
      // nothing to remember it in: one reload still
    }
    void host
      .waitingWorker()
      .catch(() => null)
      .then((w) => {
        if (!w) return host.reload()
        host.onControllerChange(() => host.reload())
        w.postMessage({ type: 'SKIP_WAITING' })
      })
  })
}
