import { Link } from 'react-router'
import { useQueries } from '@tanstack/react-query'
import { OctagonX } from 'lucide-react'
import { ops, type TenantModule, type TenantRow } from '@owletly/sdk/modules/ops'
import { useOwletlyClient } from '@owletly/sdk/react'
import { Badge, DataTable, Tooltip, type Column } from '@owletly/ui'
import { EnablementSwitch } from '../../components/EnablementSwitch'
import { ProblemNotice } from '../../components/QueryState'
import { NO_PERMISSION, useCan } from '../../lib/access'
import { count } from '../../lib/format'
import { TenantStatusBadge } from '../../lib/status'
import { LOOKUP_MAX, useTenantLookup } from '../../lib/tenants'
import type { ModuleTabProps } from './ModuleDetailPage'

interface Row extends TenantRow {
  state: TenantModule | undefined
  loading: boolean
}

/** This module for every tenant: on or off, killed or not, with the switch to change it. */
export function TenantsTab({ module: m }: ModuleTabProps) {
  const id = m.manifest.id
  const client = useOwletlyClient()
  const can = useCan()
  const manage = can('ops.tenant.manage')
  const { tenants, isPending, isError, error, refetch, truncated } = useTenantLookup()
  // GET /tenants/{tid}/modules is not a tenant-data read (enablement only), so it is not audited.
  const states = useQueries({
    queries: tenants.map((t) => ({
      queryKey: ['ops', 'tenant-modules', t.id],
      queryFn: ({ signal }: { signal: AbortSignal }) => ops.tenantModules(client, t.id, { signal }),
      staleTime: 15_000,
    })),
  })
  const rows: Row[] = tenants.map((t, i) => ({ ...t, state: states[i]?.data?.data.find((s) => s.module_id === id), loading: Boolean(states[i]?.isPending) }))
  const enabled = rows.filter((r) => r.state?.enabled).length

  const columns: Column<Row>[] = [
    {
      id: 'tenant',
      header: 'Tenant',
      cell: (r) => (
        <Link to={`/tenants/${r.id}`} className="min-w-0 hover:underline">
          <span className="font-medium text-fg">{r.name}</span> <span className="font-mono text-2xs text-fg-subtle">{r.slug}</span>
        </Link>
      ),
    },
    { id: 'status', header: 'Status', hideOnMobile: true, cell: (r) => <TenantStatusBadge status={r.status} /> },
    { id: 'plan', header: 'Plan', hideOnMobile: true, cell: (r) => <span className="capitalize text-fg-muted">{r.plan}</span> },
    {
      id: 'killed',
      header: 'Kill switch',
      cell: (r) =>
        r.state?.killed ? (
          <Badge tone="down" icon={<OctagonX />}>
            {r.state.killed_scope === 'global' ? 'Killed for all' : 'Killed'}
          </Badge>
        ) : (
          <span className="text-fg-faint">None</span>
        ),
    },
    {
      id: 'enabled',
      header: 'Enabled',
      align: 'right',
      cell: (r) =>
        r.loading || !r.state ? (
          <span className="text-xs text-fg-subtle">{r.loading ? 'Loading' : 'Unknown'}</span>
        ) : (
          <Tooltip content={m.protected ? 'Protected platform module: always on' : manage ? (r.state.enabled ? 'Turn off for this tenant' : 'Turn on for this tenant') : NO_PERMISSION}>
            <span>
              <EnablementSwitch tenantId={r.id} tenantName={r.name} moduleId={id} moduleName={m.manifest.name} enabled={r.state.enabled} disabled={!manage || Boolean(m.protected)} />
            </span>
          </Tooltip>
        ),
    },
  ]

  return (
    <div className="flex flex-col gap-3">
      <p className="text-sm text-fg-muted">
        {m.manifest.name} is on for {count(enabled)} of {count(rows.length)} tenants
        {m.manifest.depends_on.length ? `. It needs ${m.manifest.depends_on.join(', ')} on for the same tenant.` : '.'}
        {truncated ? ` Showing the first ${LOOKUP_MAX.toLocaleString('en')} tenants.` : ''}
      </p>
      {isError ? <ProblemNotice error={error} onRetry={() => void refetch()} /> : null}
      <div className="overflow-hidden rounded-lg border border-line bg-surface">
        <DataTable columns={columns} rows={rows} getRowId={(r) => r.id} loading={isPending} density="compact" empty="No tenants yet." caption={`Enablement of ${m.manifest.name} per tenant`} />
      </div>
    </div>
  )
}
