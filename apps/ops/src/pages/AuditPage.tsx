import { useState } from 'react'
import { useSearchParams } from 'react-router'
import { FilterX } from 'lucide-react'
import { AUDIT_ACTOR_TYPES, ops, opsKeys, type AuditActorType, type AuditEntry } from '@owletly/sdk/modules/ops'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, Button, DataTable, DateTime, Drawer, Field, Input, KeyValue, PageContainer, PageHeader, Select, type Column } from '@owletly/ui'
import { AuditDiff, actionLabel, actorLabel, auditReason } from '../components/AuditTrail'
import { ProblemNotice } from '../components/QueryState'
import { ScopePicker } from '../components/ScopePicker'
import { useAuditedPaged } from '../lib/paged'
import { useAccessReason } from '../lib/access'
import { TenantRef, useTenantLookup } from '../lib/tenants'

const TEXT_FILTERS = [
  { key: 'action', label: 'Action starts with', placeholder: 'ops.kill_switch' },
  { key: 'actor', label: 'Actor id', placeholder: 'user id or job:…' },
  { key: 'resource', label: 'Resource', placeholder: 'platform.tenant' },
  { key: 'resource_id', label: 'Resource id', placeholder: 'shield:global' },
] as const

/** Who an entry's actor is, in words: the filter's options. `agent` is the owlKEEPER autopilot (ADR-0030). */
const ACTOR_TYPE_LABEL: Record<AuditActorType, string> = {
  user: 'People',
  api_key: 'API keys and assistants',
  agent: 'Autopilot (agent)',
  system: 'System (jobs and events)',
  platform_admin: 'Owletly operators',
}

const isActorType = (v: string): v is AuditActorType => (AUDIT_ACTOR_TYPES as readonly string[]).includes(v)

/** datetime-local value (read as Asia/Dhaka wall time) ⇄ RFC 3339 with +06:00. */
function toRfc3339(local: string): string | undefined {
  if (!local) return undefined
  return `${local.length === 16 ? `${local}:00` : local}+06:00`
}
function fromRfc3339(v: string | null): string {
  if (!v) return ''
  const m = /^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2})/.exec(v)
  return m?.[1] ?? ''
}

