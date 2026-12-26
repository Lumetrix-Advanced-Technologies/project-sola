import { useId, useState, type ReactNode } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { Ban, ChevronDown, Inbox, RotateCcw } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { ops, type Job } from '@owletly/sdk/modules/ops'
import { useOwletlyClient } from '@owletly/sdk/react'
import { Badge, Button, CopyButton, DateTime, EmptyState, KeyValue, Select, Skeleton, Tooltip, cn, useToast } from '@owletly/ui'
import { ProblemNotice } from '../../components/QueryState'
import { NO_PERMISSION, useCan } from '../../lib/access'
import { TRIGGER_LABEL, jobLabel, jobTrigger, parseReplay, platformLook, replaySentence, type VerdictedRow } from '../../lib/connect'
import {
  INBOX_STATUSES,
  INBOX_STATUS_LOOK,
  ORDER_LINK_STATE_LOOK,
  RUN_KIND_LABEL,
  RUN_STATUSES,
  RUN_STATUS_LOOK,
  WEBHOOK_TOPICS,
  orderLabel,
  owedSentence,
  replayBlockedText,
  runKindLabel,
  skipSentence,
  type InboxRow,
  type OrderLinkFilter,
  type OrderLinkView,
  type SyncRunView,
} from '../../lib/connectRuns'
import { count, plural, seconds, shortId } from '../../lib/format'
import { JobStatusBadge } from '../../lib/status'
import { useDeadLetters, useInbox, useOrderLinks, useSyncRuns } from './data'
import { OutcomeLine, ReasonDialog, ToneBadge, problemSentence, useRunAction, type Outcome } from './shared'
import { type ConnEntry } from './ConnectionDrawer'

// ───────────────────────────── lists ─────────────────────────────

type QueryLike = { isPending: boolean; isError: boolean; error: unknown; refetch: () => unknown; isFetching: boolean }

function ListState({ q, empty, count: n, children }: { q: QueryLike; empty: string; count: number; children: ReactNode }) {
  if (q.isPending)
    return (
      <div className="flex flex-col gap-2" aria-busy="true" aria-label="Loading">
        <Skeleton className="h-10" />
        <Skeleton className="h-10" />
        <Skeleton className="h-10" />
      </div>
    )
  if (q.isError) return <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} compact />
  if (n === 0) return <EmptyState size="sm" title="Nothing here" description={empty} />
  return <>{children}</>
}

function Filter({ label, value, onChange, options, all }: { label: string; value: string | null; onChange: (v: string | null) => void; options: { value: string; label: string }[]; all: string }) {
  const id = useId()
  return (
    <div className="flex min-w-0 flex-col gap-1">
      <label htmlFor={id} className="text-xs text-fg-subtle">
        {label}
      </label>
      <Select id={id} size="sm" className="min-w-36" value={value ?? ''} options={[{ value: '', label: all }, ...options]} onChange={(e) => onChange(e.target.value || null)} />
    </div>
  )
}

function LoadMore({ q, shown }: { q: { hasNextPage: boolean; isFetchingNextPage: boolean; fetchNextPage: () => unknown }; shown: number }) {
  if (!q.hasNextPage) return shown ? <p className="mt-2 text-xs text-fg-subtle">{plural(shown, 'entry', 'entries')}, the end of the list.</p> : null
  return (
    <div className="mt-2 flex items-center gap-3">
      <Button size="sm" variant="secondary" loading={q.isFetchingNextPage} onClick={() => void q.fetchNextPage()}>
        Load more
      </Button>
      <span className="text-xs text-fg-subtle">{plural(shown, 'entry', 'entries')} so far</span>
    </div>
  )
}

