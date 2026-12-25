/**
 * The till: everything a register's screens share (track B4). It starts from what the till holds (IndexedDB: the
 * register, its branch, the open session, the catalogue, the queue), so a till that starts without the network still
 * sells, then refreshes from the server when it can: the register and its session, the queue sent in order, the
 * catalogue synced. While online it does that again every minute and as soon as the browser says it is back online.
 *
 * The state lives in a small external store (TillState) that React reads with useSyncExternalStore: loading from
 * IndexedDB and the server is asynchronous, and the screens re-render when it lands.
 */
import { createContext, useCallback, useContext, useEffect, useMemo, useState, useSyncExternalStore, type ReactNode } from 'react'
import { ProblemError, identity, identityKeys, type OwletlyClient } from '@owletly/sdk'
import { useOwletlyClient, useOwletlyQuery } from '@owletly/sdk/react'
import { pos, type CatalogueItem, type Register, type Session } from '@owletly/sdk/modules/pos'
import { stock, type Branch } from '@owletly/sdk/modules/stock'
import { hasPermission } from '../modules/stock/lib/permissions'
import { catalogueMeta, loadCatalogue, syncCatalogue, type CatalogueMeta } from './lib/catalogue'
import { openPosStore, type PosStore } from './lib/db'
import { useOnline } from './lib/online'
import { queued, recentSales, replay, type QueuedSale, type RecentSale, type ReplayResult } from './lib/queue'

/** What the till remembers of the signed-in member (so it starts offline too). */
export interface MeSnapshot {
  userName: string
  tenantName: string
  permissions: string[]
  posEnabled: boolean
}

export interface TillData {
  ready: boolean
  register: Register | null
  branch: Branch | null
  session: Session | null
  me: MeSnapshot | null
  items: CatalogueItem[]
  meta: CatalogueMeta | null
  queue: QueuedSale[]
  recent: RecentSale[]
  syncing: boolean
  /** The last refresh's problem (null = none): offline, sales still waiting, the server's message, … */
  problem: TillProblem | null
}

/** What went wrong with the last refresh: the bar shows it in the till's language (the server's detail as it came). */
export type TillProblem = { code: 'offline' | 'waiting' | 'refresh' } | { code: 'server'; detail: string }

export interface Till extends TillData {
  store: PosStore
  registerId: string
  itemMap: ReadonlyMap<string, CatalogueItem>
  online: boolean
  can: (permission: string) => boolean
  /** Register, session, queue and catalogue from the server. */
  refresh: () => Promise<void>
  /** Sends the queue now (in order). */
  flush: () => Promise<ReplayResult | undefined>
  /** Reads the till's own data again (after a local write). */
  reload: () => Promise<void>
  setSession: (s: Session | null) => Promise<void>
}

const k = (registerId: string, name: string) => `${registerId}:${name}`
export const ME_KEY = 'pos:me'

/** The member's snapshot from /me. */
export function meSnapshot(me: Awaited<ReturnType<typeof identity.me>>): MeSnapshot {
  return {
    userName: me.user?.name || me.user?.email || '',
    tenantName: me.tenant?.name ?? '',
    permissions: me.permissions,
    posEnabled: me.modules.length === 0 || me.modules.some((m) => m.id === 'pos' && m.enabled),
  }
}

const EMPTY: TillData = { ready: false, register: null, branch: null, session: null, me: null, items: [], meta: null, queue: [], recent: [], syncing: false, problem: null }

/** The till's state for one register, outside React. */
export class TillState {
  private data: TillData = EMPTY
  private readonly listeners = new Set<() => void>()
  private busy = false
  private timer: ReturnType<typeof setInterval> | undefined
  store: PosStore | null = null

  constructor(
    readonly client: OwletlyClient,
    readonly registerId: string,
    private readonly given?: PosStore,
  ) {}

  subscribe = (l: () => void) => {
    this.listeners.add(l)
    return () => {
      this.listeners.delete(l)
    }
  }

  get = () => this.data

  private set(patch: Partial<TillData>) {
    this.data = { ...this.data, ...patch }
    this.listeners.forEach((l) => l())
  }

  /** Opens the store and reads what the till holds. */
  async start() {
    this.store ??= this.given ?? (await openPosStore())
    await this.reload()
    this.set({ ready: true })
  }

  /** Refreshes now and every `everyMs` while online (0: once). */
  online(on: boolean, everyMs: number) {
    if (this.timer) clearInterval(this.timer)
    this.timer = undefined
    if (!on || !this.data.ready) return
    void this.refresh()
    if (everyMs > 0) this.timer = setInterval(() => void this.refresh(), everyMs)
  }

