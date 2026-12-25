/**
 * The till's own storage (track B4, D-1680): the register's catalogue and prices, the offline sales queue and the
 * snapshots a till needs to keep selling without the server (the register, its branch for the receipt, the open
 * session). IndexedDB in the browser (database `owletly-pos`); an in-memory store where IndexedDB is missing (tests,
 * a private window that refuses it: the till then says it cannot keep sales offline).
 *
 * Three tables, each a key → value map whose keys start with the register id, so one browser can serve several
 * registers and a register's data is listed and cleared by prefix:
 *   kv         `<register>:<name>`         register, branch, session, catalogue meta, seller
 *   catalogue  `<register>:<product>`       CatalogueItem
 *   queue      `<register>:<seq, 12 digits>` QueuedSale, replayed in key order
 */

export type TableName = 'kv' | 'catalogue' | 'queue'

export interface PosStore {
  /** false: the in-memory fallback (nothing survives a reload). */
  readonly durable: boolean
  get<T>(table: TableName, key: string): Promise<T | undefined>
  put<T>(table: TableName, key: string, value: T): Promise<void>
  putMany<T>(table: TableName, entries: readonly [string, T][]): Promise<void>
  delete(table: TableName, key: string): Promise<void>
  /** Every [key, value] whose key starts with prefix, in key order. */
  list<T>(table: TableName, prefix: string): Promise<[string, T][]>
  /** Deletes every key that starts with prefix. */
  clear(table: TableName, prefix: string): Promise<void>
  /**
   * Reads, changes and writes one value atomically (one readwrite transaction: IndexedDB runs overlapping ones one
   * after the other, across the tabs of the till too) and returns what was written. The sequence of the receipt numbers
   * and the ledger of what synced sales took go through it, so two tabs never take the same number or lose a write.
   */
  update<T>(table: TableName, key: string, fn: (cur: T | undefined) => T): Promise<T>
}

const TABLES: TableName[] = ['kv', 'catalogue', 'queue']

/** An in-memory store (tests; the fallback without IndexedDB). Values are cloned like IndexedDB clones them. */
export function memoryStore(): PosStore {
  const t: Record<TableName, Map<string, unknown>> = { kv: new Map(), catalogue: new Map(), queue: new Map() }
  const clone = <T>(v: T): T => (v === undefined ? v : structuredClone(v))
  return {
    durable: false,
    get: async <T>(table: TableName, key: string) => clone(t[table].get(key) as T | undefined),
    put: async (table, key, value) => {
      t[table].set(key, clone(value))
    },
    putMany: async (table, entries) => {
      for (const [k, v] of entries) t[table].set(k, clone(v))
    },
    delete: async (table, key) => {
      t[table].delete(key)
    },
    list: async <T>(table: TableName, prefix: string) =>
      [...t[table].entries()]
        .filter(([k]) => k.startsWith(prefix))
        .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))
        .map(([k, v]) => [k, clone(v as T)] as [string, T]),
    clear: async (table, prefix) => {
      for (const k of [...t[table].keys()]) if (k.startsWith(prefix)) t[table].delete(k)
    },
    // synchronous between the read and the write, so no other call interleaves
    update: async <T>(table: TableName, key: string, fn: (cur: T | undefined) => T) => {
      const next = fn(clone(t[table].get(key) as T | undefined))
      t[table].set(key, clone(next))
      return clone(next)
    },
  }
}

function req<T>(r: IDBRequest<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    r.onsuccess = () => resolve(r.result)
    r.onerror = () => reject(r.error)
  })
}

function done(tx: IDBTransaction): Promise<void> {
  return new Promise((resolve, reject) => {
    tx.oncomplete = () => resolve()
    tx.onerror = () => reject(tx.error)
    tx.onabort = () => reject(tx.error ?? new Error('transaction aborted'))
  })
}

/** The key range of every key that starts with prefix. */
function prefixRange(prefix: string): IDBKeyRange {
  return IDBKeyRange.bound(prefix, `${prefix}￿`)
}

/** Opens the IndexedDB store (version 1: the three tables, out-of-line string keys). */
export async function indexedDbStore(name = 'owletly-pos'): Promise<PosStore> {
  const open = indexedDB.open(name, 1)
  open.onupgradeneeded = () => {
    for (const t of TABLES) if (!open.result.objectStoreNames.contains(t)) open.result.createObjectStore(t)
  }
  const db = await req(open)
  const run = async <T>(table: TableName, mode: IDBTransactionMode, fn: (s: IDBObjectStore) => IDBRequest<T> | void): Promise<T | undefined> => {
    const tx = db.transaction(table, mode)
    const r = fn(tx.objectStore(table))
    const [v] = await Promise.all([r ? req(r) : Promise.resolve(undefined), done(tx)])
    return v as T | undefined
  }
  return {
    durable: true,
    get: <T>(table: TableName, key: string) => run<T>(table, 'readonly', (s) => s.get(key) as IDBRequest<T>),
    put: async (table, key, value) => {
      await run(table, 'readwrite', (s) => s.put(value, key))
    },
    putMany: async (table, entries) => {
      const tx = db.transaction(table, 'readwrite')
      const s = tx.objectStore(table)
      for (const [k, v] of entries) s.put(v, k)
      await done(tx)
    },
    delete: async (table, key) => {
      await run(table, 'readwrite', (s) => s.delete(key))
    },
    list: async <T>(table: TableName, prefix: string) => {
      const tx = db.transaction(table, 'readonly')
      const s = tx.objectStore(table)
      const [keys, values] = await Promise.all([req(s.getAllKeys(prefixRange(prefix))), req(s.getAll(prefixRange(prefix)))])
      await done(tx)
      return keys.map((k, i) => [String(k), values[i] as T] as [string, T])
    },
    clear: async (table, prefix) => {
      await run(table, 'readwrite', (s) => s.delete(prefixRange(prefix)))
    },
    update: async <T>(table: TableName, key: string, fn: (cur: T | undefined) => T) => {
      const tx = db.transaction(table, 'readwrite')
      const s = tx.objectStore(table)
      const finished = done(tx)
      finished.catch(() => undefined) // an abort below rejects the read's promise; awaited only when the write went in
      // the write is queued from the read's success callback, inside the same transaction (it stays active)
      const next = await new Promise<T>((resolve, reject) => {
        const g = s.get(key)
        g.onerror = () => reject(g.error)
        g.onsuccess = () => {
          try {
            const v = fn(g.result as T | undefined)
            s.put(v, key)
            resolve(v)
          } catch (err) {
            tx.abort()
            reject(err)
          }
        }
      })
      await finished
      return next
    },
  }
}

let shared: Promise<PosStore> | null = null

/** The till's store: IndexedDB when the browser has it (and lets this page use it), else the in-memory fallback. */
export function openPosStore(): Promise<PosStore> {
  shared ??= (typeof indexedDB === 'undefined' ? Promise.resolve(memoryStore()) : indexedDbStore().catch(() => memoryStore()))
  return shared
}

/** The queue key of a sale: the register, then its sequence number (zero-padded, so key order is replay order). */
export function queueKey(registerId: string, seq: number): string {
  return `${registerId}:${String(seq).padStart(12, '0')}`
}
