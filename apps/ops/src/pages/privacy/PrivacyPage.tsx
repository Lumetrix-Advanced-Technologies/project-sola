import { useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { Archive, ShieldCheck } from 'lucide-react'
import { privacy, privacyKeys, closureCancellable } from '@owletly/sdk/modules/privacy'
import type { ClosureStatus, WorkspaceClosureView, WorkspaceExportView } from '@owletly/sdk/modules/privacy'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, Button, Card, CardBody, CardHeader, ConfirmDialog, DataTable, DateTime, Field, PageContainer, PageHeader, Select, Textarea, useToast, type Column } from '@owletly/ui'
import { ProblemNotice, SectionTitle } from '../../components/QueryState'
import { NO_PERMISSION, useCan } from '../../lib/access'
import { TenantRef, useTenantLookup } from '../../lib/tenants'

/**
 * Privacy (beta E7; kb/runbooks/privacy.md): the merchants' privacy requests as identity records them. Every
 * workspace closure, with the reason a purge is waiting (the owner connection, a failing table) so the operator acts
 * on it, and the recent exports (never the link). A closure is cancelled here on the owner's request to privacy@,
 * with the ticket as the reason; identity audits the operator and tells the owners. Phone and contact erasures are
 * module actions (shield.network_erase_phone, crm.anonymize_contact) on the module pages.
 */
export function PrivacyPage() {
  const can = useCan()
  const [status, setStatus] = useState<'open' | 'all' | ClosureStatus>('open')
  const params = { status: status === 'all' ? undefined : status === 'open' ? (['pending_confirmation', 'scheduled', 'purging'] as ClosureStatus[]) : [status], limit: 100 }
  const closures = useOwletlyQuery(privacyKeys.opsClosures(params), (c, { signal }) => privacy.listClosures(c, params, { signal }), { refetchInterval: 60_000 })
  const exports = useOwletlyQuery(privacyKeys.opsExports(50), (c, { signal }) => privacy.listExports(c, { limit: 50 }, { signal }))
  const { byId } = useTenantLookup()
  const waiting = (closures.data?.data ?? []).filter((c) => c.status === 'purging' && c.error)
  return (
    <PageContainer>
      <PageHeader title="Privacy" description="Merchants' requests about their own workspace: exports and closures, as the identity module records them. Erasures of a phone or a contact are actions on the shield and crm module pages." />
      {waiting.length ? (
        <div role="alert" className="mb-6 rounded-lg border border-degraded/35 bg-degraded/8 px-4 py-3 text-sm text-fg">
          <p className="font-medium">
            {waiting.length} {waiting.length === 1 ? 'purge is' : 'purges are'} waiting
          </p>
          <ul className="mt-1 list-disc pl-5 text-fg-muted">
            {waiting.map((w) => (
              <li key={w.workspace_id}>
                <span className="font-mono text-xs">{w.slug}</span>: {w.error}
              </li>
            ))}
          </ul>
          <p className="mt-1 text-fg-muted">The hourly job tries again; the runbook (kb/runbooks/privacy.md) says what to do when it keeps waiting.</p>
        </div>
      ) : null}
      <Card className="mb-6">
        <CardHeader
          title="Workspace closures"
          description="Requested by an owner, confirmed from an email, deleted 30 days later. Owletly's invoices to the merchant stay (kept)."
          actions={
            <Select size="sm" value={status} onChange={(e) => setStatus(e.target.value as typeof status)} aria-label="Closure status" options={[
              { value: 'open', label: 'In progress' },
              { value: 'all', label: 'Everything' },
              { value: 'pending_confirmation', label: 'Awaiting confirmation' },
              { value: 'scheduled', label: 'Scheduled' },
              { value: 'purging', label: 'Deleting' },
              { value: 'done', label: 'Done' },
              { value: 'cancelled', label: 'Cancelled' },
            ]} />
          }
        />
        <CardBody>
          {closures.isError ? <ProblemNotice error={closures.error} onRetry={() => void closures.refetch()} /> : null}
          <DataTable<WorkspaceClosureView>
            columns={closureColumns(byId, can('ops.tenant.manage'))}
            rows={closures.data?.data}
            loading={closures.isPending}
            getRowId={(r) => r.workspace_id}
            empty={<p className="py-6 text-center text-sm text-fg-muted">No closure {status === 'open' ? 'in progress' : 'with this status'}.</p>}
          />
        </CardBody>
      </Card>
      <SectionTitle description="The most recent exports; the link is the owner's alone and never shown here.">
        <span className="inline-flex items-center gap-2">
          <Archive className="size-4" aria-hidden="true" /> Workspace exports
        </span>
      </SectionTitle>
      {exports.isError ? <ProblemNotice error={exports.error} onRetry={() => void exports.refetch()} /> : null}
      <DataTable<WorkspaceExportView>
        columns={exportColumns(byId)}
        rows={exports.data?.data}
        loading={exports.isPending}
        getRowId={(r) => r.id}
        empty={<p className="py-6 text-center text-sm text-fg-muted">No export yet.</p>}
      />
    </PageContainer>
  )
}

