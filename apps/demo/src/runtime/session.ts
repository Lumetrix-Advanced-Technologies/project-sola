import type { DemoClaims } from '../fixtures'

/** How long a demo session lasts before the app would ask to sign in again (it signs in again by itself). */
export const DEMO_SESSION_DAYS = 30

function b64url(text: string): string {
  const bytes = new TextEncoder().encode(text)
  let bin = ''
  for (const b of bytes) bin += String.fromCharCode(b)
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}

/**
 * The demo's session token: a JWT-shaped string with the recorded claims and NO signature (alg "none", signature
 * "demo"). The apps only decode a token (they never verify one; owletly-core does), and the mock layer never checks
 * it, so it signs the demo owner or operator in without any password; no real server would accept it.
 */
export function fakeJwt(claims: DemoClaims, now: number = Date.now()): string {
  const iat = Math.floor(now / 1000)
  const payload = { ...claims, iss: 'owletly-demo', iat, exp: iat + DEMO_SESSION_DAYS * 86_400 }
  return `${b64url(JSON.stringify({ alg: 'none', typ: 'JWT' }))}.${b64url(JSON.stringify(payload))}.demo`
}
