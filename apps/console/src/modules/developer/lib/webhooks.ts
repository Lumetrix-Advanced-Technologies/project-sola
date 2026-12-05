import type { DeliveryStatus, WebhookDelivery, WebhookEndpoint, WebhookEventType, WebhookGroup } from '@owletly/sdk/modules/developer'
import type { HealthStatus, Tone } from '@owletly/ui'

/** Event groups in the order the picker shows them, in the owner's words. */
export const GROUPS: { id: WebhookGroup; label: string; blurb: string }[] = [
  { id: 'orders', label: 'Orders', blurb: 'Created, confirmed, dispatched, delivered, refused, returned, cancelled.' },
  { id: 'returns', label: 'Returns', blurb: 'Requested, received, refunded.' },
  { id: 'stock', label: 'Stock', blurb: 'Products, low stock, stock moves, purchase orders received.' },
  { id: 'payments', label: 'Payments', blurb: 'Captured, failed, refunded, settlements, disputes.' },
  { id: 'connect', label: 'Channels', blurb: 'Connected stores and marketplaces: imported orders, payouts, paused listings.' },
  { id: 'inbox', label: 'Inbox', blurb: 'Conversations started, waiting for a person, closed.' },
]

export const groupLabel = (g: string) => GROUPS.find((x) => x.id === g)?.label ?? g

/** Event types grouped in picker order; unknown groups (a newer server) go last. */
export function groupEvents(types: readonly WebhookEventType[]): { id: string; label: string; blurb: string; types: WebhookEventType[] }[] {
  const known = GROUPS.map((g) => ({ ...g, types: types.filter((t) => t.group === g.id) }))
  const others = [...new Set(types.map((t) => t.group).filter((g) => !GROUPS.some((x) => x.id === g)))].map((g) => ({
    id: g,
    label: g,
    blurb: '',
    types: types.filter((t) => t.group === g),
  }))
  return [...known, ...others].filter((g) => g.types.length > 0)
}

/** Picker search: type name, description or group. */
export function matchEvent(t: WebhookEventType, q: string): boolean {
  const s = q.trim().toLowerCase()
  if (!s) return true
  return t.type.toLowerCase().includes(s) || t.description.toLowerCase().includes(s) || groupLabel(t.group).toLowerCase().includes(s)
}

/** Selection state of a group's checkbox. */
export function groupState(types: readonly WebhookEventType[], selected: ReadonlySet<string>): 'all' | 'some' | 'none' {
  const n = types.filter((t) => selected.has(t.type)).length
  return n === 0 ? 'none' : n === types.length ? 'all' : 'some'
}

export interface EndpointState {
  pill: HealthStatus
  label: string
  /** One sentence for the banner / tooltip. */
  detail: string
  disabled: boolean
}

/** What an endpoint is doing now, honestly: delivering, failing, switched off by the owner, stopped after failures or by owletly. */
export function endpointState(e: Pick<WebhookEndpoint, 'status' | 'disabled_reason' | 'consecutive_failures' | 'notice' | 'last_error'>): EndpointState {
  if (e.status === 'disabled') {
    if (e.disabled_reason === 'failures')
      return {
        pill: 'down',
        label: 'Stopped after failures',
        detail:
          e.notice ||
          'owletly stopped sending because your receiver kept failing. Fix it, then switch the endpoint on again; failed deliveries can be sent again.',
        disabled: true,
      }
    if (e.disabled_reason === 'ops')
      return { pill: 'down', label: 'Stopped by owletly', detail: e.notice || 'The owletly team stopped this endpoint. Contact owletly support before switching it on.', disabled: true }
    return { pill: 'neutral', label: 'Off', detail: 'You switched this endpoint off. Nothing is sent until you switch it on.', disabled: true }
  }
  if (e.consecutive_failures > 0)
    return {
      pill: 'degraded',
      label: `Failing (${e.consecutive_failures} in a row)`,
      detail: `The last ${e.consecutive_failures === 1 ? 'attempt' : `${e.consecutive_failures} attempts`} failed${e.last_error ? `: ${e.last_error}` : ''}. owletly keeps retrying.`,
      disabled: false,
    }
  return { pill: 'ok', label: 'Active', detail: 'Delivering events.', disabled: false }
}

export const DELIVERY_STATUS: Record<DeliveryStatus, { label: string; tone: Tone }> = {
  pending: { label: 'Waiting', tone: 'info' },
  succeeded: { label: 'Delivered', tone: 'ok' },
  failed: { label: 'Failed', tone: 'down' },
  cancelled: { label: 'Cancelled', tone: 'neutral' },
}

/** "Retrying" reads better than "Waiting" once an attempt has failed. */
export function deliveryLabel(d: Pick<WebhookDelivery, 'status' | 'attempts'>): { label: string; tone: Tone } {
  if (d.status === 'pending' && d.attempts > 0) return { label: 'Retrying', tone: 'degraded' }
  return DELIVERY_STATUS[d.status] ?? { label: d.status, tone: 'neutral' }
}

export const TRIGGER_LABEL: Record<WebhookDelivery['trigger'], string> = { event: 'Event', replay: 'Sent again', test: 'Test' }

/** Host and the rest of an endpoint URL, for a two-weight display. */
export function splitUrl(url: string): { host: string; rest: string } {
  try {
    const u = new URL(url)
    return { host: u.host, rest: `${u.pathname === '/' ? '' : u.pathname}${u.search}` }
  } catch {
    return { host: url, rest: '' }
  }
}

/**
 * Client-side URL check before the API's SSRF guard (which stays authoritative). Live: public https only. Test mode
 * (simulator) also accepts http and local addresses, so a receiver on the owner's own computer works.
 */
export function endpointUrlError(raw: string, mode: 'simulator' | 'live' | undefined): string | null {
  const v = raw.trim()
  if (!v) return 'Enter the address owletly should send events to.'
  let u: URL
  try {
    u = new URL(v)
  } catch {
    return 'That is not a full web address. It starts with https://'
  }
  if (u.protocol !== 'https:' && u.protocol !== 'http:') return 'The address must start with https://'
  if (u.username || u.password) return 'Leave the user name and password out of the address.'
  if (u.protocol === 'http:' && mode !== 'simulator') return 'owletly sends events to https addresses only.'
  return null
}

/** Status code + timing for the log: "200 · 84 ms", "no answer". */
export function responseText(d: Pick<WebhookDelivery, 'response_status' | 'response_ms' | 'attempts'>): string {
  if (!d.attempts) return 'Not sent yet'
  const code = d.response_status ? String(d.response_status) : 'No answer'
  return d.response_ms !== undefined && d.response_ms !== null ? `${code} · ${d.response_ms} ms` : code
}
