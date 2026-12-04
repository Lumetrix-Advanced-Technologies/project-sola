import { useState } from 'react'
import { Link } from 'react-router'
import { useQueries, useQueryClient } from '@tanstack/react-query'
import { ops, opsKeys, type FlagDetail } from '@owletly/sdk/modules/ops'
import { useOwletlyClient, useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, Card, CardBody, Field, Input, Skeleton } from '@owletly/ui'
import { AuditTrail } from '../../components/AuditTrail'
import { ProblemNotice } from '../../components/QueryState'
import { ScopePicker, useScopeLabel } from '../../components/ScopePicker'
import { NO_PERMISSION, useCan } from '../../lib/access'
import { FlagsPanel } from '../../panels/FlagsPanel'
import type { ModuleTabProps } from './ModuleDetailPage'

export function FlagsTab({ module: m, tenantId, setTenantId }: ModuleTabProps) {
  const id = m.manifest.id
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const can = useCan()
  const canWrite = can('ops.flag.write')
  const scopeLabel = useScopeLabel(tenantId)
  const [reason, setReason] = useState('')

  const q = useOwletlyQuery(opsKeys.flags(id, tenantId), (c, { signal }) => ops.moduleFlags(c, id, tenantId, { signal }))
  const flags = q.data?.data ?? []
  // Each flag's tenant overrides (GET /flags/{key}); a module declares a handful at most.
  const details = useQueries({
    queries: flags.map((f) => ({
      queryKey: opsKeys.flag(f.key),
      queryFn: ({ signal }: { signal: AbortSignal }) => ops.getFlag(client, f.key, { signal }),
      staleTime: 15_000,
    })),
  })
  const byKey = new Map<string, FlagDetail>()
  for (const d of details) if (d.data) byKey.set(d.data.key, d.data)

  return (
    <div className="grid gap-4 xl:grid-cols-[minmax(0,1fr)_340px]">
      <div className="flex min-w-0 flex-col gap-4">
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-line bg-surface px-4 py-3">
          <ScopePicker value={tenantId} onChange={setTenantId} label="Toggling for" />
          <p className="text-xs text-fg-subtle">{tenantId ? 'A tenant override beats the global value.' : 'Global values apply to every tenant without an override.'}</p>
        </div>
        {q.isPending ? (
          <Card>
            <CardBody className="flex flex-col gap-4">
              {Array.from({ length: 3 }, (_, i) => (
                <Skeleton key={i} className="h-12" />
              ))}
            </CardBody>
          </Card>
        ) : q.isError ? (
          <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
        ) : (
          <FlagsPanel
            flags={flags}
            layer={tenantId ? 'tenant' : 'global'}
            scopeLabel={scopeLabel}
            readOnly={!canWrite}
            toolbar={
              canWrite ? (
                <Field label="Reason for changes" help="Optional. Sent with every toggle below and kept in the audit log." inline>
                  <Input size="sm" value={reason} maxLength={300} onChange={(e) => setReason(e.target.value)} placeholder="INC-0003 mitigation" />
                </Field>
              ) : (
                <p className="text-sm text-fg-muted">{NO_PERMISSION}</p>
              )
            }
            extra={(f) => {
              const d = byKey.get(f.key)
              const tenants = d?.overrides.filter((o) => o.tenant_id) ?? []
              if (!tenants.length) return null
              return (
                <div className="mt-2 flex flex-wrap items-center gap-1.5 text-xs">
                  <span className="text-fg-subtle">Tenant overrides:</span>
                  {tenants.slice(0, 6).map((o) => (
                    <Link key={o.tenant_id} to={`?tab=flags&tenant=${o.tenant_id}`} className="rounded-sm outline-none focus-visible:ring-2 focus-visible:ring-focus">
                      <Badge tone={o.enabled ? 'ok' : 'neutral'} title={`Set by ${o.updated_by}`}>
                        {o.slug ?? o.tenant_id?.slice(0, 8)} {o.enabled ? 'on' : 'off'}
                      </Badge>
                    </Link>
                  ))}
                  {tenants.length > 6 ? <span className="text-fg-subtle">and {tenants.length - 6} more</span> : null}
                </div>
              )
            }}
            onChange={async (key, value) => {
              if (value === null) await ops.clearFlag(client, key, tenantId, reason.trim() || undefined)
              else await ops.putFlag(client, { key, value, tenant_id: tenantId, reason: reason.trim() || undefined })
              await qc.invalidateQueries({ queryKey: ['ops', 'flags'] })
              void qc.invalidateQueries({ queryKey: ['ops', 'audit'] })
              void qc.invalidateQueries({ queryKey: opsKeys.module(id), exact: true })
            }}
          />
        )}
      </div>
      <AuditTrail title="Flag history" filter={{ resource: 'platform.feature_flags', action: 'ops.flag' }} match={(e) => e.resource_id.startsWith(`${id}.`)} />
    </div>
  )
}
