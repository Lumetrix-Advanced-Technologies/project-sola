import { useState } from 'react'
import { RotateCw } from 'lucide-react'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { connect, connectKeys, type RunKind, type SyncRun } from '@owletly/sdk/modules/connect'
import { Button, Checkbox, DataTable, DateTime, Drawer, Field, JsonViewer, KeyValue, Select, StatusPill, useToast, type Column } from '@owletly/ui'
import { NO_PERMISSION } from '../../lib/access'
import { canReplay, formatDuration, replayStream, RUN_KIND_LABEL, RUN_STATUS } from '../../lib/health'
import { PROBLEM_TEXT, problemMessage, ProblemNotice } from '../../lib/problem'
import { useCursorList, useRefreshConnect } from '../../lib/queries'
import { importErrorText } from './Orders'
import type { DetailProps } from './types'

type ItemError = { ref?: string; code: string; message?: string }

/** The first failed items of a run (`detail.item_errors`), defensively read. Exported for tests. */
export function itemErrors(r: Pick<SyncRun, 'detail'>): ItemError[] {
  const raw = r.detail?.item_errors
  if (!Array.isArray(raw)) return []
  return raw.filter((e): e is ItemError => Boolean(e) && typeof (e as ItemError).code === 'string')
}

/** One failed item in the owner's words: the order import's sentence, the problem text, else the channel's own message. */
export function itemErrorText(e: ItemError): string {
  const joined = e.message ? `${e.code}: ${e.message}` : e.code
  const sentence = importErrorText(joined)
  if (sentence !== joined) return sentence
  return PROBLEM_TEXT[e.code] ?? (e.message ? e.message.charAt(0).toUpperCase() + e.message.slice(1) : e.code.replace(/_/g, ' '))
}

/** The run's detail without the item errors already shown as a list (the rest stays in the technical view). */
function restOfDetail(r: Pick<SyncRun, 'detail'>): Record<string, unknown> | null {
  if (!r.detail) return null
  const rest = Object.fromEntries(Object.entries(r.detail).filter(([k]) => k !== 'item_errors'))
  return Object.keys(rest).length ? rest : null
}

const TRIGGER: Record<SyncRun['trigger'], string> = {
  schedule: 'On schedule',
  webhook: 'Sent by the platform',
  event: 'owletly change',
  manual: 'You (Sync now)',
  ops: 'owletly team',
  connect: 'On connect',
}

function took(r: SyncRun): string {
  if (!r.finished_at) return 'Running'
  const s = (new Date(r.finished_at).getTime() - new Date(r.started_at).getTime()) / 1000
  return s < 1 ? 'under 1 s' : formatDuration(s)
}

