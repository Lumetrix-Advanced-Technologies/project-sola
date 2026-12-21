import { useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { Ban, RotateCcw } from 'lucide-react'
import { ops, opsKeys, type Job } from '@owletly/sdk/modules/ops'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { Button, ConfirmDialog, DataTable, DateTime, Drawer, Field, JsonViewer, KeyValue, Skeleton, Textarea, Tooltip, useToast, type Column } from '@owletly/ui'
import { useAuditedQuery } from '../lib/audited'
import { NO_PERMISSION, useAccessReason, useCan } from '../lib/access'
import { goDuration } from '../lib/format'
import { JobStatusBadge } from '../lib/status'
import { TenantRef, useTenantLookup } from '../lib/tenants'
import { ProblemNotice } from './QueryState'

const RETRYABLE = new Set(['failed', 'dead'])
const CANCELLABLE = new Set(['pending', 'failed'])

type Pending = { job: Job; kind: 'retry' | 'cancel' } | null

/** Invalidate everything that shows job counts after a retry or cancel. */
function useInvalidateJobs() {
  const qc = useQueryClient()
  return () => {
    void qc.invalidateQueries({ queryKey: ['ops', 'jobs'] })
    void qc.invalidateQueries({ queryKey: ['ops', 'modules'] })
    void qc.invalidateQueries({ queryKey: opsKeys.overview() })
    void qc.invalidateQueries({ queryKey: ['ops', 'audit'] })
  }
}

export interface JobsTableProps {
  rows: Job[] | undefined
  loading?: boolean
  hasMore?: boolean
  onLoadMore?: () => void
  loadingMore?: boolean
  empty?: string
}

/** Jobs with their state; failed and dead jobs can be retried, pending ones cancelled (both audited). */
export function JobsTable({ rows, loading, hasMore, onLoadMore, loadingMore, empty = 'No jobs match.' }: JobsTableProps) {
  const can = useCan()
  const { byId } = useTenantLookup()
  const { toast } = useToast()
  const invalidate = useInvalidateJobs()
  const [pending, setPending] = useState<Pending>(null)
  const [reason, setReason] = useState('')
  const [openId, setOpenId] = useState<string | null>(null)
  const manage = can('ops.job.manage')

  const retry = useOwletlyMutation((c, v: { id: string; reason: string }) => ops.retryJob(c, v.id, v.reason || undefined))
  const cancel = useOwletlyMutation((c, v: { id: string; reason: string }) => ops.cancelJob(c, v.id, v.reason))

  const columns: Column<Job>[] = [
    { id: 'kind', header: 'Kind', cell: (j) => <span className="font-mono text-xs text-fg">{j.kind}</span> },
    { id: 'status', header: 'Status', cell: (j) => <JobStatusBadge status={j.status} /> },
    { id: 'tenant', header: 'Tenant', hideOnMobile: true, cell: (j) => <TenantRef id={j.tenant_id} byId={byId} globalLabel="Platform" /> },
    {
      id: 'attempts',
      header: 'Attempts',
      align: 'right',
      hideOnMobile: true,
      cell: (j) => (
        <span className="tabular-nums text-fg-muted">
          {j.attempts}
          <span className="text-fg-faint"> / {j.max_attempts}</span>
        </span>
      ),
    },
    {
      id: 'when',
      header: 'Runs / ran',
      hideOnMobile: true,
      cell: (j) => (
        <span className="whitespace-nowrap text-xs text-fg-muted">
          <DateTime value={j.finished_at ?? j.run_at} format="relative" />
        </span>
      ),
    },
    {
      id: 'error',
      header: 'Last error',
      hideOnMobile: true,
      cell: (j) => (j.last_error ? <span className="line-clamp-1 max-w-72 font-mono text-2xs text-down" title={j.last_error}>{j.last_error}</span> : <span className="text-fg-faint">None</span>),
    },
    {
      id: 'act',
      header: <span className="sr-only">Actions</span>,
      align: 'right',
      cell: (j) => {
        const canRetry = RETRYABLE.has(j.status)
        const canCancel = CANCELLABLE.has(j.status)
        if (!canRetry && !canCancel) return null
        return (
          <div className="flex justify-end gap-1" onClick={(e) => e.stopPropagation()}>
            {canRetry ? (
              <Tooltip content={manage ? 'Run it again now' : NO_PERMISSION}>
                <Button
                  size="sm"
                  variant="secondary"
                  icon={<RotateCcw />}
                  disabled={!manage}
                  onClick={() => {
                    setReason('')
                    setPending({ job: j, kind: 'retry' })
                  }}
                >
                  Retry
                </Button>
              </Tooltip>
            ) : null}
            {canCancel ? (
              <Tooltip content={manage ? 'Stop it from running' : NO_PERMISSION}>
                <Button
                  size="sm"
                  variant="ghost"
                  icon={<Ban />}
                  disabled={!manage}
                  aria-label={`Cancel job ${j.kind}`}
                  onClick={() => {
                    setReason('')
                    setPending({ job: j, kind: 'cancel' })
                  }}
                >
                  Cancel
                </Button>
              </Tooltip>
            ) : null}
          </div>
        )
      },
    },
  ]

  return (
    <>
      <DataTable
        columns={columns}
        rows={rows}
        getRowId={(j) => j.id}
        loading={loading}
        density="compact"
        hasMore={hasMore}
        onLoadMore={onLoadMore}
        loadingMore={loadingMore}
        onRowClick={(j) => setOpenId(j.id)}
        selectedId={openId ?? undefined}
        empty={empty}
        caption="Jobs"
      />
      <ConfirmDialog
        open={pending !== null}
        onClose={() => setPending(null)}
        tone={pending?.kind === 'cancel' ? 'danger' : 'default'}
        title={pending?.kind === 'retry' ? `Retry ${pending.job.kind}?` : `Cancel ${pending?.job.kind ?? 'job'}?`}
        description={
          pending?.kind === 'retry'
            ? 'The job goes back to the queue with a fresh attempt budget and runs as soon as a worker is free.'
            : 'The job will not run again. Whatever it was going to do stays undone.'
        }
        confirmLabel={pending?.kind === 'retry' ? 'Retry job' : 'Cancel job'}
        cancelLabel="Keep as is"
        onConfirm={async () => {
          if (!pending) return
          if (pending.kind === 'cancel' && reason.trim().length < 3) throw new Error('Give a reason for cancelling (it goes in the audit log).')
          const fn = pending.kind === 'retry' ? retry : cancel
          await fn.mutateAsync({ id: pending.job.id, reason: reason.trim() })
          toast({ tone: 'ok', title: pending.kind === 'retry' ? 'Job queued again' : 'Job cancelled', description: pending.job.kind })
          invalidate()
        }}
      >
        <Field label="Reason" required={pending?.kind === 'cancel'} help="Recorded in the audit log.">
          <Textarea rows={2} value={reason} onChange={(e) => setReason(e.target.value)} />
        </Field>
      </ConfirmDialog>
      <JobDrawer id={openId} onClose={() => setOpenId(null)} />
    </>
  )
}

function JobDrawer({ id, onClose }: { id: string | null; onClose: () => void }) {
  const { reason } = useAccessReason()
  const { byId } = useTenantLookup()
  // A tenant job's payload is tenant data: this read is audited with the operator's reason.
  const q = useAuditedQuery(['ops', 'jobs', 'detail', id, reason], (c) => ops.getJob(c, id ?? '', { reason: reason || undefined }), { enabled: id !== null })
  const j = q.data
  return (
    <Drawer open={id !== null} onClose={onClose} title={j?.kind ?? 'Job'} description={j?.tenant_id ? 'Opening a tenant job is recorded in its audit log.' : undefined} width={560}>
      {q.isPending ? (
        <div className="flex flex-col gap-3">
          <Skeleton className="h-4 w-2/3" />
          <Skeleton className="h-4 w-1/2" />
          <Skeleton className="h-40" />
        </div>
      ) : q.isError ? (
        <ProblemNotice error={q.error} onRetry={() => void q.refetch()} />
      ) : j ? (
        <div className="flex flex-col gap-5">
          <div className="flex items-center gap-2">
            <JobStatusBadge status={j.status} />
            <span className="text-xs text-fg-subtle">
              Attempt {j.attempts} of {j.max_attempts}
            </span>
          </div>
          <KeyValue
            items={[
              { label: 'Job id', value: j.id, mono: true, copy: j.id },
              { label: 'Tenant', value: <TenantRef id={j.tenant_id} byId={byId} globalLabel="Platform" /> },
              { label: 'Run at', value: <DateTime value={j.run_at} format="datetime" /> },
              { label: 'Created', value: <DateTime value={j.created_at} format="datetime" /> },
              { label: 'Finished', value: j.finished_at ? <DateTime value={j.finished_at} format="datetime" /> : null },
              { label: 'Repeats every', value: j.every ? goDuration(j.every) : null },
              { label: 'Unique key', value: j.unique_key || null, mono: true },
              { label: 'Locked by', value: j.locked_by || null, mono: true },
            ]}
          />
          {j.last_error ? <p className="whitespace-pre-wrap break-words rounded-md bg-down/8 px-3 py-2 font-mono text-xs text-down">{j.last_error}</p> : null}
          <div>
            <p className="mb-1.5 text-xs font-medium text-fg-subtle">Payload</p>
            <JsonViewer value={j.payload ?? null} expandDepth={2} maxHeight={360} />
          </div>
        </div>
      ) : null}
    </Drawer>
  )
}
