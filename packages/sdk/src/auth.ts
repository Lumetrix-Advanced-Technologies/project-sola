/**
 * Session store: the access token lives in memory and is mirrored to localStorage so a reload keeps
 * the user signed in. Storage access is wrapped (private mode, blocked storage, quota) — the app still
 * works for the tab's lifetime without it. Other tabs stay in sync through the `storage` event.
 *
 * Security note: a token in localStorage is readable by any script on the origin. The apps ship a strict
 * CSP and no third-party scripts; move to an httpOnly cookie session if that ever changes.
 */

export interface Claims {
  /** user id */
  sub: string
  /** tenant id (absent for platform-only tokens) */
  tid?: string
  roles?: string[]
  /** platform admin */
  pa?: boolean
  name?: string
  /** seconds since epoch */
  exp?: number
  iat?: number
  iss?: string
}

export interface Session {
  token: string
  claims: Claims
  /** ms since epoch, or null when the token has no exp */
  expiresAt: number | null
}

export interface AuthStore {
  getToken: () => string | null
  getSession: () => Session | null
  /** Store a freshly issued token (login, signup, switch-tenant). Returns the decoded session. */
  setToken: (token: string) => Session | null
  clear: () => void
  subscribe: (listener: () => void) => () => void
  /**
   * When this store stops counting the session as signed in: its expiry less the skew (null without an exp). From then
   * on getSession() drops it, so a session that ends at or after this moment ran out rather than being cleared.
   * Optional for stores other than createAuthStore's; callers fall back to `expiresAt`.
   */
  endsAt?: (s: Session) => number | null
}

export interface AuthStoreOptions {
  /** localStorage key. Each app uses its own (console vs ops). */
  storageKey?: string
  /** Mirror to localStorage. Default true. */
  persist?: boolean
  /** Treat tokens expiring within this many ms as expired. Default 30 s. */
  skewMs?: number
  now?: () => number
}

function b64urlDecode(s: string): string {
  const b64 = s.replace(/-/g, '+').replace(/_/g, '/').padEnd(Math.ceil(s.length / 4) * 4, '=')
  const bin = atob(b64)
  const bytes = Uint8Array.from(bin, (c) => c.charCodeAt(0))
  return new TextDecoder().decode(bytes)
}

/** Decode (not verify — the server verifies) a JWT's payload. Null for API keys and malformed tokens. */
export function decodeJwt(token: string): Claims | null {
  const parts = token.split('.')
  if (parts.length !== 3 || !parts[1]) return null
  try {
    const payload = JSON.parse(b64urlDecode(parts[1])) as unknown
    if (!payload || typeof payload !== 'object' || typeof (payload as Claims).sub !== 'string') return null
    return payload as Claims
  } catch {
    return null
  }
}

const storage = {
  get(key: string): string | null {
    try {
      return typeof localStorage === 'undefined' ? null : localStorage.getItem(key)
    } catch {
      return null
    }
  },
  set(key: string, value: string): void {
    try {
      localStorage.setItem(key, value)
    } catch {
      /* memory only */
    }
  },
  remove(key: string): void {
    try {
      localStorage.removeItem(key)
    } catch {
      /* ignore */
    }
  },
}

export function createAuthStore(opts: AuthStoreOptions = {}): AuthStore {
  const key = opts.storageKey ?? 'owletly.session'
  const persist = opts.persist ?? true
  const skew = opts.skewMs ?? 30_000
  const now = opts.now ?? (() => Date.now())
  const listeners = new Set<() => void>()
  let session: Session | null = null

  const toSession = (token: string): Session | null => {
    const claims = decodeJwt(token)
    if (!claims) return null
    return { token, claims, expiresAt: typeof claims.exp === 'number' ? claims.exp * 1000 : null }
  }
  const endsAt = (s: Session) => (s.expiresAt === null ? null : s.expiresAt - skew)
  const expired = (s: Session) => {
    const end = endsAt(s)
    return end !== null && end <= now()
  }
  const emit = () => listeners.forEach((l) => l())

  if (persist) {
    const stored = storage.get(key)
    const s = stored ? toSession(stored) : null
    if (s && !expired(s)) session = s
    else if (stored) storage.remove(key)
  }

  if (persist && typeof window !== 'undefined') {
    window.addEventListener('storage', (e) => {
      if (e.key !== key) return
      const s = e.newValue ? toSession(e.newValue) : null
      session = s && !expired(s) ? s : null
      emit()
    })
  }

  const store: AuthStore = {
    getSession() {
      if (session && expired(session)) {
        session = null
        if (persist) storage.remove(key)
        queueMicrotask(emit)
      }
      return session
    },
    getToken() {
      return store.getSession()?.token ?? null
    },
    setToken(token) {
      session = toSession(token)
      if (persist) {
        if (session) storage.set(key, token)
        else storage.remove(key)
      }
      emit()
      return session
    },
    clear() {
      if (!session && !(persist && storage.get(key))) return
      session = null
      if (persist) storage.remove(key)
      emit()
    },
    subscribe(listener) {
      listeners.add(listener)
      return () => listeners.delete(listener)
    },
    endsAt,
  }
  return store
}

export function hasRole(session: Session | null, ...roles: string[]): boolean {
  const mine = session?.claims.roles ?? []
  return roles.some((r) => mine.includes(r))
}