/** The connection's sync runs with their error text and failed items, newest first (filters run on the server). */
export function SyncRuns({ tenantId, connectionId }: { tenantId: string; connectionId: string }) {
  const [status, setStatus] = useState<string | null>(null)
  const [kind, setKind] = useState<string | null>(null)
  const q = useSyncRuns(tenantId, connectionId, { status, kind })
  const filtered = Boolean(status || kind)
  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-end gap-3" role="group" aria-label="Filter sync runs">
        <Filter label="Outcome" value={status} onChange={setStatus} all="Any outcome" options={RUN_STATUSES.map((s) => ({ value: s, label: RUN_STATUS_LOOK[s]?.label ?? s }))} />
        <Filter label="Stream" value={kind} onChange={setKind} all="Every stream" options={Object.entries(RUN_KIND_LABEL).map(([value, label]) => ({ value, label }))} />
      </div>
      <ListState q={q} empty={filtered ? 'No run matches these filters.' : 'This connection has no sync runs yet (they are kept for the run retention period).'} count={q.rows.length}>
        <ul className="divide-y divide-line rounded-md border border-line">
          {q.rows.map((r) => (
            <RunItem key={r.id} r={r} />
          ))}
        </ul>
        <LoadMore q={q} shown={q.rows.length} />
      </ListState>
    </div>
  )
}

function RunItem({ r }: { r: SyncRunView }) {
  const look = RUN_STATUS_LOOK[r.status] ?? { label: r.status, tone: 'neutral' as const }
  const ms = r.finished_at ? Date.parse(r.finished_at) - Date.parse(r.started_at) : null
  const extra = Object.entries(r.detail)
  return (
    <li className="flex flex-col gap-1.5 px-3 py-2.5">
      <div className="flex flex-wrap items-start gap-x-3 gap-y-1">
        <div className="min-w-0 flex-1">
          <p className="text-sm text-fg">
            {runKindLabel(r.kind)}
            {r.trigger ? <span className="text-fg-subtle"> · {TRIGGER_LABEL[r.trigger] ?? r.trigger}</span> : null}
          </p>
          <p className="text-xs text-fg-subtle">
            <DateTime value={r.started_at} format="relative" />
            {ms !== null && ms >= 0 ? ` · ${ms < 1000 ? `${ms} ms` : seconds(ms / 1000)}` : ' · still running'}
            {r.items_ok || r.items_failed ? ` · ${count(r.items_ok)} ok, ${count(r.items_failed)} failed` : ''}
          </p>
        </div>
        <ToneBadge tone={look.tone}>{look.label}</ToneBadge>
      </div>
      {r.error_code || r.error ? (
        <p className="break-words rounded-md bg-down/8 px-2.5 py-1.5 font-mono text-2xs text-down">
          {r.error_code}
          {r.error ? `${r.error_code ? ': ' : ''}${r.error}` : ''}
        </p>
      ) : null}
      {r.item_errors.length ? (
        <ul className="flex flex-col gap-1 text-xs" aria-label="Failed items">
          {r.item_errors.map((e, i) => (
            <li key={`${e.ref ?? ''}-${i}`} className="break-words text-fg-muted">
              {e.ref ? <span className="font-mono text-fg">{e.ref}</span> : null}
              {e.ref ? ' · ' : ''}
              <span className="font-mono text-down">{e.code}</span>
              {e.message ? `: ${e.message}` : ''}
            </li>
          ))}
          {r.items_failed > r.item_errors.length ? <li className="text-fg-subtle">and {plural(r.items_failed - r.item_errors.length, 'more failed item')} (only the first 5 are kept)</li> : null}
        </ul>
      ) : null}
      {extra.length ? (
        <p className="flex flex-wrap gap-1">
          {extra.map(([k, v]) => (
            <Badge key={k} className="h-auto! min-h-5 max-w-full shrink! whitespace-normal! break-all py-0.5 font-mono">
              {k.replace(/_/g, ' ')}: {v}
            </Badge>
          ))}
        </p>
      ) : null}
    </li>
  )
}

