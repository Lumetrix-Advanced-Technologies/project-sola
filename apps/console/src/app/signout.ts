/**
 * Why the console signed someone out, for the sign-in page to say (kept for this tab only). Set when an authenticated
 * request answers 401 `access_not_allowlisted`: the person was taken off the alpha's access list (A-14) and their
 * session ends within a minute (kb/runbooks/alpha.md §5).
 */
const KEY = 'owletly.console.signed-out'

export type SignOutReason = 'access_not_allowlisted'

export function setSignOutReason(code: string | undefined): void {
  if (code !== 'access_not_allowlisted') return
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
    return v === 'access_not_allowlisted' ? v : null
  } catch {
    return null
  }
}
