import { useQueryClient } from '@tanstack/react-query'
import { OctagonX } from 'lucide-react'
import { ops, opsKeys } from '@owletly/sdk/modules/ops'
import { useOwletlyClient, useOwletlyQuery } from '@owletly/sdk/react'
import { Button, Card, CardHeader, DateTime, useToast } from '@owletly/ui'
import { AuditTrail } from '../../components/AuditTrail'
import { ScopePicker, useScopeLabel } from '../../components/ScopePicker'
import { useCan } from '../../lib/access'
import { TenantRef, useTenantLookup } from '../../lib/tenants'
import { KillSwitchPanel, type KillSwitchPolicy } from '../../panels/KillSwitchPanel'
import type { ModuleTabProps } from './ModuleDetailPage'

export function KillSwitchTab({ module: m, tenantId, setTenantId }: ModuleTabProps) {
  const id = m.manifest.id
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const can = useCan()
  const { toast } = useToast()
  const { byId } = useTenantLookup()
  const scopeLabel = useScopeLabel(tenantId)
  const q = useOwletlyQuery(opsKeys.killSwitches(id), (c, { signal }) => ops.moduleKillSwitches(c, id, { signal }), { initialData: { data: m.kill_switches }, refetchInterval: 15_000 })
  const switches = q.data?.data ?? []
  // Kill-switch policy lives in the ops settings (platform-wide). Without it the panel makes no promise.
  const policyQ = useOwletlyQuery(opsKeys.settings('ops', null), (c, { signal }) => ops.getSettings(c, 'ops', null, { signal }), {
    staleTime: 60_000,
    enabled: !m.protected,
  })
  const eff = policyQ.data?.effective
  const policy: KillSwitchPolicy | undefined = eff
    ? {
        autoIncident: eff.auto_incident_on_kill_switch !== false,
        severity: typeof eff.auto_incident_severity === 'string' ? eff.auto_incident_severity : undefined,
        twoPersonRule: eff.require_incident_for_global_kill === true,
      }
    : undefined

  const afterChange = () => {
    void qc.invalidateQueries({ queryKey: ['ops', 'kill-switches'] })
    void qc.invalidateQueries({ queryKey: ['ops', 'modules'] })
    void qc.invalidateQueries({ queryKey: opsKeys.overview() })
    void qc.invalidateQueries({ queryKey: ['ops', 'incidents'] })
    void qc.invalidateQueries({ queryKey: ['ops', 'audit'] })
  }

  return (
    <div className="grid gap-4 xl:grid-cols-[minmax(0,1fr)_340px]">
      <div className="flex min-w-0 flex-col gap-4">
        {!m.protected ? (
          <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-line bg-surface px-4 py-3">
            <ScopePicker value={tenantId} onChange={setTenantId} label="Stop for" />
            <p className="text-xs text-fg-subtle">Kill one tenant to contain a problem without stopping everyone.</p>
          </div>
        ) : null}
        <KillSwitchPanel
          moduleId={id}
          moduleName={m.manifest.name}
          switches={switches}
          tenantId={tenantId}
          scopeLabel={scopeLabel}
          protectedModule={Boolean(m.protected)}
          readOnly={!can('ops.kill_switch.manage')}
          policy={policy}
          onEngage={async (input) => {
            const ks = await ops.engageKillSwitch(client, id, input)
            toast({ tone: 'down', title: `${m.manifest.name} stopped for ${scopeLabel}`, description: ks.incident_code ? `Incident ${ks.incident_code}` : undefined })
            afterChange()
            return ks
          }}
          onRelease={async (tid, reason) => {
            const res = await ops.releaseKillSwitch(client, id, tid, reason || undefined)
            toast({ tone: 'ok', title: res.released ? `${m.manifest.name} serving ${scopeLabel} again` : 'Nothing was engaged' })
            afterChange()
            return res
          }}
        />
        {switches.length ? (
          <Card>
            <CardHeader title="Engaged switches" description="Every scope where this module is stopped right now." />
            <ul className="divide-y divide-line border-t border-line">
              {switches.map((k) => (
                <li key={k.id} className="flex flex-wrap items-start justify-between gap-3 px-5 py-3">
                  <div className="min-w-0">
                    <p className="flex items-center gap-2 text-sm font-medium text-fg">
                      <OctagonX className="size-4 text-down" aria-hidden="true" />
                      <TenantRef id={k.tenant_id} byId={byId} />
                    </p>
                    <p className="mt-1 text-sm text-fg-muted">{k.reason}</p>
                    <p className="mt-0.5 text-xs text-fg-subtle">
                      {k.engaged_by}, <DateTime value={k.engaged_at} format="relative" />
                    </p>
                  </div>
                  {k.tenant_id !== tenantId ? (
                    <Button size="sm" variant="secondary" onClick={() => setTenantId(k.tenant_id)}>
                      Manage
                    </Button>
                  ) : null}
                </li>
              ))}
            </ul>
          </Card>
        ) : null}
      </div>
      <AuditTrail
        title="Kill-switch history"
        filter={{ resource: 'platform.kill_switch' }}
        match={(e) => {
          // engaged: after.kill_switch.module_id; released (and re-engaged): before.module_id
          const after = e.after as { kill_switch?: { module_id?: string } } | undefined
          const before = e.before as { module_id?: string } | undefined
          return after?.kill_switch?.module_id === id || before?.module_id === id
        }}
      />
    </div>
  )
}