/** Who changed what, when and from where. Read-only; tenant-filtered views are themselves audited. */
export function AuditPage() {
  const [params, setParams] = useSearchParams()
  const { reason } = useAccessReason()
  const { byId } = useTenantLookup()
  const [open, setOpen] = useState<AuditEntry | null>(null)
  const modules = useOwletlyQuery(opsKeys.modules(), (c, { signal }) => ops.listModules(c, { signal }), { staleTime: 60_000 })
  const get = (k: string) => params.get(k) ?? ''
  const set = (k: string, v: string | null) => {
    const sp = new URLSearchParams(params)
    if (v) sp.set(k, v)
    else sp.delete(k)
    setParams(sp, { replace: true })
  }
  const tenantId = params.get('tenant_id')
  const filter = {
    action: get('action') || undefined,
    module: get('module') || undefined,
    actor: get('actor') || undefined,
    actor_type: isActorType(get('actor_type')) ? (get('actor_type') as AuditActorType) : undefined,
    resource: get('resource') || undefined,
    resource_id: get('resource_id') || undefined,
    tenant_id: tenantId ?? undefined,
    from: get('from') || undefined,
    to: get('to') || undefined,
    limit: 50,
  }
  const active = Object.entries(filter).filter(([k, v]) => k !== 'limit' && v).length
  const q = useAuditedPaged(opsKeys.audit({ ...filter, reason }), (c, cursor) => ops.listAudit(c, { ...filter, cursor, reason: tenantId ? reason || undefined : undefined }))

  const columns: Column<AuditEntry>[] = [
    { id: 'at', header: 'When', cell: (e) => <span className="whitespace-nowrap text-xs text-fg-muted" title={e.at}><DateTime value={e.at} format="datetime" /></span> },
    {
      id: 'actor',
      header: 'Who',
      cell: (e) => (
        <span className="flex min-w-0 items-center gap-1.5">
          <span className="truncate text-fg">{actorLabel(e.actor)}</span>
          {e.actor?.type && e.actor.type !== 'user' ? <Badge>{e.actor.type.replace(/_/g, ' ')}</Badge> : null}
        </span>
      ),
    },
    {
      id: 'action',
      header: 'Did',
      cell: (e) => (
        <span className="flex min-w-0 flex-col">
          <span className="text-fg">{actionLabel(e.action)}</span>
          <span className="truncate font-mono text-2xs text-fg-subtle">{e.action}</span>
        </span>
      ),
    },
    {
      id: 'resource',
      header: 'On',
      hideOnMobile: true,
      cell: (e) => (
        <span className="flex min-w-0 flex-col">
          <span className="font-mono text-xs text-fg-muted">{e.resource}</span>
          <span className="truncate font-mono text-2xs text-fg-subtle" title={e.resource_id}>{e.resource_id}</span>
        </span>
      ),
    },
    { id: 'tenant', header: 'Tenant', hideOnMobile: true, cell: (e) => <TenantRef id={e.tenant_id} byId={byId} globalLabel="Platform" /> },
    { id: 'reason', header: 'Reason', hideOnMobile: true, cell: (e) => <span className="line-clamp-2 max-w-64 text-xs text-fg-muted">{auditReason(e) ?? ''}</span> },
  ]

  return (
    <PageContainer width="wide">
      <PageHeader title="Audit log" description="Every change on Owletly, with before and after. Newest first; times in Asia/Dhaka." />
      <div className="mb-4 grid gap-3 rounded-lg border border-line bg-surface p-4 sm:grid-cols-2 lg:grid-cols-4">
        <Field label="Module">
          <Select
            value={get('module')}
            onChange={(e) => set('module', e.target.value || null)}
            options={[{ value: '', label: 'Every module' }, ...(modules.data?.data ?? []).map((m) => ({ value: m.manifest.id, label: m.manifest.name }))]}
          />
        </Field>
        <Field label="Actor type">
          <Select
            value={isActorType(get('actor_type')) ? get('actor_type') : ''}
            onChange={(e) => set('actor_type', e.target.value || null)}
            options={[{ value: '', label: 'Every actor' }, ...AUDIT_ACTOR_TYPES.map((a) => ({ value: a, label: ACTOR_TYPE_LABEL[a] }))]}
          />
        </Field>
        {TEXT_FILTERS.map((f) => (
          <FilterInput key={f.key} label={f.label} placeholder={f.placeholder} value={get(f.key)} onCommit={(v) => set(f.key, v || null)} />
        ))}
        <Field label="From">
          <Input type="datetime-local" value={fromRfc3339(params.get('from'))} onChange={(e) => set('from', toRfc3339(e.target.value) ?? null)} />
        </Field>
        <Field label="To">
          <Input type="datetime-local" value={fromRfc3339(params.get('to'))} onChange={(e) => set('to', toRfc3339(e.target.value) ?? null)} />
        </Field>
        <div className="flex flex-col justify-end gap-2 sm:col-span-2 lg:col-span-4 lg:flex-row lg:items-end lg:justify-between">
          <ScopePicker value={tenantId} onChange={(v) => set('tenant_id', v)} label="Tenant" />
          <div className="flex items-center gap-3">
            {tenantId ? <span className="text-xs text-fg-subtle">Reading one tenant’s audit log is itself audited.</span> : null}
            <Button size="sm" variant="ghost" icon={<FilterX />} disabled={!active} onClick={() => setParams({}, { replace: true })}>
              Clear filters
            </Button>
          </div>
        </div>
      </div>
      {q.isError ? <ProblemNotice error={q.error} onRetry={() => void q.refetch()} className="mb-4" /> : null}
      <div className="overflow-hidden rounded-lg border border-line bg-surface">
        <DataTable
          columns={columns}
          rows={q.isError ? [] : q.rows}
          getRowId={(e) => e.id}
          loading={q.isPending}
          density="compact"
          hasMore={q.hasNextPage}
          onLoadMore={() => void q.fetchNextPage()}
          loadingMore={q.isFetchingNextPage}
          onRowClick={setOpen}
          selectedId={open?.id}
          empty={active ? 'No audit entries match these filters.' : 'Nothing has been audited yet.'}
          caption="Audit log"
        />
      </div>
      <Drawer open={open !== null} onClose={() => setOpen(null)} title={open ? actionLabel(open.action) : ''} description={open ? <span className="font-mono">{open.action}</span> : undefined} width={640}>
        {open ? (
          <div className="flex flex-col gap-5">
            <KeyValue
              items={[
                { label: 'When', value: <DateTime value={open.at} format="datetime" /> },
                { label: 'Who', value: `${actorLabel(open.actor)} (${open.actor?.type ?? 'unknown'})` },
                { label: 'Actor id', value: open.actor?.id || null, mono: true, copy: open.actor?.id || undefined },
                { label: 'Tenant', value: <TenantRef id={open.tenant_id} byId={byId} globalLabel="Platform" /> },
                { label: 'Resource', value: open.resource, mono: true },
                { label: 'Resource id', value: open.resource_id || null, mono: true, copy: open.resource_id || undefined },
                { label: 'Reason', value: auditReason(open) },
                { label: 'IP', value: open.ip || null, mono: true },
                { label: 'Request id', value: open.request_id || null, mono: true, copy: open.request_id || undefined },
              ]}
            />
            <div>
              <p className="mb-2 text-xs font-medium text-fg-subtle">Before and after</p>
              <AuditDiff entry={open} />
            </div>
          </div>
        ) : null}
      </Drawer>
    </PageContainer>
  )
}

/** A text filter that applies on Enter or blur, so typing does not refetch on every key. */
function FilterInput({ label, placeholder, value, onCommit }: { label: string; placeholder: string; value: string; onCommit: (v: string) => void }) {
  const [draft, setDraft] = useState(value)
  const [seen, setSeen] = useState(value)
  if (seen !== value) {
    setSeen(value)
    setDraft(value)
  }
  return (
    <Field label={label}>
      <Input
        value={draft}
        placeholder={placeholder}
        spellCheck={false}
        onChange={(e) => setDraft(e.target.value)}
        onBlur={() => draft.trim() !== value && onCommit(draft.trim())}
        onKeyDown={(e) => {
          if (e.key === 'Enter') onCommit(draft.trim())
        }}
      />
    </Field>
  )
}