const IMPORT_FILTERS: { value: Exclude<OrderLinkFilter, 'all'>; label: string }[] = [
  { value: 'failed', label: 'Not imported (failed)' },
  { value: 'skipped', label: 'Left out or dismissed' },
  { value: 'imported', label: 'Imported' },
]

const IMPORT_EMPTY: Record<OrderLinkFilter, string> = {
  failed: 'No failed imports: every order this connection pulled was imported or deliberately left out.',
  skipped: 'No order of this connection was left out or dismissed.',
  imported: 'No order of this connection was imported yet.',
  all: 'This connection has pulled no orders yet.',
}

/**
 * The orders the channel sent and what became of them: failed imports first (the server's default), with the import
 * error. A failed one is dismissed only at the owner's request (connect.dismiss_import, with a reason the owner sees in
 * Apps & channels, audited by ops and by connect): it is never imported later.
 */
export function OrderImports({ c, tenantName }: { c: VerdictedRow['row']; tenantName: string | null }) {
  const can = useCan()
  const run = useRunAction('connect')
  const { toast } = useToast()
  const [state, setState] = useState<OrderLinkFilter>('failed')
  const [dismissing, setDismissing] = useState<OrderLinkView | null>(null)
  const [outcome, setOutcome] = useState<Outcome>(null)
  const q = useOrderLinks(c.tenant_id, c.connection_id, state)
  const name = platformLook(c.platform).short
  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-end gap-3" role="group" aria-label="Filter order imports">
        <Filter label="State" value={state === 'all' ? null : state} onChange={(v) => setState((v as OrderLinkFilter | null) ?? 'all')} all="Every state" options={IMPORT_FILTERS} />
      </div>
      <p className="text-xs text-fg-subtle">
        Failed imports are retried after every listing link and by a resync with “Retry failed imports”. Dismiss one only at the owner’s request: it leaves the failed list and is never imported later.
      </p>
      <OutcomeLine outcome={outcome} />
      <ListState q={q} empty={IMPORT_EMPTY[state]} count={q.rows.length}>
        <ul className="divide-y divide-line rounded-md border border-line" aria-label="Order imports">
          {q.rows.map((l) => (
            <ImportItem key={l.id} l={l} canDismiss={can('ops.action.run')} onDismiss={() => setDismissing(l)} />
          ))}
        </ul>
        <LoadMore q={q} shown={q.rows.length} />
      </ListState>
      <ReasonDialog
        open={dismissing !== null}
        onClose={() => setDismissing(null)}
        tone="danger"
        title={dismissing ? `Dismiss ${name} order ${orderLabel(dismissing)}?` : ''}
        description={`It leaves the failed list and is never imported later, even if ${name} sends it again. Nothing is booked or reversed: money a payout already paid out for it stays unexplained in the clearing view. Do this only at the owner’s request.`}
        reasonRequired
        reasonHelp="Shown to the owner in Apps & channels (as dismissed by the Owletly team) and recorded in the audit log."
        reasonPlaceholder="The owner asked: a test order (ticket #1234)"
        confirmLabel="Dismiss import"
        onConfirm={async (reason) => {
          if (!dismissing) return
          const l = dismissing
          await run('connect.dismiss_import', { input: { order_link_id: l.id, reason }, tenant_id: c.tenant_id, confirm: true, reason })
          setOutcome({ tone: 'ok', text: `Dismissed ${orderLabel(l)}: it is never imported. The owner sees it as dismissed by the Owletly team, with your reason.` })
          toast({ tone: 'ok', title: 'Import dismissed', description: `${name} ${orderLabel(l)}, ${tenantName ?? 'workspace'}` })
          setDismissing(null)
        }}
      >
        {dismissing?.import_error ? (
          <p className="break-words rounded-md bg-down/8 px-3 py-2 font-mono text-xs text-down">
            <span className="sr-only">Why it failed: </span>
            {dismissing.import_error}
          </p>
        ) : null}
      </ReasonDialog>
    </div>
  )
}

