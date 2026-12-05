import { useDeferredValue, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { RotateCcw, Search } from 'lucide-react'
import { ops, opsKeys, type DeadLetter, type OutboxError, type ReplayInput } from '@owletly/sdk/modules/ops'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Button, Checkbox, ConfirmDialog, DataTable, DateTime, Field, Input, PageContainer, PageHeader, Select, StatTile, Textarea, Tooltip, useToast, type Column } from '@owletly/ui'
import { EventsTable } from '../components/EventsTable'
import { ModuleName } from '../components/ModuleName'
import { ProblemNotice, SectionTitle } from '../components/QueryState'
import { RefreshRead } from '../components/RefreshRead'
import { ScopePicker } from '../components/ScopePicker'
import { useAuditedPaged } from '../lib/paged'
import { NO_PERMISSION, useAccessReason, useCan } from '../lib/access'
import { count, plural, seconds } from '../lib/format'
import { TenantRef, useTenantLookup } from '../lib/tenants'

type ReplayAsk = { input: ReplayInput; title: string; description: string; typed?: string } | null

/** Event delivery: outbox lag and failures, dead letters with replay, consumers and the live event stream. */
export function EventsPage() {
  const qc = useQueryClient()
  const can = useCan()
  const canReplay = can('ops.event.replay')
  const { toast } = useToast()
  const { byId } = useTenantLookup()
  const outbox = useOwletlyQuery(opsKeys.outbox(), (c, { signal }) => ops.getOutbox(c, { signal }), { refetchInterval: 10_000 })
  const modules = useOwletlyQuery(opsKeys.modules(), (c, { signal }) => ops.listModules(c, { signal }), { staleTime: 60_000 })
  const [consumer, setConsumer] = useState('')
  const dead = useOwletlyQuery(opsKeys.deadLetters(consumer || undefined), (c, { signal }) => ops.deadLetters(c, { consumer: consumer || undefined, limit: 200 }, { signal }), { refetchInterval: 15_000 })
  const [selected, setSelected] = useState<Set<string>>(new Set())
  const [ask, setAsk] = useState<ReplayAsk>(null)
  const [reason, setReason] = useState('')

  const replay = useOwletlyMutation((c, input: ReplayInput) => ops.replayOutbox(c, input))
  const o = outbox.data

  const dlKey = (d: DeadLetter) => `${d.consumer}:${d.event_id}`
  const dlRows = dead.data?.data ?? []
  const allSelected = dlRows.length > 0 && dlRows.every((d) => selected.has(dlKey(d)))

  const failureColumns: Column<OutboxError>[] = [
    { id: 'type', header: 'Event', cell: (r) => <span className="font-mono text-xs text-fg">{r.type}</span> },
    { id: 'attempts', header: 'Attempts', align: 'right', cell: (r) => <span className="tabular-nums text-fg-muted">{r.attempts}</span> },
    { id: 'error', header: 'Last error', cell: (r) => <span className="line-clamp-2 font-mono text-2xs text-down">{r.last_error}</span> },
    { id: 'next', header: 'Next attempt', align: 'right', hideOnMobile: true, cell: (r) => <span className="whitespace-nowrap text-xs text-fg-muted"><DateTime value={r.next_attempt_at} format="relative" /></span> },
  ]

  const deadColumns: Column<DeadLetter>[] = [
    {
      id: 'pick',
      header: (
        <Checkbox
          aria-label="Select every dead letter"
          checked={allSelected}
          indeterminate={!allSelected && selected.size > 0}
          disabled={!canReplay || dlRows.length === 0}
          onChange={() => setSelected(allSelected ? new Set() : new Set(dlRows.map(dlKey)))}
        />
      ),
      width: 40,
      cell: (d) => (
        <span onClick={(e) => e.stopPropagation()}>
          <Checkbox
            aria-label={`Select ${d.event_type} for ${d.consumer}`}
            checked={selected.has(dlKey(d))}
            disabled={!canReplay}
            onChange={() =>
              setSelected((s) => {
                const n = new Set(s)
                if (n.has(dlKey(d))) n.delete(dlKey(d))
                else n.add(dlKey(d))
                return n
              })
            }
          />
        </span>
      ),
    },
    { id: 'consumer', header: 'Consumer', cell: (d) => <span className="font-mono text-xs text-fg">{d.consumer}</span> },
    { id: 'type', header: 'Event', cell: (d) => <span className="font-mono text-xs text-fg-muted">{d.event_type}</span> },
    { id: 'tenant', header: 'Tenant', hideOnMobile: true, cell: (d) => <TenantRef id={d.tenant_id} byId={byId} globalLabel="Platform" /> },
    { id: 'error', header: 'Last error', hideOnMobile: true, cell: (d) => <span className="line-clamp-2 max-w-96 font-mono text-2xs text-down" title={d.last_error}>{d.last_error}</span> },
    { id: 'at', header: 'Died', align: 'right', cell: (d) => <span className="whitespace-nowrap text-xs text-fg-muted"><DateTime value={d.at} format="relative" /></span> },
  ]

  const consumers = o?.consumers ?? []

  return (
    <PageContainer width="wide">
      <PageHeader title="Events & outbox" description="Every domain event goes through the outbox to NATS. See lag and failures, replay what died, and read the stream." />
      {outbox.isError ? <ProblemNotice error={outbox.error} onRetry={() => void outbox.refetch()} className="mb-6" /> : null}
      <div className="mb-8 grid grid-cols-2 gap-3 md:grid-cols-3 xl:grid-cols-6">
        <StatTile label="Relay" value={o?.mode ?? '—'} loading={outbox.isPending} />
        <StatTile label="Pending" value={count(o?.pending)} loading={outbox.isPending} />
        <StatTile label="Lag" value={seconds(o?.lag_seconds)} loading={outbox.isPending} hint={o?.oldest_pending_at ? <DateTime value={o.oldest_pending_at} format="time" /> : undefined} />
        <StatTile label="Failing" value={count(o?.failed)} loading={outbox.isPending} hint={o?.retrying ? `${count(o.retrying)} retrying` : undefined} />
        <StatTile label="Dead letters" value={count(o?.dead_letters)} loading={outbox.isPending} />
        <StatTile label="Published, last hour" value={count(o?.published_last_hour)} loading={outbox.isPending} />
      </div>

      <div className="mb-8 grid gap-8 xl:grid-cols-2">
        <section aria-labelledby="fail-h" className="min-w-0">
          <SectionTitle
            id="fail-h"
            description="Outbox rows that failed to publish; they back off and retry on their own."
            aside={
              <Tooltip content={canReplay ? 'Make every failing row due now' : NO_PERMISSION}>
                <Button
                  size="sm"
                  icon={<RotateCcw />}
                  disabled={!canReplay || !o?.failed}
                  onClick={() => {
                    setReason('')
                    setAsk({ input: { retry_failing: true }, title: 'Retry failing events now?', description: 'Every failing outbox row is made due immediately instead of waiting for its back-off.' })
                  }}
                >
                  Retry now
                </Button>
              </Tooltip>
            }
          >
            Publish failures
          </SectionTitle>
          <div className="overflow-hidden rounded-lg border border-line bg-surface">
            <DataTable columns={failureColumns} rows={o?.failures ?? o?.last_errors} getRowId={(r) => r.id} loading={outbox.isPending} density="compact" empty="No publish failures. The relay is keeping up." caption="Outbox publish failures" />
          </div>
        </section>

        <section aria-labelledby="cons-h" className="min-w-0">
          <SectionTitle id="cons-h" description={`${plural(consumers.length, 'consumer')} subscribed. Each retries up to its limit, then dead-letters.`}>
            Consumers
          </SectionTitle>
          <div className="max-h-[340px] overflow-auto rounded-lg border border-line bg-surface owletly-scroll">
            <ul className="divide-y divide-line">
              {consumers.map((c) => (
                <li key={c.name} className="flex items-start justify-between gap-3 px-4 py-2">
                  <div className="min-w-0">
                    <p className="truncate font-mono text-xs text-fg">{c.name}</p>
                    <p className="truncate font-mono text-2xs text-fg-subtle">{c.types.join(', ')}</p>
                  </div>
                  <ModuleName id={c.module} showId={false} className="shrink-0 text-xs" />
                </li>
              ))}
              {!consumers.length && !outbox.isPending ? <li className="px-4 py-3 text-sm text-fg-subtle">No consumers registered.</li> : null}
            </ul>
          </div>
        </section>
      </div>

      <section aria-labelledby="dead-h" className="mb-8">
        <SectionTitle
          id="dead-h"
          description="Deliveries that ran out of attempts. Replaying re-queues them; consumers deduplicate, so a replay never double-applies."
          aside={
            <>
              <Select
                aria-label="Consumer"
                size="sm"
                value={consumer}
                onChange={(e) => {
                  setConsumer(e.target.value)
                  setSelected(new Set())
                }}
                options={[{ value: '', label: 'Every consumer' }, ...consumers.map((c) => ({ value: c.name, label: c.name }))]}
              />
              <Button
                size="sm"
                disabled={!canReplay || selected.size === 0}
                onClick={() => {
                  setReason('')
                  const picks = dlRows.filter((d) => selected.has(dlKey(d)))
                  const one = new Set(picks.map((d) => d.consumer))
                  setAsk({
                    input: one.size === 1 ? { consumer: [...one][0], ids: picks.map((d) => d.event_id) } : { ids: picks.map((d) => d.event_id) },
                    title: `Replay ${plural(picks.length, 'dead letter')}?`,
                    description: one.size === 1 ? `Re-queued for ${[...one][0]}.` : 'Re-queued for every consumer that dead-lettered them.',
                  })
                }}
              >
                Replay selected
              </Button>
              <Button
                size="sm"
                variant="danger"
                disabled={!canReplay || dlRows.length === 0}
                onClick={() => {
                  setReason('')
                  setAsk({
                    input: consumer ? { all: true, consumer } : { all: true },
                    title: consumer ? `Replay every dead letter of ${consumer}?` : 'Replay every dead letter?',
                    description: 'Everything that died is re-queued at once. Fix the cause first, or they will die again.',
                    typed: consumer || 'replay all',
                  })
                }}
              >
                Replay all
              </Button>
            </>
          }
        >
          Dead letters
        </SectionTitle>
        {dead.isError ? <ProblemNotice error={dead.error} onRetry={() => void dead.refetch()} className="mb-3" /> : null}
        <div className="overflow-hidden rounded-lg border border-line bg-surface">
          <DataTable columns={deadColumns} rows={dead.isError ? [] : dlRows} getRowId={dlKey} loading={dead.isPending} density="compact" empty="No dead letters. Every consumer is keeping up." caption="Dead letters" />
        </div>
      </section>

      <RecentEvents moduleIds={(modules.data?.data ?? []).map((m) => m.manifest.id)} />

      <ConfirmDialog
        open={ask !== null}
        onClose={() => setAsk(null)}
        tone={ask?.typed ? 'danger' : 'default'}
        title={ask?.title ?? ''}
        description={ask?.description}
        requireText={ask?.typed}
        confirmLabel="Replay"
        onConfirm={async () => {
          if (!ask) return
          const res = await replay.mutateAsync({ ...ask.input, reason: reason.trim() || undefined })
          toast({
            tone: res.missing.length ? 'degraded' : 'ok',
            title: ask.input.retry_failing ? `${count(res.retried_now)} failing events made due now` : `${count(res.replayed)} replayed`,
            description: res.missing.length ? `${count(res.missing.length)} were no longer dead-lettered.` : undefined,
          })
          setSelected(new Set())
          void qc.invalidateQueries({ queryKey: ['ops', 'outbox'] })
          void qc.invalidateQueries({ queryKey: opsKeys.overview() })
          void qc.invalidateQueries({ queryKey: ['ops', 'audit'] })
        }}
      >
        <Field label="Reason" help="Recorded in the audit log.">
          <Textarea rows={2} value={reason} onChange={(e) => setReason(e.target.value)} />
        </Field>
      </ConfirmDialog>
    </PageContainer>
  )
}

