/**
 * The connect decisions left with a person (alpha Phase 2), as ops reads them:
 *
 *  - "assist me" requests (P2k, NEW-22): connect.list_assist_requests (ids, platform, status, times; no shop or
 *    message: that is the workspace's data) and connect.handle_assist_request {request_id, status, note};
 *  - dismissal requests (NEW-33): an owner's dismissal of a failed import the channel may already have paid out is
 *    recorded as a request (audit `connect.order.dismiss_requested`, its link carries dismiss_requested_*); ops decides
 *    with connect.dismiss_import (audit `connect.order.import_dismissed`). There is no cross-workspace read of open
 *    requests, so the queue is the requests with no later dismissal of the same order link;
 *  - account moves (NEW-35): audit `connect.connection.account_move_allowed` and `connect.connection.account_moved`;
 *  - settlements (P2h): audit `connect.settlement.booked` and `connect.reconciliation.{accept,ignore,retry}`.
 *
 * Pure helpers over the audit entries (GET /ops/v1/audit?action=<prefix>, platform-wide, not a workspace read).
 */
import type { AuditEntry } from '@owletly/sdk/modules/ops'
import { formatMoney } from '@owletly/ui'

type Obj = Record<string, unknown>
const isObj = (v: unknown): v is Obj => typeof v === 'object' && v !== null && !Array.isArray(v)
const s = (v: unknown): string => (typeof v === 'string' ? v : '')
const n = (v: unknown): number | null => (typeof v === 'number' ? v : null)

export interface AssistRow {
  id: string
  tenant_id: string
  platform: string
  status: 'open' | 'in_progress' | 'done' | 'cancelled' | string
  created_at: string
  updated_at: string
}

export const ASSIST_LOOK: Record<string, { label: string; tone: 'degraded' | 'info' | 'ok' | 'neutral' }> = {
  open: { label: 'Waiting', tone: 'degraded' },
  in_progress: { label: 'In progress', tone: 'info' },
  done: { label: 'Done', tone: 'ok' },
  cancelled: { label: 'Cancelled', tone: 'neutral' },
}

/** What an operator may move a request to from its status (the server refuses other moves). */
export const ASSIST_NEXT: Record<string, Array<'in_progress' | 'done' | 'cancelled'>> = {
  open: ['in_progress', 'done', 'cancelled'],
  in_progress: ['done', 'cancelled'],
}

const actorOf = (e: AuditEntry): string => e.actor?.name || e.actor?.id || e.actor?.type || 'unknown'

export interface DismissRequest {
  order_link_id: string
  tenant_id: string
  connection_id: string
  external_order_id: string
  reason: string
  at: string
  by: string
}

/** Requests still waiting: the newest request per order link with no dismissal recorded after it. */
export function dismissRequests(requested: readonly AuditEntry[], dismissed: readonly AuditEntry[]): DismissRequest[] {
  const doneAt = new Map<string, string>()
  for (const d of dismissed) if (d.resource_id && (doneAt.get(d.resource_id) ?? '') < d.at) doneAt.set(d.resource_id, d.at)
  const seen = new Set<string>()
  const out: DismissRequest[] = []
  for (const e of [...requested].sort((a, b) => b.at.localeCompare(a.at))) {
    if (!e.resource_id || !e.tenant_id || seen.has(e.resource_id)) continue
    seen.add(e.resource_id)
    if ((doneAt.get(e.resource_id) ?? '') >= e.at) continue
    const after = isObj(e.after) ? e.after : {}
    out.push({
      order_link_id: e.resource_id,
      tenant_id: e.tenant_id,
      connection_id: s(after.connection_id),
      external_order_id: s(after.external_order_id),
      reason: s(after.reason),
      at: e.at,
      by: actorOf(e),
    })
  }
  return out
}

export interface MoveEntry {
  id: string
  kind: 'allowed' | 'moved'
  tenant_id: string | null
  connection_id: string
  at: string
  actor: string
  until: string | null
  reason: string
  from: string | null
  to: string | null
}

/** Account-move windows opened and moves made, newest first. */
export function accountMoves(entries: readonly AuditEntry[]): MoveEntry[] {
  return entries
    .filter((e) => e.action === 'connect.connection.account_move_allowed' || e.action === 'connect.connection.account_moved')
    .sort((a, b) => b.at.localeCompare(a.at))
    .map((e) => {
      const after = isObj(e.after) ? e.after : {}
      const before = isObj(e.before) ? e.before : {}
      const allowed = e.action.endsWith('account_move_allowed')
      return {
        id: e.id,
        kind: allowed ? ('allowed' as const) : ('moved' as const),
        tenant_id: e.tenant_id,
        connection_id: e.resource_id,
        at: e.at,
        actor: actorOf(e),
        until: allowed ? s(after.until) || null : null,
        reason: allowed ? s(after.reason) : '',
        from: allowed ? s(after.account) || null : s(before.account) || null,
        to: allowed ? null : s(after.account) || null,
      }
    })
}

export interface SettlementEvent {
  id: string
  tenant_id: string | null
  at: string
  actor: string
  summary: string
  detail: string
}

const RECON_VERB: Record<string, string> = { accept: 'accepted as reported', ignore: 'ignored', retry: 'matched on retry' }

/**
 * Settlement bookings and reconciliation decisions in one list, newest first. Amounts are in the settlement's minor
 * units; the audit entry does not carry the currency, so they read as plain numbers with two decimals.
 */
export function settlementActivity(booked: readonly AuditEntry[], decided: readonly AuditEntry[]): SettlementEvent[] {
  const out: SettlementEvent[] = []
  for (const e of booked) {
    if (e.action !== 'connect.settlement.booked') continue
    const a = isObj(e.after) ? e.after : {}
    const orders = n(a.orders) ?? 0
    const net = n(a.net_minor)
    const kept = n(a.fees_kept_on_refunds_minor) ?? 0
    out.push({
      id: e.id,
      tenant_id: e.tenant_id,
      at: e.at,
      actor: actorOf(e),
      summary: `Settlement ${s(a.settlement_id) || e.resource_id} booked: ${orders} ${orders === 1 ? 'order' : 'orders'}`,
      detail: [net !== null ? `net ${minorPlain(net)}` : '', n(a.fees_minor) ? `fees ${minorPlain(n(a.fees_minor)!)}` : '', kept ? `fees kept on refunds ${minorPlain(kept)} (expense)` : '']
        .filter(Boolean)
        .join(' · '),
    })
  }
  for (const e of decided) {
    const verb = e.action.split('.').pop() ?? ''
    if (!RECON_VERB[verb]) continue
    const a = isObj(e.after) ? e.after : {}
    const b = isObj(e.before) ? e.before : {}
    out.push({
      id: e.id,
      tenant_id: e.tenant_id,
      at: e.at,
      actor: actorOf(e),
      summary: `Reconciliation item ${RECON_VERB[verb]}${s(b.reason) ? ` (${s(b.reason).replace(/_/g, ' ')})` : ''}`,
      detail: s(a.note),
    })
  }
  return out.sort((x, y) => y.at.localeCompare(x.at))
}

/** 12345 → "123.45" (a settlement amount without its currency). */
export function minorPlain(minor: number): string {
  return formatMoney(minor, { currency: 'USD', symbol: false, grouping: 'international' })
}