function ImportItem({ l, canDismiss, onDismiss }: { l: OrderLinkView; canDismiss: boolean; onDismiss: () => void }) {
  const look = l.state === 'skipped' && l.skip_reason === 'dismissed' ? { label: 'Dismissed', tone: 'neutral' as const } : (ORDER_LINK_STATE_LOOK[l.state] ?? { label: l.state, tone: 'neutral' as const })
  const label = orderLabel(l)
  const owed = l.state === 'imported' ? owedSentence(l) : null
  return (
    <li className="flex flex-col gap-1.5 px-3 py-2.5">
      <div className="flex flex-wrap items-start gap-x-3 gap-y-1">
        <div className="min-w-0 flex-1">
          <p className="text-sm text-fg">
            <span className="font-mono">{label}</span>
            {l.external_number && l.external_order_id ? <span className="break-all font-mono text-xs text-fg-subtle"> · {l.external_order_id}</span> : null}
          </p>
          <p className="text-xs text-fg-subtle">
            {l.created_at ? (
              <>
                First seen <DateTime value={l.created_at} format="relative" />
              </>
            ) : null}
            {l.state === 'failed' ? ` · ${plural(l.attempts, 'attempt')}` : ''}
            {l.state === 'failed' && l.last_synced_at ? (
              <>
                , last <DateTime value={l.last_synced_at} format="relative" />
              </>
            ) : null}
            {l.state === 'skipped' && l.dismissed_at ? (
              <>
                {' '}
                · dismissed <DateTime value={l.dismissed_at} format="relative" />
              </>
            ) : null}
            {l.order_id ? <span title={l.order_id}> · Owletly order {shortId(l.order_id)}</span> : null}
          </p>
        </div>
        <ToneBadge tone={look.tone}>{look.label}</ToneBadge>
      </div>
      {l.import_error && l.state === 'failed' ? (
        <p className="break-words rounded-md bg-down/8 px-2.5 py-1.5 font-mono text-2xs text-down">
          <span className="sr-only">Why it failed: </span>
          {l.import_error}
        </p>
      ) : null}
      {l.state === 'skipped' ? (
        <p className="break-words text-xs text-fg-muted">
          {skipSentence(l)}
          {l.import_error ? <span className="block font-mono text-2xs text-fg-subtle">It had failed: {l.import_error}</span> : null}
        </p>
      ) : null}
      {owed ? <p className="break-words text-xs text-degraded">Still owed to the channel: {owed}</p> : null}
      {l.state === 'failed' && l.dismiss_requested_at ? (
        <p role="note" className="break-words rounded-md border border-degraded/40 bg-degraded/6 px-2.5 py-1.5 text-xs text-fg">
          <span className="font-medium">The owner asked to dismiss it</span> <DateTime value={l.dismiss_requested_at} format="relative" />
          {l.dismiss_request_reason ? <>: “{l.dismiss_request_reason}”</> : null}. {l.platform_collected ? 'The channel collected the buyer’s money' : 'A payout names this order'}, so it may
          already have been paid out: check the payouts before you dismiss it (NEW-33).
        </p>
      ) : null}
      {l.state === 'failed' ? (
        <div className="flex flex-wrap items-center gap-2">
          <Tooltip content={canDismiss ? 'Only at the owner’s request: the order is never imported later.' : NO_PERMISSION}>
            <span className="inline-flex">
              <Button size="sm" variant="secondary" icon={<Ban />} disabled={!canDismiss} onClick={onDismiss} aria-label={`Dismiss order ${label}`}>
                Dismiss…
              </Button>
            </span>
          </Tooltip>
          <CopyButton text={l.id} label="Copy order link id" />
        </div>
      ) : null}
    </li>
  )
}

