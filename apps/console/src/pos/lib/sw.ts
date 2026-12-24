/**
 * The service worker of the POS app (vite-plugin-pwa, vite.config.ts): registered when a till opens /pos, so the shell
 * is precached for the next start without the network (D-1680). Production builds only (the dev server has none), and
 * never in the shareable demo, whose recorded API is a service worker of its own (apps/demo, msw).
 *
 * Its scope is the whole origin (the shell's scripts live in /assets/), but it answers navigations under /pos only:
 * every other console page always loads its index.html from the network (kb/runbooks/web-hosting.md §6).
 *
 * Versions: a new worker installs in the background and waits. It takes over
 *   - when the POS app starts and finds one waiting (the page has just loaded: no sale is on the screen), and
 *   - when the cashier or the manager presses "Update now" (the register picker and the till's bar offer it),
 * never by itself in the middle of a sale. The till asks for a new version every hour while it is open.
 */
import { useSyncExternalStore } from 'react'

let waiting: ServiceWorker | null = null
let started = false
const listeners = new Set<() => void>()
const notify = () => listeners.forEach((l) => l())
const HOUR = 60 * 60 * 1000

/** What the POS app needs of the browser (navigator.serviceWorker and the page; replaced in tests). */
export interface WorkerHost {
  container: Pick<ServiceWorkerContainer, 'register' | 'controller' | 'addEventListener'>
  reload: () => void
  setInterval: (fn: () => void, ms: number) => unknown
}

function browserHost(): WorkerHost | null {
  if (typeof navigator === 'undefined' || !('serviceWorker' in navigator)) return null
  return { container: navigator.serviceWorker, reload: () => window.location.reload(), setInterval: (fn, ms) => window.setInterval(fn, ms) }
}

/** Activates `w` and reloads the page once it controls it. */
function activate(host: WorkerHost, w: ServiceWorker) {
  host.container.addEventListener('controllerchange', () => host.reload(), { once: true })
  w.postMessage({ type: 'SKIP_WAITING' })
}

export function registerPosWorker(host: WorkerHost | null = browserHost(), enabled = import.meta.env.PROD && import.meta.env.VITE_OWLETLY_DEMO !== '1'): void {
  if (started || !enabled || !host) return
  started = true
  const base = import.meta.env.BASE_URL
  host.container
    .register(`${base}sw.js`, { scope: base })
    .then((reg) => {
      // the app has just started: a version that was already waiting takes over now (nothing is rung up yet)
      if (reg.waiting && host.container.controller) {
        activate(host, reg.waiting)
        return
      }
      const watch = (w: ServiceWorker | null) => {
        w?.addEventListener('statechange', () => {
          if (w.state === 'installed' && host.container.controller) {
            waiting = w
            notify()
          }
        })
      }
      reg.addEventListener('updatefound', () => watch(reg.installing))
      host.setInterval(() => void reg.update().catch(() => undefined), HOUR)
    })
    .catch(() => {
      // no worker (a private window, an old browser): the till works online and keeps its data in IndexedDB
    })
}

/** A new version of the app is installed and waiting. */
export function useUpdateReady(): boolean {
  return useSyncExternalStore(
    (l) => {
      listeners.add(l)
      return () => listeners.delete(l)
    },
    () => waiting !== null,
    () => false,
  )
}

/** Switches to the waiting version and reloads (the register picker, the till's bar: the cashier's choice). */
export function applyUpdate(host: WorkerHost | null = browserHost()): void {
  if (!waiting || !host) return
  activate(host, waiting)
}

/** Tests only: forget the registration. */
export function resetPosWorkerForTests() {
  waiting = null
  started = false
  listeners.clear()
}
