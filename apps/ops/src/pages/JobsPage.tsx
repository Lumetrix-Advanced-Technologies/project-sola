import { useSearchParams } from 'react-router'
import { ops, opsKeys, type JobKindStats, type JobStatus } from '@owletly/sdk/modules/ops'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { DataTable, Input, PageContainer, PageHeader, Select, StatTile, type Column } from '@owletly/ui'
import { JobsTable } from '../components/JobsTable'
import { ModuleName } from '../components/ModuleName'
import { ProblemNotice, SectionTitle } from '../components/QueryState'
import { RefreshRead } from '../components/RefreshRead'
import { ScopePicker } from '../components/ScopePicker'
import { useAuditedPaged } from '../lib/paged'
import { useAccessReason } from '../lib/access'
import { count, goDuration, seconds } from '../lib/format'
import { JOB_STATUSES, jobStatusLabel } from '../lib/status'

interface KindRow extends JobKindStats {
  module: string
  every?: number
  registered: boolean
}

/** The job queue: what is waiting, what failed, what died, and the retry button for each. */
export function JobsPage() {
  const [params, setParams] = useSearchParams()
  const status = (params.get('status') ?? '') as JobStatus | ''
  const kind = params.get('kind') ?? ''
  const tenantId = params.get('tenant')
  const { reason } = useAccessReason()
  const set = (k: string, v: string | null) => {
    const sp = new URLSearchParams(params)
    if (v) sp.set(k, v)
    else sp.delete(k)
    setParams(sp, { replace: true })
  }

  const stats = useOwletlyQuery(opsKeys.jobStats(), (c, { signal }) => ops.jobStats(c, { signal }), { refetchInterval: 15_000 })
  const filter = { status: status || undefined, kind: kind || undefined, tenant_id: tenantId ?? undefined, limit: 50 }
  // one tenant's jobs are an audited read: read on an operator action only; every tenant's jobs poll
  const list = useAuditedPaged(opsKeys.jobs({ ...filter, reason }), (c, cursor) => ops.listJobs(c, { ...filter, cursor, reason: tenantId ? reason || undefined : undefined }), {
    audited: Boolean(tenantId),
    refetchInterval: 30_000,
  })

  const s = stats.data
  const by = s?.by_status ?? {}
  const kinds: KindRow[] = (() => {
    if (!s) return []
    const reg = new Map(s.registered_kinds.map((k) => [k.kind, k]))
    const names = new Set([...s.by_kind.map((k) => k.kind), ...reg.keys()])
    return [...names].map((name) => {
      const st = s.by_kind.find((k) => k.kind === name)
      return {
        kind: name,
        module: name.split('.')[0] ?? '',
        every: reg.get(name)?.every,
        registered: reg.has(name),
        pending: st?.pending ?? 0,
        running: st?.running ?? 0,
        failed: st?.failed ?? 0,
        dead: st?.dead ?? 0,
        done: st?.done ?? 0,
      }
    })
  })()

  const kindColumns: Column<KindRow>[] = [
    { id: 'kind', header: 'Kind', accessor: (r) => r.kind, sortable: true, cell: (r) => <span className="font-mono text-xs text-fg">{r.kind}</span> },
    { id: 'module', header: 'Module', hideOnMobile: true, accessor: (r) => r.module, sortable: true, cell: (r) => <ModuleName id={r.module} showId={false} /> },
    { id: 'every', header: 'Schedule', hideOnMobile: true, cell: (r) => <span className="text-xs text-fg-muted">{r.every ? `Every ${goDuration(r.every)}` : r.registered ? 'On demand' : 'Not registered'}</span> },
    { id: 'pending', header: 'Pending', align: 'right', accessor: (r) => r.pending + r.running, sortable: true, cell: (r) => <span className="tabular-nums text-fg-muted">{count(r.pending + r.running)}</span> },
    { id: 'failed', header: 'Failed', align: 'right', accessor: (r) => r.failed, sortable: true, cell: (r) => <span className={`tabular-nums ${r.failed ? 'font-medium text-degraded' : 'text-fg-muted'}`}>{count(r.failed)}</span> },
    { id: 'dead', header: 'Dead', align: 'right', accessor: (r) => r.dead, sortable: true, cell: (r) => <span className={`tabular-nums ${r.dead ? 'font-medium text-down' : 'text-fg-muted'}`}>{count(r.dead)}</span> },
    { id: 'done', header: 'Done', align: 'right', hideOnMobile: true, accessor: (r) => r.done, sortable: true, cell: (r) => <span className="tabular-nums text-fg-muted">{count(r.done)}</span> },
  ]

  return (
    <PageContainer width="wide">
      <PageHeader title="Jobs" description="Background jobs across every module. Failed jobs retry on their own; dead ones wait for you." />
      {stats.isError ? <ProblemNotice error={stats.error} onRetry={() => void stats.refetch()} className="mb-6" /> : null}
      <div className="mb-8 grid grid-cols-2 gap-3 md:grid-cols-3 xl:grid-cols-5">
        <StatTile label="Pending" value={count(by.pending ?? 0)} loading={stats.isPending} hint={s && s.oldest_due_seconds > 0 ? `oldest due ${seconds(s.oldest_due_seconds)} ago` : undefined} />
        <StatTile label="Running" value={count(by.running ?? 0)} loading={stats.isPending} />
        <StatTile label="Failed, retrying" value={count(by.failed ?? 0)} loading={stats.isPending} />
        <StatTile label="Dead" value={count(by.dead ?? 0)} loading={stats.isPending} hint={by.dead ? 'need a retry' : undefined} />
        <StatTile label="Done" value={count(by.done ?? 0)} loading={stats.isPending} className="col-span-2 md:col-span-1" />
      </div>

      <section aria-labelledby="kinds-h" className="mb-8">
        <SectionTitle id="kinds-h" description="Every registered job kind and what is queued for it. Click one to list its jobs.">
          By kind
        </SectionTitle>
        <div className="overflow-hidden rounded-lg border border-line bg-surface">
          <DataTable
            columns={kindColumns}
            rows={kinds}
            getRowId={(r) => r.kind}
            loading={stats.isPending}
            density="compact"
            defaultSort={{ id: 'dead', dir: 'desc' }}
            selectedId={kind || undefined}
            onRowClick={(r) => set('kind', kind === r.kind ? null : r.kind)}
            empty="No job kinds are registered."
            caption="Job kinds"
          />
        </div>
      </section>

      <section aria-labelledby="list-h">
        <SectionTitle
          id="list-h"
          aside={
            <>
              <RefreshRead label="Refresh jobs" onRefresh={list.refresh} refreshing={list.isFetching && !list.isFetchingNextPage} audited={Boolean(tenantId)} />
              <ScopePicker value={tenantId} onChange={(v) => set('tenant', v)} label="Tenant" />
              <Select aria-label="Job status" size="sm" value={status} onChange={(e) => set('status', e.target.value || null)} options={[{ value: '', label: 'Any status' }, ...JOB_STATUSES.map((st) => ({ value: st, label: jobStatusLabel(st) }))]} />
              <Input aria-label="Job kind" size="sm" placeholder="kind, e.g. shield.book_parcel" value={kind} onChange={(e) => set('kind', e.target.value.trim() || null)} className="w-full sm:w-60" />
            </>
          }
        >
          Jobs
        </SectionTitle>
        {tenantId ? <p className="mb-3 text-xs text-fg-subtle">Listing one tenant’s jobs is recorded in its audit log.</p> : null}
        {list.isError ? <ProblemNotice error={list.error} onRetry={() => void list.refetch()} className="mb-3" /> : null}
        <div className="relative overflow-hidden rounded-lg border border-line bg-surface">
          <JobsTable
            rows={list.isError ? [] : list.rows}
            loading={list.isPending}
            hasMore={list.hasNextPage}
            onLoadMore={() => void list.fetchNextPage()}
            loadingMore={list.isFetchingNextPage}
            empty={status === 'dead' ? 'No dead jobs. Nothing needs a manual retry.' : 'No jobs match these filters.'}
          />
        </div>
      </section>
    </PageContainer>
  )
}