function RecentEvents({ moduleIds }: { moduleIds: string[] }) {
  const [source, setSource] = useState('')
  const [type, setType] = useState('')
  const [pending, setPending] = useState(false)
  const [tenantId, setTenantId] = useState<string | null>(null)
  const { reason } = useAccessReason()
  const typePrefix = useDeferredValue(type.trim())
  const params = { source: source || undefined, type: typePrefix || undefined, pending: pending || undefined, tenant_id: tenantId ?? undefined, limit: 50 }
  // one tenant's events are an audited read: read on an operator action only; every module's events poll
  const q = useAuditedPaged(opsKeys.events({ ...params, reason }), (c, cursor) => ops.recentEvents(c, { ...params, cursor, reason: tenantId ? reason || undefined : undefined }), {
    audited: Boolean(tenantId),
    refetchInterval: 20_000,
  })
  return (
    <section aria-labelledby="recent-h">
      <SectionTitle
        id="recent-h"
        description="Last 24 hours, newest first. Click an event to read its payload."
        aside={
          <>
            <RefreshRead label="Refresh events" onRefresh={q.refresh} refreshing={q.isFetching && !q.isFetchingNextPage} audited={Boolean(tenantId)} />
            <ScopePicker value={tenantId} onChange={setTenantId} label="Tenant" />
            <Select aria-label="Source module" size="sm" value={source} onChange={(e) => setSource(e.target.value)} options={[{ value: '', label: 'Every module' }, ...moduleIds.map((m) => ({ value: m, label: m }))]} />
            <Input aria-label="Event type prefix" size="sm" placeholder="sales.order" value={type} onChange={(e) => setType(e.target.value)} leading={<Search className="size-4" />} className="w-full sm:w-48" />
            <Checkbox label="Unpublished only" checked={pending} onChange={(e) => setPending(e.target.checked)} />
          </>
        }
      >
        Recent events
      </SectionTitle>
      {q.isError ? <ProblemNotice error={q.error} onRetry={() => void q.refetch()} className="mb-3" /> : null}
      <div className="overflow-hidden rounded-lg border border-line bg-surface">
        <EventsTable
          rows={q.isError ? [] : q.rows}
          loading={q.isPending}
          hasMore={q.hasNextPage}
          onLoadMore={() => void q.fetchNextPage()}
          loadingMore={q.isFetchingNextPage}
          empty={pending ? 'Nothing waiting to be published.' : 'No events match these filters in the last 24 hours.'}
        />
      </div>
    </section>
  )
}
