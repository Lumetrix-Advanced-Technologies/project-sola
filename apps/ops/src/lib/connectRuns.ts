// One connection's sync runs, webhook inbox, dead letters and order imports, as connect's ops read APIs answer them
// (connectReads.ts).
import type { Page } from '@owletly/sdk'
import { type Job } from '@owletly/sdk/modules/ops'
import {
  actorName,
  type Obj,
  bool,
  dataOf,
  isObj,
  nextCursor,
  num,
  objArr,
  optStr,
  str,
} from './connectJson'
import { type Tone } from './connectReads'

// ───────────────────────────── sync runs ─────────────────────────────

export interface RunItemError {
  ref: string | null
  code: string
  message: string | null
}

export interface SyncRunView {
  id: string
  kind: string
  trigger: string
  /** running | succeeded | partial | failed | rate_limited | skipped */
  status: string
  items_ok: number
  items_failed: number
  error_code: string | null
  error: string | null
  item_errors: RunItemError[]
  /** The run's other details (topic, external order id, ready_to_ship…), without item_errors and paging bookkeeping. */
  detail: Record<string, string>
  started_at: string
  finished_at: string | null
}

/** Paging bookkeeping of a run, not worth an operator's attention. */
const RUN_DETAIL_HIDDEN = new Set(['item_errors', 'more', 'cursor'])

function scalarDetail(o: unknown): Record<string, string> {
  const out: Record<string, string> = {}
  if (!isObj(o)) return out
  for (const [k, v] of Object.entries(o)) {
    if (RUN_DETAIL_HIDDEN.has(k)) continue
    if (typeof v === 'string' || typeof v === 'number' || typeof v === 'boolean') out[k] = String(v)
  }
  return out
}

export function parseSyncRuns(raw: unknown): Page<SyncRunView> {
  const data = dataOf(raw).map((o) => {
    const d = isObj(o.detail) ? o.detail : {}
    return {
      id: str(o.id),
      kind: str(o.kind),
      trigger: str(o.trigger),
      status: str(o.status),
      items_ok: num(o.items_ok),
      items_failed: num(o.items_failed),
      error_code: optStr(o.error_code),
      error: optStr(o.error),
      item_errors: objArr(d.item_errors).map((e) => ({ ref: optStr(e.ref), code: str(e.code, 'error'), message: optStr(e.message) })),
      detail: scalarDetail(d),
      started_at: str(o.started_at),
      finished_at: optStr(o.finished_at),
    }
  })
  return { data, next_cursor: nextCursor(raw) }
}

export const RUN_KIND_LABEL: Record<string, string> = {
  orders_pull: 'Pull orders',
  inventory_push: 'Push stock',
  catalog_pull: 'Read listings',
  catalog_push: 'Publish products',
  payouts_pull: 'Pull payouts',
  webhook: 'Process webhook',
  fulfillment_push: 'Send tracking or ready to ship',
  token_refresh: 'Renew access token',
}

export const RUN_STATUSES = ['failed', 'partial', 'rate_limited', 'succeeded', 'running', 'skipped'] as const

export const RUN_STATUS_LOOK: Record<string, { label: string; tone: Tone | 'info' }> = {
  succeeded: { label: 'Succeeded', tone: 'ok' },
  partial: { label: 'Partly failed', tone: 'degraded' },
  failed: { label: 'Failed', tone: 'down' },
  rate_limited: { label: 'Rate-limited', tone: 'degraded' },
  running: { label: 'Running', tone: 'info' },
  skipped: { label: 'Skipped', tone: 'neutral' },
}

export const runKindLabel = (k: string) => RUN_KIND_LABEL[k] ?? k.replace(/_/g, ' ')

// ───────────────────────────── webhook inbox ─────────────────────────────

export interface InboxRow {
  id: string
  connection_id: string
  platform: string
  event_id: string
  topic: string
  object_id: string | null
  /** received | processed | ignored | failed | dead */
  status: string
  attempts: number
  error: string | null
  body_retained: boolean
  received_at: string
  processed_at: string | null
  replayable: boolean
  /** connection_disconnected | pending | privacy_body_gone | uninstall_is_final */
  replay_blocked: string | null
}