/** The connection's webhook inbox with each entry's replay eligibility (filters run on the server). */
export function WebhookInbox({ tenantId, connectionId, rows }: { tenantId: string; connectionId: string; rows: readonly ConnEntry[] }) {
  const [status, setStatus] = useState<string | null>(null)
  const [topic, setTopic] = useState<string | null>(null)
  const q = useInbox(tenantId, connectionId, { status, topic })
  const filtered = Boolean(status || topic)
  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-end gap-3" role="group" aria-label="Filter webhooks">
        <Filter label="State" value={status} onChange={setStatus} all="Any state" options={INBOX_STATUSES.map((s) => ({ value: s, label: INBOX_STATUS_LOOK[s]?.label ?? s }))} />
        <Filter label="Topic" value={topic} onChange={setTopic} all="Every topic" options={WEBHOOK_TOPICS.map((t) => ({ value: t, label: t }))} />
      </div>
      <p className="text-xs text-fg-subtle">Webhooks are hints: a replay pulls the object from the platform again (raw bodies are kept only for privacy webhooks).</p>
      <ListState q={q} empty={filtered ? 'No webhook matches these filters.' : 'This connection has received no platform webhooks yet.'} count={q.rows.length}>
        <InboxList items={q.rows} tenantId={tenantId} rows={rows} currentId={connectionId} />
        <LoadMore q={q} shown={q.rows.length} />
      </ListState>
    </div>
  )
}

function InboxList({ items, tenantId, rows, currentId }: { items: readonly InboxRow[]; tenantId: string; rows: readonly ConnEntry[]; currentId: string }) {
  const [openId, setOpenId] = useState<string | null>(null)
  return (
    <ul className="divide-y divide-line rounded-md border border-line">
      {items.map((w) => {
        const expanded = openId === w.id
        const look = INBOX_STATUS_LOOK[w.status] ?? { label: w.status, tone: 'neutral' as const }
        return (
          <li key={w.id}>
            <button
              type="button"
              aria-expanded={expanded}
              aria-controls={`inbox-${w.id}`}
              onClick={() => setOpenId(expanded ? null : w.id)}
              className="flex w-full items-center gap-3 px-3 py-2.5 text-left outline-none hover:bg-fg/3 focus-visible:bg-fg/4 focus-visible:shadow-[inset_2px_0_0_var(--color-accent)]"
            >
              <Inbox className="size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
              <span className="min-w-0 flex-1">
                <span className="block truncate font-mono text-xs text-fg">{w.topic || 'unknown topic'}</span>
                <span className="block truncate text-xs text-fg-subtle">
                  {w.object_id ? <span className="font-mono">{w.object_id}</span> : 'no object'} · <DateTime value={w.received_at} format="relative" />
                  {w.attempts > 1 ? ` · ${w.attempts} attempts` : ''}
                </span>
              </span>
              <ToneBadge tone={look.tone}>{look.label}</ToneBadge>
              <ChevronDown className={cn('size-4 shrink-0 text-fg-subtle transition-transform', expanded && 'rotate-180')} aria-hidden="true" />
            </button>
            {expanded ? (
              <div id={`inbox-${w.id}`} className="px-3 pb-3">
                <InboxDetail w={w} tenantId={tenantId} rows={rows} currentId={currentId} />
              </div>
            ) : null}
          </li>
        )
      })}
    </ul>
  )
}