/** The sync log: every pull, push and webhook with its outcome; failed streams can be run again. */
export default function RunsTab({ connection: c, canManage, onTab }: DetailProps) {
  const [kind, setKind] = useState<RunKind | ''>('')
  const [open, setOpen] = useState<SyncRun | null>(null)
  const [problems, setProblems] = useState(false)
  const { toast } = useToast()
  const refresh = useRefreshConnect()
  const params = kind ? { kind, limit: 50 } : { limit: 50 }
  const list = useCursorList<SyncRun>([...connectKeys.runs(c.id, params), 'pages'], (cl, cursor, signal) => connect.listRuns(cl, c.id, { ...params, cursor }, { signal }))
  const replay = useOwletlyMutation((cl, r: SyncRun) => connect.syncNow(cl, c.id, { streams: [replayStream(r.kind)!], retry_failed: r.kind === 'orders_pull' }), {
    onSuccess: (res) => {
      toast({ tone: 'ok', title: 'Queued again', description: `${res.queued.join(', ') || 'Nothing'} will run in a moment. Refresh to see the new run.` })
      void refresh()
    },
    onError: (e) => toast({ tone: 'down', title: 'Could not run it again', description: problemMessage(e) }),
  })

  const columns: Column<SyncRun>[] = [
    { id: 'status', header: 'Result', cell: (r) => <StatusPill status={(RUN_STATUS[r.status] ?? RUN_STATUS.skipped).pill} label={(RUN_STATUS[r.status] ?? RUN_STATUS.skipped).label} />, width: 140 },
    {
      id: 'kind',
      header: 'What',
      cell: (r) => (
        <div className="min-w-0">
          <p className="truncate text-fg">{RUN_KIND_LABEL[r.kind] ?? r.kind}</p>
          <p className="truncate text-xs text-fg-subtle">{TRIGGER[r.trigger] ?? r.trigger}</p>
          {r.error ? <p className="truncate text-xs text-down md:hidden">{r.error}</p> : null}
        </div>
      ),
    },
    {
      id: 'items',
      header: 'Items',
      align: 'right',
      cell: (r) => (
        <span className="tabular-nums">
          {r.items_ok}
          {r.items_failed ? <span className="text-down"> / {r.items_failed} failed</span> : null}
        </span>
      ),
      hideOnMobile: true,
    },
    { id: 'started', header: 'Started', cell: (r) => <DateTime value={r.started_at} />, hideOnMobile: true },
    { id: 'took', header: 'Took', cell: took, hideOnMobile: true, align: 'right' },
    { id: 'error', header: 'Error', cell: (r) => <span className="line-clamp-2 text-xs text-down">{r.error ?? ''}</span>, hideOnMobile: true },
    {
      id: 'again',
      header: <span className="sr-only">Run again</span>,
      align: 'right',
      cell: (r) =>
        canReplay(r) ? (
          <Button
            size="sm"
            variant="ghost"
            icon={<RotateCw />}
            disabled={!canManage || replay.isPending}
            title={!canManage ? NO_PERMISSION : undefined}
            onClick={(e) => {
              e.stopPropagation()
              replay.mutate(r)
            }}
          >
            Run again
          </Button>
        ) : null,
    },
  ]

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <p className="max-w-prose text-sm text-fg-muted">
          Every time owletly talked to {c.platform_name}: what it did, how many items, and what failed. Failed orders, stock, catalog and payout runs can be run again; owletly also retries them on its own.
        </p>
        <div className="flex flex-wrap items-end gap-4">
        <Checkbox label="Only problems" checked={problems} onChange={(e) => setProblems(e.target.checked)} className="pb-2" />
        <Field label="Show" className="w-52">
          <Select
            value={kind}
            onChange={(e) => setKind(e.target.value as RunKind | '')}
            options={[{ value: '', label: 'Every run' }, ...Object.entries(RUN_KIND_LABEL).map(([value, label]) => ({ value, label }))]}
          />
        </Field>
        </div>
      </div>
      {list.isError ? (
        <ProblemNotice error={list.error} title="Sync runs could not be loaded" onRetry={() => void list.refetch()} />
      ) : (
        <DataTable
          columns={columns}
          rows={problems ? list.rows?.filter((r) => r.status !== 'succeeded' && r.status !== 'skipped' && r.status !== 'running') : list.rows}
          getRowId={(r) => r.id}
          loading={list.isPending}
          onRowClick={setOpen}
          selectedId={open?.id}
          hasMore={list.hasNextPage}
          onLoadMore={() => void list.fetchNextPage()}
          loadingMore={list.isFetchingNextPage}
          density="compact"
          caption={`Sync runs of ${c.display_name}`}
          empty={<p className="py-8 text-center text-sm text-fg-muted">{kind ? 'No runs of this kind yet.' : 'No sync has run yet. The first runs start within a minute of connecting.'}</p>}
        />
      )}
      <Drawer open={Boolean(open)} onClose={() => setOpen(null)} title={open ? RUN_KIND_LABEL[open.kind] ?? open.kind : ''} description={open ? TRIGGER[open.trigger] : undefined}>
        {open ? (
          <div className="flex flex-col gap-4 px-5 py-4">
            <KeyValue
              items={[
                { label: 'Result', value: <StatusPill status={(RUN_STATUS[open.status] ?? RUN_STATUS.skipped).pill} label={(RUN_STATUS[open.status] ?? RUN_STATUS.skipped).label} /> },
                { label: 'Started', value: <DateTime value={open.started_at} /> },
                { label: 'Took', value: took(open) },
                { label: 'Items', value: `${open.items_ok} ok, ${open.items_failed} failed` },
                ...(open.error_code ? [{ label: 'Error code', value: open.error_code, mono: true }] : []),
                ...(open.error
                  ? [{ label: 'Error', value: open.error }]
                  : open.status === 'failed' || open.status === 'partial'
                    ? [{ label: 'Error', value: <span className="text-fg-subtle">Not recorded: this run is older than owletly’s error log</span> }]
                    : []),
                { label: 'Run id', value: open.id, mono: true, copy: open.id },
              ]}
            />
            {itemErrors(open).length ? (
              <section aria-labelledby="run-items-h" className="flex flex-col gap-2">
                <h3 id="run-items-h" className="text-sm font-medium text-fg">
                  What failed{open.items_failed > itemErrors(open).length ? ` (the first ${itemErrors(open).length} of ${open.items_failed})` : ''}
                </h3>
                <ul className="flex flex-col divide-y divide-line rounded-lg border border-line text-sm">
                  {itemErrors(open).map((e, i) => (
                    <li key={`${e.ref ?? ''}${i}`} className="flex flex-col gap-0.5 px-3 py-2">
                      <span className="flex flex-wrap items-baseline gap-x-2">
                        {e.ref ? <span className="font-mono text-fg">{e.ref}</span> : null}
                        <span className="font-mono text-xs text-fg-subtle">{e.code}</span>
                      </span>
                      <span className="text-fg-muted">{itemErrorText(e)}</span>
                    </li>
                  ))}
                </ul>
              </section>
            ) : null}
            {restOfDetail(open) ? (
              <details className="group">
                <summary className="cursor-pointer text-sm text-fg-muted outline-none hover:text-fg focus-visible:rounded-xs focus-visible:ring-2 focus-visible:ring-focus">
                  Technical detail
                </summary>
                <div className="mt-2">
                  <JsonViewer value={restOfDetail(open)} />
                </div>
              </details>
            ) : null}
            {(open.status === 'failed' || open.status === 'partial') && (open.kind === 'orders_pull' || open.kind === 'webhook') ? (
              <p className="text-sm text-fg-muted">
                Each order that failed says why on the Orders tab.{' '}
                <button type="button" className="text-accent-strong underline-offset-2 hover:underline" onClick={() => onTab('orders')}>
                  See orders not imported yet
                </button>
              </p>
            ) : null}
            {canReplay(open) ? (
              <Button icon={<RotateCw />} disabled={!canManage} loading={replay.isPending} onClick={() => replay.mutate(open)}>
                Run {RUN_KIND_LABEL[open.kind]?.toLowerCase()} again
              </Button>
            ) : null}
          </div>
        ) : null}
      </Drawer>
    </div>
  )
}