function inboxRow(o: Obj): InboxRow {
  return {
    id: str(o.id),
    connection_id: str(o.connection_id),
    platform: str(o.platform),
    event_id: str(o.event_id),
    topic: str(o.topic),
    object_id: optStr(o.object_id),
    status: str(o.status),
    attempts: num(o.attempts),
    error: optStr(o.error),
    body_retained: bool(o.body_retained),
    received_at: str(o.received_at),
    processed_at: optStr(o.processed_at),
    replayable: bool(o.replayable),
    replay_blocked: optStr(o.replay_blocked),
  }
}

export function parseInbox(raw: unknown): Page<InboxRow> {
  return { data: dataOf(raw).map(inboxRow), next_cursor: nextCursor(raw) }
}

export const INBOX_STATUSES = ['failed', 'dead', 'ignored', 'received', 'processed'] as const

export const INBOX_STATUS_LOOK: Record<string, { label: string; tone: Tone | 'info' }> = {
  received: { label: 'Waiting', tone: 'info' },
  processed: { label: 'Processed', tone: 'ok' },
  ignored: { label: 'Ignored', tone: 'neutral' },
  failed: { label: 'Failed, retrying', tone: 'degraded' },
  dead: { label: 'Dead', tone: 'down' },
}

/** The webhook topics connect's adapters report (commerce types.go). */
export const WEBHOOK_TOPICS = [
  'order.created',
  'order.updated',
  'order.cancelled',
  'listing.updated',
  'listing.deleted',
  'inventory.updated',
  'payout.created',
  'app.uninstalled',
  'customer.data_request',
  'customer.redact',
  'shop.redact',
] as const

const REPLAY_BLOCKED_TEXT: Record<string, string> = {
  connection_disconnected: 'Its connection is disconnected: Owletly has no access left to pull the object again.',
  pending: 'Not processed yet: a job is on it. Replay once it has finished.',
  privacy_body_gone: 'A privacy webhook whose body is gone (retention window). Ask the platform to send it again.',
  uninstall_is_final: 'An uninstall is final: the owner reconnects instead.',
}

export function replayBlockedText(code: string | null): string {
  if (!code) return 'This webhook cannot be replayed.'
  return REPLAY_BLOCKED_TEXT[code] ?? `This webhook cannot be replayed (${code}).`
}

// ───────────────────────────── dead letters ─────────────────────────────

interface DeadLettersView {
  webhooks: InboxRow[]
  /** More dead webhooks exist than the first page shows. */
  moreWebhooks: boolean
  /** Dead connect.* jobs of this connection (newest first, at most 50). */
  jobs: Job[]
}

export function parseDeadLetters(raw: unknown): DeadLettersView {
  const o = isObj(raw) ? raw : {}
  const hooks = parseInbox(o.webhooks)
  return { webhooks: hooks.data, moreWebhooks: Boolean(hooks.next_cursor), jobs: objArr(o.jobs) as unknown as Job[] }
}

// ───────────────────────────── order imports (order links) ─────────────────────────────

/** One order the channel sent and what became of it (never buyer data). */
export interface OrderLinkView {
  id: string
  external_order_id: string
  /** The channel's order number (#1042), when it has one. */
  external_number: string | null
  /** The owletly order, once imported. */
  order_id: string | null
  /** imported | failed | skipped */
  state: string
  /** Why the import failed ("unlinked_listing: …"); kept on a dismissed order too. */
  import_error: string | null
  attempts: number
  /** Why a skipped order was not imported: dismissed | history_closed | history_too_old | test_order */
  skip_reason: string | null
  external_status: string | null
  /** The actor as the server wrote it ("platform_admin:<id> (Owletly Ops)", "user:<id> (Nusrat Jahan)"). */
  dismissed_by: string | null
  dismissed_reason: string | null
  dismissed_at: string | null
  /** What owletly still owes the channel or could not apply: a status sync, tracking, ready to ship. */
  status_sync_error: string | null
  fulfillment_error: string | null
  rts_error: string | null
  created_at: string
  last_synced_at: string | null
  /** NEW-33 (D-1115): the channel collected the buyer's money, so it may already have paid the order out. */
  platform_collected: boolean
  /** The owner asked to dismiss a failed import the channel may have paid out: ops decides. */
  dismiss_requested_at: string | null
  dismiss_requested_by: string | null
  dismiss_request_reason: string | null
}

