import { useEffect } from 'react'
import { identity, type AuthStore, type OwletlyClient, type Session } from '@owletly/sdk'
import { useAuthStore, useOwletlyClient } from '@owletly/sdk/react'
import { useOnline } from './online'

/**
 * The till's sign-in (BUG-1333). The console's session is a token that expires after identity's session_ttl_hours (12
 * by default) with no refresh, and an expired token signed the cashier out mid-shift: the queue survived, but the till
 * went to the sign-in page, offline too.
 *
 *   - While online the till renews its token once a tenth of its life has passed (hourly for 12 hours), through
 *     identity's switch-tenant to its own workspace — the server re-checks the member as it does at every switch
 *     (disabled, taken off the workspace, the access list) — so a till that is online now and then keeps its sign-in,
 *     and one that goes offline has nearly the whole session ahead of it.
 *   - A sign-in that lapsed while the till was offline does not stop it: the till keeps selling into its queue (nothing
 *     it does offline needs the token) and says so, for up to LAPSED_GRACE_MS after the expiry; online again, the
 *     sign-in page says why and the queue is sent once the cashier signs in again.
 *
 * The mark is the end of the last session the till ran under (localStorage, this device): the moment the auth store
 * stops counting it as signed in (AuthStore.endsAt, its expiry less the store's skew — 30 s before `exp`), which is when
 * the store drops it on the next read. A session that ends before the mark was signed out, not lapsed, so an explicit
 * sign-out always ends at the sign-in page; one the store drops at the mark ran out.
 */

const MARK = 'owletly.pos.session-expires'

/** How long after its sign-in lapsed a till keeps selling offline at most (the server's default max_offline_hours). */
export const LAPSED_GRACE_MS = 72 * 60 * 60 * 1000
const MAX_OFFLINE = 'owletly.pos.max-offline-hours'

/** Notes the register's max_offline_hours from a catalogue sync: the lapse grace never outlasts what the server accepts. */
export function noteMaxOfflineHours(hours: number | undefined): void {
  try {
    if (hours && hours > 0) window.localStorage.setItem(MAX_OFFLINE, String(hours))
    else window.localStorage.removeItem(MAX_OFFLINE)
  } catch {
    // storage blocked: the default grace applies
  }
}

/** The lapse grace: the smaller of LAPSED_GRACE_MS and the register's max_offline_hours, when a sync noted one. */
export function lapsedGraceMs(): number {
  try {
    const h = Number(window.localStorage.getItem(MAX_OFFLINE))
    return Number.isFinite(h) && h > 0 ? Math.min(LAPSED_GRACE_MS, h * 60 * 60 * 1000) : LAPSED_GRACE_MS
  } catch {
    return LAPSED_GRACE_MS
  }
}

/** Whether the session is due a renewal: a tenth of its life has passed and it has not expired. */
export function renewDue(s: Session, now: number): boolean {
  if (s.expiresAt === null || !s.claims.tid || now >= s.expiresAt) return false
  const issued = typeof s.claims.iat === 'number' ? s.claims.iat * 1000 : now
  const life = s.expiresAt - issued
  return life > 0 && now - issued >= life / 10
}

/** Renews the till's session when it is due; false when it was not due or could not be renewed (offline, refused). */
export async function renewTillSignIn(client: OwletlyClient, auth: AuthStore, now = Date.now()): Promise<boolean> {
  const s = auth.getSession()
  if (!s?.claims.tid || !renewDue(s, now)) return false
  try {
    const res = await identity.switchTenant(client, s.claims.tid)
    if (!res.access_token || auth.getSession()?.claims.sub !== s.claims.sub) return false // someone else signed in meanwhile
    return auth.setToken(res.access_token) !== null
  } catch {
    return false // the current token runs to its expiry; a refusal (401) signs the member out as anywhere in the console
  }
}

/** When the store stops counting the session as signed in (its expiry, for a store that does not say). */
function sessionEnd(auth: AuthStore, s: Session): number | null {
  return auth.endsAt ? auth.endsAt(s) : s.expiresAt
}

/** Remembers the end of the session the till runs under. */
export function markTillSession(auth: AuthStore, s: Session | null): void {
  const end = s ? sessionEnd(auth, s) : null
  if (!end) return
  try {
    window.localStorage.setItem(MARK, String(end))
  } catch {
    // storage blocked: a lapse is a sign-out
  }
}

/** Whether the till's sign-in lapsed (expired, not signed out) less than lapsedGraceMs() ago. */
export function tillSignInLapsed(now = Date.now()): boolean {
  try {
    const exp = Number(window.localStorage.getItem(MARK))
    return Number.isFinite(exp) && exp > 0 && now >= exp && now < exp + lapsedGraceMs()
  } catch {
    return false
  }
}

/**
 * Forgets the mark whenever the session ends before its end (a sign-out, a 401 of a disabled member), so only a session
 * that ran out is a lapse. The mark is the store's own end, not the token's `exp`: the store drops a session inside its
 * skew window before `exp` (on any render or request then), and that is the session running out (BUG-1333 review). The
 * console's auth store is watched once (app/owletly.ts).
 */
export function watchTillSession(auth: AuthStore, now: () => number = Date.now): () => void {
  return auth.subscribe(() => {
    if (auth.getSession()) return
    try {
      const exp = Number(window.localStorage.getItem(MARK))
      if (exp > 0 && now() < exp) window.localStorage.removeItem(MARK)
    } catch {
      // nothing kept
    }
  })
}

/** Keeps the till's sign-in fresh while it is online: at once, on reconnecting and every `everyMs`. */
export function useKeepTillSignedIn(everyMs = 5 * 60 * 1000): void {
  const client = useOwletlyClient()
  const auth = useAuthStore()
  const online = useOnline()
  useEffect(() => {
    if (!online) return
    void renewTillSignIn(client, auth)
    const timer = setInterval(() => void renewTillSignIn(client, auth), everyMs)
    return () => clearInterval(timer)
  }, [client, auth, online, everyMs])
}
