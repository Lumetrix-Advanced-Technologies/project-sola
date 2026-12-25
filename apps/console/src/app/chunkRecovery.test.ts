import { describe, expect, it, vi } from 'vitest'
import { installChunkRecovery, type RecoveryHost } from './chunkRecovery'

function host(opts: { waiting?: { postMessage: (m: unknown) => void } | null; now?: number } = {}) {
  let handler: ((e: Event) => void) | undefined
  let onChange: (() => void) | undefined
  const mem = new Map<string, string>()
  let now = opts.now ?? 1_000_000
  const h: RecoveryHost & { fire: () => Event; change: () => void; tick: (ms: number) => void } = {
    addEventListener: (_t, fn) => {
      handler = fn
    },
    reload: vi.fn(),
    storage: { getItem: (k) => mem.get(k) ?? null, setItem: (k, v) => void mem.set(k, v) },
    waitingWorker: async () => (opts.waiting ?? null) as ServiceWorker | null,
    onControllerChange: (fn) => {
      onChange = fn
    },
    now: () => now,
    fire: () => {
      const e = new Event('vite:preloadError', { cancelable: true })
      handler!(e)
      return e
    },
    change: () => onChange?.(),
    tick: (ms) => {
      now += ms
    },
  }
  return h
}

const flush = () => new Promise((r) => setTimeout(r, 0))

describe('recovering from a chunk of an older version (web-hosting.md §6)', () => {
  it('reloads once to load the new index.html, and lets a second failure within a minute surface', async () => {
    const h = host()
    installChunkRecovery(h)
    expect(h.fire().defaultPrevented).toBe(true)
    await flush()
    expect(h.reload).toHaveBeenCalledTimes(1)
    h.tick(10_000)
    expect(h.fire().defaultPrevented).toBe(false) // the route's error page shows it: no reload loop
    await flush()
    expect(h.reload).toHaveBeenCalledTimes(1)
    h.tick(60_000)
    expect(h.fire().defaultPrevented).toBe(true)
    await flush()
    expect(h.reload).toHaveBeenCalledTimes(2)
  })

  it('lets a waiting service worker take over first, then reloads on it', async () => {
    const waiting = { postMessage: vi.fn() }
    const h = host({ waiting })
    installChunkRecovery(h)
    h.fire()
    await flush()
    expect(waiting.postMessage).toHaveBeenCalledWith({ type: 'SKIP_WAITING' })
    expect(h.reload).not.toHaveBeenCalled()
    h.change()
    expect(h.reload).toHaveBeenCalledTimes(1)
  })
})
