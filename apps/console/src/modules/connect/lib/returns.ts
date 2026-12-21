import { parseConnectReturn, type ConnectReturn } from '@owletly/sdk/modules/connect'
import { parseMetaReturn, type MetaReturn } from '@owletly/sdk/modules/connectMeta'

/**
 * Where the platforms send the owner back after consent. The API accepts any console path (`return_path`); these two
 * are the ones this module passes, and both render the Apps & channels home.
 *  - commerce platforms: `/apps?connect=connected&platform=…&connection=<id>` or `?connect=error&platform=…&code=…`
 *  - an approval that came back to another browser than the one that started it (no binding cookie):
 *    `?connect=confirm&platform=…&confirm=<token>` — nothing is connected until the starter confirms (ConsentConfirmDialog)
 *  - Meta (simulator TEST page): `/apps/channels?meta=<kind>&state=…&code=…` (+ WhatsApp ids)
 */
export const RETURN_PATH = '/apps'
export const META_RETURN_PATH = '/apps/channels'

/** Leaving the console for a consent page. A seam so tests can watch it instead of navigating. */
export const browser = {
  go(url: string) {
    window.location.assign(url)
  },
}

/** The consent page must be one owletly handed out: http(s) only, never javascript: or data:. */
export function safeConsentUrl(raw: string | undefined): string | null {
  if (!raw) return null
  try {
    const u = new URL(raw, window.location.origin)
    return u.protocol === 'https:' || u.protocol === 'http:' ? u.href : null
  } catch {
    return null
  }
}

export interface ReturnParams {
  connect: ConnectReturn
  meta: MetaReturn
}

export function readReturn(search: string): ReturnParams {
  return { connect: parseConnectReturn(search), meta: parseMetaReturn(search) }
}

/** The query string without the consent round trip's parameters (so a refresh does not replay them). */
export function stripReturn(search: string): string {
  const q = new URLSearchParams(search.startsWith('?') ? search.slice(1) : search)
  for (const k of ['connect', 'platform', 'connection', 'code', 'confirm', 'meta', 'state', 'error', 'error_description', 'waba_id', 'phone_number_id', 'business_id']) q.delete(k)
  const s = q.toString()
  return s ? `?${s}` : ''
}

/** Where an in-place reconnect comes back: the connection's own page (a refusal without the connection id lands there too). */
export const reconnectReturnPath = (connectionId: string) => `/apps/connections/${encodeURIComponent(connectionId)}`
