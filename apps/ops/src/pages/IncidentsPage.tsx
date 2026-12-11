import { useState } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { BookOpen, Plus } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { ops, opsKeys, type CreateIncidentInput, type Incident, type IncidentSeverity } from '@owletly/sdk/modules/ops'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Button, DataTable, DateTime, Dialog, Field, Input, PageContainer, PageHeader, Select, TabList, Tabs, Textarea, Tooltip, buttonClass, type Column } from '@owletly/ui'
import { ModuleName } from '../components/ModuleName'
import { ProblemNotice } from '../components/QueryState'
import { NO_PERMISSION, useCan } from '../lib/access'
import { usePaged } from '../lib/paged'
import { IncidentStatusBadge, SEVERITY, SeverityBadge } from '../lib/status'
import { TenantRef, useTenantLookup } from '../lib/tenants'

const VIEWS = ['open', 'drafts', 'resolved', 'all'] as const
type View = (typeof VIEWS)[number]

/** Open incidents first: severity, status and who is on it, with the postmortem trail in the KB. */
export function IncidentsPage() {
  const navigate = useNavigate()
  const can = useCan()
  const { byId } = useTenantLookup()
  const [params, setParams] = useSearchParams()
  const view: View = (VIEWS as readonly string[]).includes(params.get('view') ?? '') ? (params.get('view') as View) : 'open'
  const severity = (params.get('severity') ?? '') as IncidentSeverity | ''
  const [createOpen, setCreateOpen] = useState(false)
  const filter = {
    status: view === 'open' ? ('open' as const) : view === 'resolved' ? ('resolved' as const) : undefined,
    draft: view === 'drafts' ? true : undefined,
    severity: severity || undefined,
    limit: 50,
  }
  const q = usePaged(opsKeys.incidents(filter), (c, cursor, signal) => ops.listIncidents(c, { ...filter, cursor }, { signal }), { refetchInterval: 30_000 })
  const set = (k: string, v: string | null) => {
    const sp = new URLSearchParams(params)
    if (v) sp.set(k, v)
    else sp.delete(k)
    setParams(sp, { replace: true })
  }

  const columns: Column<Incident>[] = [
    { id: 'code', header: 'Incident', cell: (i) => <span className="font-mono text-xs text-fg">{i.code}</span>, width: 104 },
    { id: 'sev', header: 'Severity', cell: (i) => <SeverityBadge severity={i.severity} /> },
    { id: 'status', header: 'Status', cell: (i) => <IncidentStatusBadge status={i.status} draft={i.draft} /> },
    {
      id: 'title',
      header: 'Title',
      cell: (i) => (
        <span className="flex min-w-0 flex-col">
          <span className="line-clamp-1 text-fg">{i.title}</span>
          {i.summary ? <span className="line-clamp-1 text-xs text-fg-subtle">{i.summary}</span> : null}
        </span>
      ),
    },
    { id: 'module', header: 'Module', hideOnMobile: true, cell: (i) => (i.module_id ? <ModuleName id={i.module_id} showId={false} /> : <span className="text-fg-faint">—</span>) },
    { id: 'tenant', header: 'Scope', hideOnMobile: true, cell: (i) => <TenantRef id={i.tenant_id} byId={byId} globalLabel="All tenants" /> },
    {
      id: 'opened',
      header: 'Opened',
      align: 'right',
      cell: (i) => (
        <span className="whitespace-nowrap text-xs text-fg-muted">
          <DateTime value={i.opened_at} format="relative" />
          {i.resolved_at ? (
            <span className="block text-fg-subtle">
              resolved <DateTime value={i.resolved_at} format="relative" />
            </span>
          ) : null}
        </span>
      ),
    },
  ]

  return (
    <PageContainer width="wide">
      <Tabs value={view} onValueChange={(v) => set('view', v === 'open' ? null : v)}>
        <PageHeader
          title="Incidents"
          description="Anything that degrades Owletly for merchants or their customers. Kill switches open drafts here on their own."
          actions={
            <div className="flex flex-wrap gap-2">
              <Link to="/kb/logbook/incidents/README.md" className={buttonClass({ variant: 'ghost' })}>
                <BookOpen className="size-4" aria-hidden="true" />
                <span className="sm:hidden">Logbook</span>
                <span className="hidden sm:inline">Logbook and severity matrix</span>
              </Link>
              <Tooltip content={can('ops.incident.manage') ? 'Open an incident and start its timeline' : NO_PERMISSION}>
                <Button variant="primary" icon={<Plus />} disabled={!can('ops.incident.manage')} onClick={() => setCreateOpen(true)}>
                  Open incident
                </Button>
              </Tooltip>
            </div>
          }
        >
          <div className="flex flex-wrap items-end justify-between gap-3">
            <TabList
              aria-label="Incident view"
              className="border-b-0"
              items={[
                { value: 'open', label: 'Open' },
                { value: 'drafts', label: 'Drafts' },
                { value: 'resolved', label: 'Resolved' },
                { value: 'all', label: 'All' },
              ]}
            />
            <Select
              aria-label="Severity"
              size="sm"
              className="mb-1.5"
              value={severity}
              onChange={(e) => set('severity', e.target.value || null)}
              options={[{ value: '', label: 'Any severity' }, ...Object.entries(SEVERITY).map(([k, s]) => ({ value: k, label: `${s.label}: ${s.meaning}` }))]}
            />
          </div>
        </PageHeader>
      </Tabs>
      {q.isError ? <ProblemNotice error={q.error} onRetry={() => void q.refetch()} className="mb-4" /> : null}
      <div className="overflow-hidden rounded-lg border border-line bg-surface">
        <DataTable
          columns={columns}
          rows={q.isError ? [] : q.rows}
          getRowId={(i) => i.id}
          loading={q.isPending}
          hasMore={q.hasNextPage}
          onLoadMore={() => void q.fetchNextPage()}
          loadingMore={q.isFetchingNextPage}
          onRowClick={(i) => navigate(`/incidents/${i.code}`)}
          empty={view === 'open' ? 'No open incidents. Owletly is running normally.' : view === 'drafts' ? 'No drafts waiting for review.' : 'No incidents match.'}
          caption="Incidents"
        />
      </div>
      <CreateIncidentDialog open={createOpen} onClose={() => setCreateOpen(false)} onCreated={(i) => navigate(`/incidents/${i.code}`)} />
    </PageContainer>
  )
}

