import type { HealthStatus as PillStatus } from '@owletly/ui'
import type { Connection, SyncRun } from '@owletly/sdk/modules/connect'

/** The five states an owner sees on a connected channel (plus disconnected for old ones). */
export type ChannelHealthKey = 'ok' | 'lagging' | 'error' | 'rate_limited' | 'paused' | 'disconnected'

export interface ChannelHealth {
  key: ChannelHealthKey
  label: string
  /** StatusPill tone. */
  pill: PillStatus
  /** One sentence: why, and what to do. */
  detail: string
}

/** Why a connection needs the owner to reconnect it (null: it does not). */
export type ReconnectWhy = 'access' | 'uninstalled' | 'failures'

/**
 * An errored connection comes back only through an in-place reconnect (`POST /connections/{id}/reconnect`): the
 * platform refused the credentials, the app was removed on the platform, or too many syncs failed in a row. The
 * reconnect renews the credentials and brings it back to active; links, settings, orders and contacts stay.
 */
export function reconnectWhy(c: Pick<Connection, 'status' | 'last_error_code'>): ReconnectWhy | null {
  if (c.status !== 'error') return null
  switch (c.last_error_code) {
    case 'reconnect_required':
    case 'channel_unauthorized':
      return 'access'
    case 'app_uninstalled':
      return 'uninstalled'
    default:
      return 'failures'
  }
}

/** No successful sync for this long on a syncing connection reads as lagging even when nothing failed. */
export const LAG_WARN_SECONDS = 6 * 3600

const syncing = (c: Connection) => Object.values(c.settings?.sync ?? {}).some(Boolean)

/**
 * Health of a connection from the API's own verdict (`health.status`: ok | degraded | down | paused) and its counters.
 * Degraded splits into rate-limited (the platform asked owletly to slow down) and lagging (failures or a long gap).
 */
export function channelHealth(c: Connection, now: Date = new Date()): ChannelHealth {
  const h = c.health
  if (c.status === 'disconnected') return { key: 'disconnected', label: 'Disconnected', pill: 'neutral', detail: 'This channel is disconnected. Its orders and payouts stay in owletly.' }
  if (c.ops_killed) {
    return {
      key: 'paused',
      label: 'Paused by owletly',
      pill: 'neutral',
      detail: 'The owletly operations team paused this connection. Nothing syncs until they resume it; nothing is lost.',
    }
  }
  if (c.status === 'paused' || h?.status === 'paused') {
    return { key: 'paused', label: 'Paused', pill: 'neutral', detail: c.pause_reason ? `Paused: ${c.pause_reason}. Resume it to sync again.` : 'Paused. Nothing syncs until you resume it.' }
  }
  if (c.status === 'error' || h?.status === 'down') {
    const why = reconnectWhy(c)
    return {
      key: 'error',
      label: why === 'access' || why === 'uninstalled' ? 'Reconnect needed' : 'Error',
      pill: 'down',
      detail:
        why === 'access'
          ? 'The platform no longer accepts owletly’s access. Reconnect it: you approve owletly again and nothing is lost.'
          : why === 'uninstalled'
            ? 'owletly was removed on the platform. Reconnect it to sync again: listings, settings and orders are kept.'
            : why === 'failures'
              ? `Syncing stopped${c.last_error ? `: ${c.last_error}` : ' after repeated failures'}. Reconnect it to start again; nothing is lost.`
              : c.last_error
                ? `Syncing stopped: ${c.last_error}`
                : 'Syncing stopped after repeated failures. Try “Sync now”; if it fails again, reconnect.',
    }
  }
  const until = h?.rate_limited_until ?? c.rate_limited_until
  if (h?.rate_limited || (until && new Date(until).getTime() > now.getTime())) {
    return {
      key: 'rate_limited',
      label: 'Rate-limited',
      pill: 'degraded',
      detail: 'The platform asked owletly to slow down. Syncing resumes by itself; nothing is lost.',
    }
  }
  if (h?.status === 'degraded') {
    const why =
      (h.consecutive_failures ?? 0) > 0
        ? `The last ${h.consecutive_failures === 1 ? 'sync' : `${h.consecutive_failures} syncs`} failed.`
        : h.dead_webhooks > 0
          ? `${h.dead_webhooks} platform ${h.dead_webhooks === 1 ? 'update' : 'updates'} could not be processed.`
          : `${Math.round(h.error_rate * 100)}% of syncs failed in the last 24 hours.`
    return { key: 'lagging', label: 'Lagging', pill: 'degraded', detail: `${why} owletly keeps retrying.` }
  }
  if (syncing(c) && h?.lag_seconds !== undefined && h.lag_seconds > LAG_WARN_SECONDS) {
    return { key: 'lagging', label: 'Lagging', pill: 'degraded', detail: `No successful sync for ${formatDuration(h.lag_seconds)}.` }
  }
  return { key: 'ok', label: 'Healthy', pill: 'ok', detail: 'Syncing normally.' }
}

/** "45 s", "12 min", "3 h", "2 days". */
export function formatDuration(seconds: number): string {
  const s = Math.max(0, Math.round(seconds))
  if (s < 60) return `${s} s`
  const m = Math.round(s / 60)
  if (m < 60) return `${m} min`
  const h = Math.round(m / 60)
  if (h < 48) return `${h} h`
  const d = Math.round(h / 24)
  return `${d} days`
}

/** Sort key: what needs the owner first (error, rate-limited, lagging, paused, ok). */
export const HEALTH_RANK: Record<ChannelHealthKey, number> = { error: 0, rate_limited: 1, lagging: 2, paused: 3, ok: 4, disconnected: 5 }

// ── sync runs ────────────────────────────────────────────────────────────────────────────────

export const RUN_KIND_LABEL: Record<SyncRun['kind'], string> = {
  orders_pull: 'Orders imported',
  inventory_push: 'Stock pushed',
  catalog_pull: 'Listings read',
  catalog_push: 'Products published',
  payouts_pull: 'Payouts read',
  webhook: 'Platform update processed',
  fulfillment_push: 'Tracking sent',
  token_refresh: 'Access renewed',
}

export const RUN_STATUS: Record<SyncRun['status'], { label: string; pill: PillStatus }> = {
  running: { label: 'Running', pill: 'info' },
  succeeded: { label: 'Succeeded', pill: 'ok' },
  partial: { label: 'Partly failed', pill: 'degraded' },
  failed: { label: 'Failed', pill: 'down' },
  rate_limited: { label: 'Rate-limited', pill: 'degraded' },
  skipped: { label: 'Skipped', pill: 'neutral' },
}

/**
 * The stream a run can be replayed through ("Run again" queues that stream with Sync now). Webhooks, tracking pushes
 * and token renewals are not replayable from the console (operators replay webhooks from ops).
 */
export function replayStream(kind: SyncRun['kind']): 'orders' | 'inventory' | 'catalog' | 'payouts' | null {
  switch (kind) {
    case 'orders_pull':
      return 'orders'
    case 'inventory_push':
      return 'inventory'
    case 'catalog_pull':
    case 'catalog_push':
      return 'catalog'
    case 'payouts_pull':
      return 'payouts'
    default:
      return null
  }
}

export function canReplay(run: Pick<SyncRun, 'kind' | 'status'>): boolean {
  return replayStream(run.kind) !== null && (run.status === 'failed' || run.status === 'partial' || run.status === 'rate_limited')
}