function InboxDetail({ w, tenantId, rows, currentId }: { w: InboxRow; tenantId: string; rows: readonly ConnEntry[]; currentId: string }) {
  const can = useCan()
  const run = useRunAction('connect')
  const [running, setRunning] = useState(false)
  const [outcome, setOutcome] = useState<{ ok: true; result: unknown } | { ok: false; error: unknown } | null>(null)
  const why = !can('ops.action.run') ? NO_PERMISSION : !w.replayable ? replayBlockedText(w.replay_blocked) : 'Pulls the object from the platform again and processes it.'
  return (
    <div className="flex flex-col gap-3 rounded-md bg-surface-2/60 p-3">
      <KeyValue
        columns={2}
        items={[
          { label: 'Inbox id', value: w.id, mono: true, copy: w.id },
          { label: 'Event id', value: w.event_id || '—', mono: true },
          { label: 'Received', value: <DateTime value={w.received_at} format="datetime" /> },
          { label: 'Processed', value: w.processed_at ? <DateTime value={w.processed_at} format="datetime" /> : 'Not yet' },
          { label: 'Attempts', value: `${w.attempts} of 8` },
          { label: 'Body kept', value: w.body_retained ? 'Yes (privacy webhook)' : 'No' },
        ]}
      />
      {w.error ? <p className="whitespace-pre-wrap break-words rounded-md bg-down/8 px-3 py-2 font-mono text-xs text-down">{w.error}</p> : null}
      {!w.replayable ? <p className="text-xs text-fg-muted">{replayBlockedText(w.replay_blocked)}</p> : null}
      <div className="flex flex-wrap items-center gap-2">
        <Tooltip content={why}>
          <span className="inline-flex">
            <Button
              size="sm"
              variant="secondary"
              icon={<RotateCcw />}
              loading={running}
              disabled={!can('ops.action.run') || !w.replayable}
              onClick={async () => {
                setRunning(true)
                setOutcome(null)
                try {
                  const res = await run('connect.replay_webhook', { input: { inbox_id: w.id }, tenant_id: tenantId })
                  setOutcome({ ok: true, result: res.result ?? null })
                } catch (e) {
                  setOutcome({ ok: false, error: e })
                } finally {
                  setRunning(false)
                }
              }}
            >
              Replay
            </Button>
          </span>
        </Tooltip>
        <CopyButton text={w.id} label="Copy inbox id" />
      </div>
      <div aria-live="polite">
        {outcome?.ok ? (
          <ReplayOutcome result={outcome.result} rows={rows} currentId={currentId} />
        ) : outcome && !outcome.ok ? (
          outcome.error instanceof ProblemError ? (
            <p role="alert" className="text-sm text-down">
              Replay refused: {problemSentence(outcome.error)}
            </p>
          ) : (
            <ProblemNotice error={outcome.error} compact />
          )
        ) : null}
      </div>
    </div>
  )
}

/** What the replay did (the inbox row after processing): its state, the note, the topic and which connection it is. */
function ReplayOutcome({ result, rows, currentId }: { result: unknown; rows: readonly ConnEntry[]; currentId: string }) {
  const w = parseReplay(result)
  if (!w) return <p className="text-sm text-fg">Replayed.</p>
  const said = replaySentence(w)
  const conn = w.connection_id ? rows.find((r) => r.row.connection_id === w.connection_id) : undefined
  return (
    <div className="flex flex-col gap-2">
      <p className={cn('text-sm', said.tone === 'ok' ? 'text-fg' : said.tone === 'degraded' ? 'text-degraded' : 'text-down')}>{said.text}</p>
      <KeyValue
        columns={2}
        items={[
          { label: 'State', value: <Badge tone={said.tone === 'ok' ? 'ok' : said.tone}>{w.status || 'unknown'}</Badge> },
          { label: 'Topic', value: w.topic ?? '—', mono: true },
          { label: 'Platform', value: w.platform ? platformLook(w.platform).short : '—' },
          {
            label: 'Connection',
            value: !w.connection_id ? '—' : w.connection_id === currentId ? 'This connection' : conn ? `${platformLook(conn.row.platform).short} (another connection of this workspace)` : <span title={w.connection_id}>{shortId(w.connection_id)}</span>,
          },
          { label: 'Platform object', value: w.object_id ?? '—', mono: true },
          { label: 'Event id', value: w.event_id ?? '—', mono: true },
        ]}
      />
    </div>
  )
}

