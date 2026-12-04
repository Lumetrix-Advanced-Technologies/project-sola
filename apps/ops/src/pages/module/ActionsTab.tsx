import { useQueryClient } from '@tanstack/react-query'
import { ops, opsKeys, type ActionView } from '@owletly/sdk/modules/ops'
import { useOwletlyClient } from '@owletly/sdk/react'
import { useToast } from '@owletly/ui'
import { AuditTrail } from '../../components/AuditTrail'
import { ScopePicker } from '../../components/ScopePicker'
import { NO_PERMISSION, useCan } from '../../lib/access'
import { useTenantLookup } from '../../lib/tenants'
import { ActionsPanel } from '../../panels/ActionsPanel'
import type { ModuleTabProps } from './ModuleDetailPage'

export function ActionsTab({ module: m, tenantId, setTenantId }: ModuleTabProps) {
  const id = m.manifest.id
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const can = useCan()
  const { toast } = useToast()
  const { byId } = useTenantLookup()
  const tenant = tenantId ? byId.get(tenantId) : undefined
  // The detail carries runnable + last run; fall back to the manifest while it loads.
  const actions: ActionView[] = m.actions ?? m.manifest.actions.map((a) => ({ ...a, runnable: true, last_run: null }))
  const hasTenantScoped = actions.some((a) => a.scope === 'tenant')

  return (
    <div className="grid gap-4 xl:grid-cols-[minmax(0,1fr)_340px]">
      <div className="flex min-w-0 flex-col gap-4">
        {hasTenantScoped ? (
          <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-line bg-surface px-4 py-3">
            <ScopePicker value={tenantId} onChange={setTenantId} tenantOnly label="Tenant for one-tenant actions" />
            <p className="text-xs text-fg-subtle">All-tenant actions ignore this choice.</p>
          </div>
        ) : null}
        <ActionsPanel
          moduleId={id}
          actions={actions}
          scope={{ tenantId, tenantName: tenant?.name, tenantSlug: tenant?.slug }}
          readOnly={!can('ops.action.run')}
          readOnlyReason={NO_PERMISSION}
          onRun={async (key, input) => {
            const res = await ops.runAction(client, id, key, input)
            toast({ tone: res.ok ? 'ok' : 'degraded', title: res.ok ? 'Action finished' : 'Action finished with problems', description: key })
            void qc.invalidateQueries({ queryKey: opsKeys.module(id), exact: true })
            void qc.invalidateQueries({ queryKey: ['ops', 'audit'] })
            return res
          }}
        />
      </div>
      <AuditTrail title="Recent runs" filter={{ resource: 'action', action: `${id}.` }} />
    </div>
  )
}