const CLOSURE_LABEL: Record<ClosureStatus, { label: string; tone: 'neutral' | 'info' | 'degraded' | 'down' | 'ok' }> = {
  pending_confirmation: { label: 'Awaiting confirmation', tone: 'info' },
  scheduled: { label: 'Scheduled', tone: 'degraded' },
  purging: { label: 'Deleting', tone: 'down' },
  done: { label: 'Done', tone: 'neutral' },
  cancelled: { label: 'Cancelled', tone: 'ok' },
}

function closureColumns(byId: ReturnType<typeof useTenantLookup>['byId'], canManage: boolean): Column<WorkspaceClosureView>[] {
  return [
    { id: 'workspace', header: 'Workspace', cell: (r) => (r.status === 'done' ? <span className="font-mono text-xs">{r.slug}</span> : <TenantRef id={r.workspace_id} byId={byId} />) },
    { id: 'status', header: 'Status', cell: (r) => <Badge tone={CLOSURE_LABEL[r.status].tone}>{CLOSURE_LABEL[r.status].label}</Badge> },
    { id: 'requested', header: 'Requested', cell: (r) => <DateTime value={r.requested_at} format="date" />, hideOnMobile: true },
    {
      id: 'when',
      header: 'Deletion',
      cell: (r) =>
        r.status === 'done' ? (
          <span>
            <DateTime value={r.executed_at} /> · {r.rows_deleted.toLocaleString()} rows
          </span>
        ) : r.scheduled_for ? (
          <DateTime value={r.scheduled_for} />
        ) : (
          <span className="text-fg-faint">—</span>
        ),
    },
    {
      id: 'notes',
      header: 'Notes',
      hideOnMobile: true,
      cell: (r) => (
        <span className="text-xs text-fg-muted">
          {r.status === 'cancelled' ? `Cancelled by ${r.cancelled_by}${r.cancel_reason ? `: ${r.cancel_reason}` : ''}` : r.error ? r.error : r.status === 'done' && r.kept.length ? `Kept: ${r.kept.join(', ')}` : r.reason || ''}
        </span>
      ),
    },
    { id: 'actions', header: '', align: 'right', cell: (r) => (closureCancellable(r) ? <CancelButton closure={r} canManage={canManage} /> : null) },
  ]
}

function exportColumns(byId: ReturnType<typeof useTenantLookup>['byId']): Column<WorkspaceExportView>[] {
  return [
    { id: 'workspace', header: 'Workspace', cell: (r) => <TenantRef id={r.workspace_id} byId={byId} /> },
    { id: 'status', header: 'Status', cell: (r) => <Badge tone={r.status === 'ready' ? 'ok' : r.status === 'failed' ? 'down' : r.status === 'expired' ? 'neutral' : 'info'}>{r.status}</Badge> },
    { id: 'requested', header: 'Requested', cell: (r) => <DateTime value={r.requested_at} /> },
    { id: 'size', header: 'Size', align: 'right', cell: (r) => (r.size_bytes ? `${(r.size_bytes / 1024).toFixed(0)} KB · ${r.row_count.toLocaleString()} rows` : '—'), hideOnMobile: true },
    { id: 'expires', header: 'Link until', cell: (r) => <DateTime value={r.expires_at} />, hideOnMobile: true },
  ]
}

/** Cancel on the owner's request to privacy@: the ticket is the reason; identity names the operator in the audit log. */
function CancelButton({ closure, canManage }: { closure: WorkspaceClosureView; canManage: boolean }) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const [open, setOpen] = useState(false)
  const [reason, setReason] = useState('')
  const cancel = useOwletlyMutation((c, v: { reason: string }) => privacy.opsCancelClosure(c, closure.workspace_id, v.reason), {
    onSuccess: () => {
      setOpen(false)
      setReason('')
      toast({ title: `Closure of ${closure.slug} cancelled`, description: 'The owners have been told.', tone: 'ok' })
      void qc.invalidateQueries({ queryKey: privacyKeys.all })
    },
  })
  return (
    <>
      <Button size="sm" variant="secondary" icon={<ShieldCheck />} disabled={!canManage} title={canManage ? undefined : NO_PERMISSION} onClick={() => setOpen(true)}>
        Cancel closure
      </Button>
      <ConfirmDialog
        open={open}
        onClose={() => setOpen(false)}
        title={`Cancel closing ${closure.slug}?`}
        description="Only on the owner's request (privacy@). The workspace stays as it is; every owner is told; your name and the reason go to the audit log."
        confirmLabel="Cancel the closure"
        onConfirm={async () => {
          if (reason.trim().length < 3) throw new Error('Give the ticket or the owner’s message as the reason.')
          await cancel.mutateAsync({ reason: reason.trim() })
        }}
      >
        <Field label="Reason (the ticket)" required>
          <Textarea value={reason} onChange={(e) => setReason(e.target.value)} rows={2} maxLength={500} placeholder="PRIV-12: owner wrote to privacy@ on 24 Dec" />
        </Field>
      </ConfirmDialog>
    </>
  )
}
