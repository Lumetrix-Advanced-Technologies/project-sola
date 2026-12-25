/**
 * Why the console signed someone out, for the sign-in page to say (kept for this tab only). Set when an authenticated
 * request answers 401 `access_not_allowlisted`: the person was taken off the alpha's access list (A-14) and their
 * session ends within a minute (kb/runbooks/alpha.md §5). Set to `tenant_suspended` when the person chose to sign in
 * again from a workspace suspended while they were signed in (BUG-0438): only a new sign-in tells its owner where to pay.
 * Set to `till_session_expired` by the POS app when a till's sign-in ran out (BUG-1333): its sales wait on the till until
 * the cashier signs in again.
 */
const KEY = 'owletly.console.signed-out'

export type SignOutReason = 'access_not_allowlisted' | 'tenant_suspended' | 'till_session_expired'

const REASONS: readonly string[] = ['access_not_allowlisted', 'tenant_suspended', 'till_session_expired'] satisfies SignOutReason[]

const isReason = (v: string | null | undefined): v is SignOutReason => typeof v === 'string' && REASONS.includes(v)

export function setSignOutReason(code: string | undefined): void {
  if (!isReason(code)) return
  try {
    window.sessionStorage.setItem(KEY, code)
  } catch {
    // storage blocked: the sign-in page shows no reason
  }
}

/** Reads the reason once (it describes the last sign-out only). */
export function takeSignOutReason(): SignOutReason | null {
  try {
    const v = window.sessionStorage.getItem(KEY)
    window.sessionStorage.removeItem(KEY)
    return isReason(v) ? v : null
  } catch {
    return null
  }
}