  stop() {
    if (this.timer) clearInterval(this.timer)
  }

  reload = async () => {
    const store = this.store
    if (!store) return
    const id = this.registerId
    const [register, branch, session, me, meta, items, queue, recent] = await Promise.all([
      store.get<Register>('kv', k(id, 'register')),
      store.get<Branch>('kv', k(id, 'branch')),
      store.get<Session | null>('kv', k(id, 'session')),
      store.get<MeSnapshot>('kv', ME_KEY),
      catalogueMeta(store, id),
      loadCatalogue(store, id),
      queued(store, id),
      recentSales(store, id),
    ])
    this.set({ register: register ?? null, branch: branch ?? null, session: session ?? null, me: this.data.me ?? me ?? null, meta: meta ?? null, items, queue,
      recent })
  }

  async setMe(me: MeSnapshot) {
    this.set({ me })
    await this.store?.put('kv', ME_KEY, me)
  }

  setSession = async (s: Session | null) => {
    await this.store?.put('kv', k(this.registerId, 'session'), s)
    this.set({ session: s })
  }

  flush = async () => {
    if (!this.store) return undefined
    const res = await replay(this.client, this.store, this.registerId)
    await this.reload()
    return res
  }

  refresh = async () => {
    const store = this.store
    if (!store || this.busy) return
    this.busy = true
    this.set({ syncing: true })
    const id = this.registerId
    try {
      const reg = await pos.getRegister(this.client, id)
      await store.put('kv', k(id, 'register'), reg)
      const sess = reg.open_session_id ? await pos.getSession(this.client, reg.open_session_id) : null
      await store.put('kv', k(id, 'session'), sess)
      const b = await stock.getBranch(this.client, reg.branch_id).catch(() => null)
      if (b) await store.put('kv', k(id, 'branch'), b)
      // the queue first, then the catalogue: what the queue sold is in the stock the sync brings
      const sent = await replay(this.client, store, id)
      await syncCatalogue(this.client, store, id)
      this.set({ problem: sent.stoppedAt ? { code: 'waiting' } : null })
    } catch (err) {
      this.set({
        // no answer, or a gateway with no server behind it: the till sells from what it holds
        problem:
          ProblemError.is(err) && (err.isNetwork || [502, 503, 504].includes(err.status))
            ? { code: 'offline' }
            : ProblemError.is(err)
              ? { code: 'server', detail: err.message }
              : { code: 'refresh' },
      })
    } finally {
      await this.reload()
      this.busy = false
      this.set({ syncing: false })
    }
  }
}

const TillContext = createContext<Till | null>(null)

export function useTill(): Till {
  const t = useContext(TillContext)
  if (!t) throw new Error('useTill must be used inside <TillProvider>')
  return t
}

export function TillProvider({ registerId, children, store, refreshEveryMs = 60_000 }: { registerId: string; children: ReactNode; store?: PosStore; refreshEveryMs?: number }) {
  const client = useOwletlyClient()
  const online = useOnline()
  const meQ = useOwletlyQuery(identityKeys.me(), (c, { signal }) => identity.me(c, { signal }), { staleTime: 5 * 60_000, retry: false })
  const [state] = useState(() => new TillState(client, registerId, store))
  const data = useSyncExternalStore(state.subscribe, state.get, state.get)

  useEffect(() => {
    void state.start()
    return () => state.stop()
  }, [state])
  useEffect(() => state.online(online, refreshEveryMs), [state, online, data.ready, refreshEveryMs])
  useEffect(() => {
    if (meQ.data) void state.setMe(meSnapshot(meQ.data))
  }, [state, meQ.data])

  const perms = data.me?.permissions
  const can = useCallback((p: string) => hasPermission(perms, p), [perms])
  const itemMap = useMemo(() => new Map(data.items.map((i) => [i.product_id, i])), [data.items])
  const value = useMemo<Till | null>(
    () =>
      state.store
        ? { ...data, store: state.store, registerId, itemMap, online, can, refresh: state.refresh, flush: state.flush, reload: state.reload, setSession: state.setSession }
        : null,
    // state.store is set once, before the first data lands (start): it changes with `data`
    [data, registerId, itemMap, online, can, state],
  )
  if (!value) return null
  return <TillContext.Provider value={value}>{children}</TillContext.Provider>
}