/** What the connection gave up on: webhooks after 8 attempts (replay them) and its dead jobs (retry them). */
export function DeadLetters({ tenantId, connectionId, rows }: { tenantId: string; connectionId: string; rows: readonly ConnEntry[] }) {
  const q = useDeadLetters(tenantId, connectionId)
  const hooks = q.data?.webhooks ?? []
  const jobs = q.data?.jobs ?? []
  return (
    <ListState q={q} empty="Nothing gave up: no dead webhooks and no dead jobs for this connection." count={hooks.length + jobs.length}>
      <div className="flex flex-col gap-5">
        <div>
          <h4 className="mb-1 text-xs font-medium text-fg-subtle">Webhooks that gave up after 8 attempts</h4>
          {hooks.length ? (
            <>
              <InboxList items={hooks} tenantId={tenantId} rows={rows} currentId={connectionId} />
              {q.data?.moreWebhooks ? <p className="mt-1 text-xs text-fg-subtle">Only the latest 50 are shown: filter the Webhook inbox by Dead for the rest.</p> : null}
            </>
          ) : (
            <p className="text-sm text-fg-subtle">None.</p>
          )}
        </div>
        <div>
          <h4 className="mb-1 text-xs font-medium text-fg-subtle">Jobs of this connection that gave up</h4>
          {jobs.length ? <JobRows jobs={jobs} /> : <p className="text-sm text-fg-subtle">None.</p>}
        </div>
      </div>
    </ListState>
  )
}

/** Job rows with their state; failed and dead ones can be retried (ops.job.manage, audited). */
export function JobRows({ jobs }: { jobs: Job[] }) {
  const can = useCan()
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const { toast } = useToast()
  const [retrying, setRetrying] = useState<Job | null>(null)
  return (
    <>
      <ul className="divide-y divide-line rounded-md border border-line">
        {jobs.map((j) => {
          const trigger = jobTrigger(j)
          return (
            <li key={j.id} className="flex flex-wrap items-start gap-x-3 gap-y-1 px-3 py-2.5">
              <div className="min-w-0 flex-1">
                <p className="text-sm text-fg">
                  {jobLabel(j.kind)}
                  {trigger ? <span className="text-fg-subtle"> · {TRIGGER_LABEL[trigger] ?? trigger}</span> : null}
                </p>
                <p className="text-xs text-fg-subtle">
                  <DateTime value={j.finished_at ?? j.run_at} format="relative" /> · attempt {j.attempts} of {j.max_attempts}
                </p>
                {j.last_error ? <p className="mt-1 break-words font-mono text-2xs text-down">{j.last_error}</p> : null}
              </div>
              <div className="flex shrink-0 items-center gap-2">
                <JobStatusBadge status={j.status} />
                {j.status === 'dead' || j.status === 'failed' ? (
                  <Tooltip content={can('ops.job.manage') ? 'Run it again now' : NO_PERMISSION}>
                    <span className="inline-flex">
                      <Button size="sm" variant="secondary" icon={<RotateCcw />} disabled={!can('ops.job.manage')} onClick={() => setRetrying(j)} aria-label={`Retry ${jobLabel(j.kind)}`}>
                        Retry
                      </Button>
                    </span>
                  </Tooltip>
                ) : null}
              </div>
            </li>
          )
        })}
      </ul>
      <ReasonDialog
        open={retrying !== null}
        onClose={() => setRetrying(null)}
        title={retrying ? `Retry ${jobLabel(retrying.kind)}?` : ''}
        description="The job goes back to the queue with a fresh attempt budget and runs as soon as a worker is free."
        confirmLabel="Retry job"
        onConfirm={async (reason) => {
          if (!retrying) return
          await ops.retryJob(client, retrying.id, reason || undefined)
          void qc.invalidateQueries({ queryKey: ['ops', 'modules'] })
          void qc.invalidateQueries({ queryKey: ['ops', 'jobs'] })
          void qc.invalidateQueries({ queryKey: ['ops', 'connect'] })
          toast({ tone: 'ok', title: 'Job queued again', description: jobLabel(retrying.kind) })
          setRetrying(null)
        }}
      />
    </>
  )
}
