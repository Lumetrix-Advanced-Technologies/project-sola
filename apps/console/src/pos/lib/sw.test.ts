import { afterEach, describe, expect, it, vi } from 'vitest'
import { applyUpdate, registerPosWorker, resetPosWorkerForTests, type WorkerHost } from './sw'

type Listener = (e?: unknown) => void

function worker(state = 'installed') {
  const ls: Listener[] = []
  return {
    state,
    postMessage: vi.fn(),
    addEventListener: (_: string, l: Listener) => ls.push(l),
    fire(next: string) {
      this.state = next
      ls.forEach((l) => l())
    },
  }
}

function host(reg: Record<string, unknown>, controller: unknown = {}) {
  const events: Record<string, Listener[]> = {}
  const h = {
    container: {
      controller,
      register: vi.fn(async () => reg),
      addEventListener: (t: string, l: Listener) => (events[t] ??= []).push(l),
    },
    reload: vi.fn(),
    setInterval: vi.fn(),
    emit: (t: string) => events[t]?.forEach((l) => l()),
  }
  return h
}

const flush = () => new Promise((r) => setTimeout(r, 0))

afterEach(() => resetPosWorkerForTests())

describe('the POS app’s service worker (B4 review)', () => {
  it('a version already waiting when the app starts takes over at once, then the page reloads on the new one', async () => {
    const waiting = worker()
    const h = host({ waiting, addEventListener: vi.fn(), update: vi.fn() })
    registerPosWorker(h as unknown as WorkerHost, true)
    await flush()
    expect(h.container.register).toHaveBeenCalledWith('/sw.js', { scope: '/' })
    expect(waiting.postMessage).toHaveBeenCalledWith({ type: 'SKIP_WAITING' })
    expect(h.reload).not.toHaveBeenCalled()
    h.emit('controllerchange')
    expect(h.reload).toHaveBeenCalledTimes(1)
  })

  it('one found while the till sells waits for the cashier’s “Update now”, and the till looks for one every hour', async () => {
    const found: Listener[] = []
    const installing = worker('installing')
    const reg = { waiting: null, installing, addEventListener: (_: string, l: Listener) => found.push(l), update: vi.fn(async () => undefined) }
    const h = host(reg)
    registerPosWorker(h as unknown as WorkerHost, true)
    await flush()
    expect(h.setInterval).toHaveBeenCalledWith(expect.any(Function), 60 * 60 * 1000)
    ;(h.setInterval.mock.calls[0]![0] as () => void)()
    expect(reg.update).toHaveBeenCalled()
    found.forEach((l) => l())
    installing.fire('installed')
    expect(installing.postMessage).not.toHaveBeenCalled() // never by itself
    applyUpdate(h as unknown as WorkerHost)
    expect(installing.postMessage).toHaveBeenCalledWith({ type: 'SKIP_WAITING' })
    h.emit('controllerchange')
    expect(h.reload).toHaveBeenCalledTimes(1)
  })

  it('registers nothing in development or in the demo', async () => {
    const h = host({})
    registerPosWorker(h as unknown as WorkerHost, false)
    await flush()
    expect(h.container.register).not.toHaveBeenCalled()
  })
})
