import { ProblemError, decodeJwt, describeError, identity, type AuthResult, type OwletlyClient, type RequestOptions } from '@owletly/sdk'

/**
 * Operator sign-in (founders A-13, kb/runbooks/alpha.md §4): password, then two-step login. owletly-core admits an
 * operator's session to /ops/v1 only once it passed two-step login (OWLETLY_OPERATOR_MFA=required, the prod default);
 * an operator without it set up enrols right after the password, before the session is stored in the ops origin.
 */

export const BUILD = import.meta.env.VITE_OWLETLY_BUILD || 'dev'

/** Request options that carry a session the ops app has not stored yet (a 401 then signs nobody out). */
export const withToken = (token: string): Pick<RequestOptions, 'auth' | 'headers'> => ({ auth: false, headers: { Authorization: `Bearer ${token}` } })

/** The session token is an operator's (JWT claim `pa`, contract §10). */
export const isOperatorToken = (token: string | undefined | null): boolean => Boolean(token && decodeJwt(token)?.pa)

/** Whether an operator session must still set up two-step login before ops opens (GET /v1/identity/me). */
export async function needsEnrolment(c: OwletlyClient, token: string): Promise<boolean> {
  const me = await identity.me(c, withToken(token))
  return Boolean(me.operator_mfa_required)
}

/** What a sign-in, a second-step or a set-up problem means for an operator. */
export function opsSignInMessage(err: unknown): string | null {
  if (!err) return null
  if (!(err instanceof ProblemError)) return describeError(err)
  if (err.code === 'invalid_code') return 'That code did not work. Use the newest code in the app, and check that your phone’s clock is right.'
  if (err.code === 'mfa_challenge_expired') return 'The sign-in took longer than 5 minutes. Enter your password again.'
  if (err.code === 'network_not_allowed') return 'Ops is not reachable from this network (OWLETLY_OPS_ALLOWED_CIDRS).'
  if (err.status === 401) return 'That email and password do not match.'
  if (err.status === 429) return 'Too many attempts. Wait a minute, then try again.'
  if (err.status === 0) return 'Could not reach the Owletly API on this network.'
  if (err.status >= 500) return 'The Owletly API (owletly-core) is not answering (5xx). Check the API process and try again.'
  return describeError(err)
}

export type { AuthResult }