export function parseOrderLinks(raw: unknown): Page<OrderLinkView> {
  const data = dataOf(raw)
    .map((o) => ({
      id: str(o.id),
      external_order_id: str(o.external_order_id),
      external_number: optStr(o.external_number),
      order_id: optStr(o.order_id),
      state: str(o.state),
      import_error: optStr(o.import_error),
      attempts: num(o.attempts),
      skip_reason: optStr(o.skip_reason),
      external_status: optStr(o.external_status),
      dismissed_by: optStr(o.dismissed_by),
      dismissed_reason: optStr(o.dismissed_reason),
      dismissed_at: optStr(o.dismissed_at),
      status_sync_error: optStr(o.status_sync_error),
      fulfillment_error: optStr(o.fulfillment_error),
      rts_error: optStr(o.rts_error),
      created_at: str(o.created_at),
      last_synced_at: optStr(o.last_synced_at),
      platform_collected: bool(o.platform_collected),
      dismiss_requested_at: optStr(o.dismiss_requested_at),
      dismiss_requested_by: optStr(o.dismiss_requested_by),
      dismiss_request_reason: optStr(o.dismiss_request_reason),
    }))
    .filter((l) => l.id !== '')
  return { data, next_cursor: nextCursor(raw) }
}

/** The order-links read filters on the link's state; `all` lists every state. The server's default is failed. */
export type OrderLinkFilter = 'failed' | 'skipped' | 'imported' | 'all'

export const ORDER_LINK_STATE_LOOK: Record<string, { label: string; tone: Tone | 'info' }> = {
  failed: { label: 'Not imported', tone: 'down' },
  skipped: { label: 'Left out', tone: 'neutral' },
  imported: { label: 'Imported', tone: 'ok' },
}

/** The channel's order number, else its id: what an owner quotes when asking ops to dismiss an import. */
export const orderLabel = (l: Pick<OrderLinkView, 'external_number' | 'external_order_id'>) => l.external_number || l.external_order_id

/** Why a left-out order was not imported, for an operator (by design for history and test orders; dismissed = given up on). */
export function skipSentence(l: Pick<OrderLinkView, 'skip_reason' | 'dismissed_by' | 'dismissed_reason' | 'external_status'>): string {
  switch (l.skip_reason) {
    case 'dismissed': {
      const raw = l.dismissed_by ?? ''
      const named = actorName(raw)
      const name = named && named !== raw ? named : null // actorName passes an unknown shape through as it is
      const who = raw.startsWith('platform_admin:')
        ? `${name ?? 'an operator'} (Owletly operations)`
        : raw.startsWith('api_key:')
          ? name
            ? `the API key “${name}”`
            : 'an API key'
          : (name ?? 'someone in the workspace')
      const why = l.dismissed_reason?.trim()
      return `Dismissed by ${who}${why ? `: “${why}”` : ''}. It is never imported, even if the channel sends it again.`
    }
    case 'history_closed':
      return 'Already finished before the connection: left out by the history policy (its stock and money moved outside Owletly).'
    case 'history_too_old':
      return 'Placed more than 30 days before the connection: left out by the history policy.'
    case 'test_order':
      return 'A test order (the channel’s test mode or test gateway): never imported.'
    case null:
    case '':
      return l.external_status === 'cancelled' || l.external_status === 'refunded' ? 'Cancelled on the channel before Owletly saw it: nothing to reserve or book.' : 'Not imported.'
    default:
      return `Not imported (${l.skip_reason}).`
  }
}

/** What owletly still owes the channel for an imported order (retried until it succeeds), in one line; null when nothing. */
export function owedSentence(l: Pick<OrderLinkView, 'status_sync_error' | 'fulfillment_error' | 'rts_error'>): string | null {
  const bits = [
    l.fulfillment_error ? `tracking not sent yet (${l.fulfillment_error})` : '',
    l.rts_error ? `ready to ship not accepted yet (${l.rts_error})` : '',
    l.status_sync_error ? `the channel’s latest status not applied yet (${l.status_sync_error})` : '',
  ].filter(Boolean)
  return bits.length ? `${bits.join('; ')}. Retried by itself.` : null
}
