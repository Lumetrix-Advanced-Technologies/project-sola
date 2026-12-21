import type { OwletlyClient } from '@owletly/sdk'

/**
 * Sign-in against identity's real public route. `identity.login` in @owletly/sdk posts to
 * /public/v1/identity/login and reads `token`, but owletly-core serves POST /public/v1/identity/auth/login
 * and answers `access_token` (reported to the identity team). This keeps ops working either way: when
 * the SDK is fixed, `token` or `access_token` are both accepted.
 */
export interface SignInResult {
  token: string
  expiresAt: string | null
  user: { id: string; email: string; name: string; is_platform_admin?: boolean } | null
}

interface RawLogin {
  token?: string
  access_token?: string
  expires_at?: string
  user?: SignInResult['user']
}

export async function signIn(client: OwletlyClient, input: { email: string; password: string }): Promise<SignInResult> {
  const res = await client.post<RawLogin>('/public/v1/identity/auth/login', input, { auth: false })
  const token = res.access_token ?? res.token ?? ''
  return { token, expiresAt: res.expires_at ?? null, user: res.user ?? null }
}
