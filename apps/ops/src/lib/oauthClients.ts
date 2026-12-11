/**
 * Applications registered for AI-assistant sign-in (P2q, NEW-27; identity oauth.go `oauthClientView`), as the ops
 * action identity.oauth_clients returns them ({clients: [...]}). Pure helpers.
 */

export interface OAuthClientView {
  client_id: string
  kind: 'dynamic' | 'metadata_document' | string
  client_name: string
  client_uri?: string
  redirect_uris: string[]
  token_endpoint_auth_method: string
  created_at: string
  last_used_at?: string
  blocked_at?: string
  blocked_reason?: string
  /** Workspaces with an active grant (an unrevoked assistant key). */
  active_grants: number
}

type Obj = Record<string, unknown>
const isObj = (v: unknown): v is Obj => typeof v === 'object' && v !== null && !Array.isArray(v)

/** The action's clients: blocked ones first, then by how many workspaces use them. */
export function oauthClients(result: unknown): OAuthClientView[] {
  const list = isObj(result) && Array.isArray(result.clients) ? result.clients : []
  return list
    .filter(isObj)
    .map((c) => ({
      ...(c as unknown as OAuthClientView),
      redirect_uris: Array.isArray(c.redirect_uris) ? c.redirect_uris.filter((u): u is string => typeof u === 'string') : [],
      active_grants: typeof c.active_grants === 'number' ? c.active_grants : 0,
    }))
    .filter((c) => typeof c.client_id === 'string' && c.client_id !== '')
    .sort((a, b) => Number(Boolean(b.blocked_at)) - Number(Boolean(a.blocked_at)) || b.active_grants - a.active_grants || a.client_id.localeCompare(b.client_id))
}

/** The hosts an application sends people back to (never the full URL: a path can carry the client's own state). */
export function redirectHosts(uris: readonly string[]): string[] {
  const out = new Set<string>()
  for (const u of uris) {
    try {
      const url = new URL(u)
      out.add(url.protocol === 'http:' || url.protocol === 'https:' ? url.host : `${url.protocol}//`)
    } catch {
      out.add('invalid address')
    }
  }
  return [...out]
}