function CreateIncidentDialog({ open, onClose, onCreated }: { open: boolean; onClose: () => void; onCreated: (i: Incident) => void }) {
  const qc = useQueryClient()
  const { tenants } = useTenantLookup()
  const modules = useOwletlyQuery(opsKeys.modules(), (c, { signal }) => ops.listModules(c, { signal }), { staleTime: 60_000, enabled: open })
  const empty: CreateIncidentInput = { title: '', severity: 'sev3', module_id: '', tenant_id: null, summary: '' }
  const [form, setForm] = useState<CreateIncidentInput>(empty)
  const create = useOwletlyMutation((c, input: CreateIncidentInput) => ops.createIncident(c, input), {
    onSuccess: (inc) => {
      void qc.invalidateQueries({ queryKey: ['ops', 'incidents'] })
      void qc.invalidateQueries({ queryKey: opsKeys.overview() })
      setForm(empty)
      onClose()
      onCreated(inc)
    },
  })
  const fe = create.error instanceof ProblemError ? create.error.fieldErrors() : {}
  return (
    <Dialog
      open={open}
      onClose={() => {
        create.reset()
        onClose()
      }}
      size="lg"
      title="Open an incident"
      description="It gets the next INC number and starts its timeline now. Use the severity matrix: impact on merchants right now, not how hard the fix is."
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={create.isPending}>
            Cancel
          </Button>
          <Button
            variant="primary"
            loading={create.isPending}
            disabled={form.title.trim().length < 3}
            onClick={() =>
              create.mutate({
                title: form.title.trim(),
                severity: form.severity,
                module_id: form.module_id || undefined,
                tenant_id: form.tenant_id || undefined,
                summary: form.summary?.trim() || undefined,
              })
            }
          >
            Open incident
          </Button>
        </>
      }
    >
      <form className="grid gap-4 sm:grid-cols-2" onSubmit={(e) => e.preventDefault()}>
        <Field label="Title" required error={fe.title} className="sm:col-span-2" help="What merchants experience, in one line.">
          <Input value={form.title} autoFocus maxLength={200} onChange={(e) => setForm((f) => ({ ...f, title: e.target.value }))} placeholder="Steadfast bookings failing for Dhaka tenants" />
        </Field>
        <Field label="Severity" required error={fe.severity}>
          <Select value={form.severity} onChange={(e) => setForm((f) => ({ ...f, severity: e.target.value as IncidentSeverity }))} options={Object.entries(SEVERITY).map(([k, s]) => ({ value: k, label: `${s.label}: ${s.meaning}` }))} />
        </Field>
        <Field label="Module" error={fe.module_id}>
          <Select value={form.module_id ?? ''} onChange={(e) => setForm((f) => ({ ...f, module_id: e.target.value }))} options={[{ value: '', label: 'Platform-wide' }, ...(modules.data?.data ?? []).map((m) => ({ value: m.manifest.id, label: m.manifest.name }))]} />
        </Field>
        <Field label="Affected tenant" error={fe.tenant_id} className="sm:col-span-2" help="Leave on all tenants unless only one business is affected.">
          <Select value={form.tenant_id ?? ''} onChange={(e) => setForm((f) => ({ ...f, tenant_id: e.target.value || null }))} options={[{ value: '', label: 'All tenants' }, ...tenants.map((t) => ({ value: t.id, label: `${t.name} (${t.slug})` }))]} />
        </Field>
        <Field label="Summary" error={fe.summary} className="sm:col-span-2" help="What is affected and what is not. No customer data.">
          <Textarea rows={3} value={form.summary ?? ''} onChange={(e) => setForm((f) => ({ ...f, summary: e.target.value }))} />
        </Field>
        {create.error ? <ProblemNotice error={create.error} compact className="sm:col-span-2" shownOnFields={['title', 'severity', 'module_id', 'tenant_id', 'summary']} /> : null}
      </form>
    </Dialog>
  )
}
