import { useState } from 'react'
import { ops, opsKeys, type JobKindStats, type JobStatus, type ModuleJobs } from '@owletly/sdk/modules/ops'
import { Card, CardHeader, DataTable, Select, type Column } from '@owletly/ui'
import { JobsTable } from '../../components/JobsTable'
import { ProblemNotice } from '../../components/QueryState'
import { ScopePicker } from '../../components/ScopePicker'
import { useAccessReason } from '../../lib/access'
import { count, goDuration } from '../../lib/format'
import { JOB_STATUSES, jobStatusLabel } from '../../lib/status'
import { usePaged } from '../../lib/paged'
import type { ModuleTabProps } from './ModuleDetailPage'

interface KindRow extends JobKindStats {
  every?: number
  timeout?: number
  max_attempts?: number
}

export function JobsTab({ module: m, tenantId, setTenantId }: ModuleTabProps) {
  const id = m.manifest.id
  const [status, setStatus] = useState<JobStatus | ''>('')
  const [kind, setKind] = useState('')
  const { reason } = useAccessReason()
  const params = { status: status || undefined, kind: kind || undefined, tenant_id: tenantId ?? undefined, limit: 50 }
  const q = usePaged<ModuleJobs>(opsKeys.moduleJobs(id, { ...params, reason }), (c, cursor, signal) =>
    ops.moduleJobs(c, id, { ...params, cursor, reason: tenantId ? reason || undefined : undefined }, { signal }),
  )
  const first = q.firstPage
  const kinds: KindRow[] = (first?.kinds ?? m.job_kinds ?? []).map((k) => {
    const s = first?.stats.find((x) => x.kind === k.kind)
    return { kind: k.kind, every: k.every, timeout: k.timeout, max_attempts: k.max_attempts, pending: s?.pending ?? 0, running: s?.running ?? 0, failed: s?.failed ?? 0, dead: s?.dead ?? 0, done: s?.done ?? 0 }
  })

  const kindColumns: Column<KindRow>[] = [
    { id: 'kind', header: 'Kind', cell: (r) => <span className="font-mono text-xs text-fg">{r.kind}</span> },
    { id: 'schedule', header: 'Schedule', hideOnMobile: true, cell: (r) => <span className="text-xs text-fg-muted">{r.every ? `Every ${goDuration(r.every)}` : 'On demand'}</span> },
    { id: 'limits', header: 'Timeout, attempts', hideOnMobile: true, cell: (r) => <span className="text-xs text-fg-muted">{goDuration(r.timeout)}, {r.max_attempts ?? '—'}</span> },
    { id: 'pending', header: 'Pending', align: 'right', cell: (r) => <span className="tabular-nums text-fg-muted">{count(r.pending + r.running)}</span> },
    { id: 'failed', header: 'Failed', align: 'right', cell: (r) => <span className={`tabular-nums ${r.failed ? 'font-medium text-degraded' : 'text-fg-muted'}`}>{count(r.failed)}</span> },
    { id: 'dead', header: 'Dead', align: 'right', cell: (r) => <span className={`tabular-nums ${r.dead ? 'font-medium text-down' : 'text-fg-muted'}`}>{count(r.dead)}</span> },
    { id: 'done', header: 'Done', align: 'right', hideOnMobile: true, cell: (r) => <span className="tabular-nums text-fg-muted">{count(r.done)}</span> },
  ]

  return (
    <div className="flex flex-col gap-4">
      <Card>
        <CardHeader title="Job kinds" description="What this module registers with the job queue. Click a kind to list its jobs." />
        <div className="border-t border-line">
          <DataTable
            columns={kindColumns}
            rows={kinds}
            getRowId={(r) => r.kind}
            density="compact"
            selectedId={kind || undefined}
            onRowClick={(r) => setKind(kind === r.kind ? '' : r.kind)}
            empty="This module registers no background jobs."
            caption="Job kinds"
          />
        </div>
      </Card>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h3 className="font-display text-md font-medium text-fg">{kind ? <span className="font-mono text-sm">{kind}</span> : 'All jobs'}</h3>
        <div className="flex flex-wrap items-center gap-3">
          <ScopePicker value={tenantId} onChange={setTenantId} label="Tenant" />
          <Select
            aria-label="Job status"
            size="sm"
            value={status}
            onChange={(e) => setStatus(e.target.value as JobStatus | '')}
            options={[{ value: '', label: 'Any status' }, ...JOB_STATUSES.map((s) => ({ value: s, label: jobStatusLabel(s) }))]}
          />
        </div>
      </div>
      {q.isError ? <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} /> : null}
      <div className="relative overflow-hidden rounded-lg border border-line bg-surface">
        <JobsTable
          rows={q.isError ? [] : q.rows}
          loading={q.isPending}
          hasMore={q.hasNextPage}
          onLoadMore={() => void q.fetchNextPage()}
          loadingMore={q.isFetchingNextPage}
          empty={status ? `No ${jobStatusLabel(status).toLowerCase()} jobs.` : 'No jobs for this module.'}
        />
      </div>
    </div>
  )
}
