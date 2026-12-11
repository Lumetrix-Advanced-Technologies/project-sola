import { useMemo, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { KeyRound, RotateCcw } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { ops, opsKeys, type LayerMeta, type SettingsView } from '@owletly/sdk/modules/ops'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { Badge, Button, Card, CardBody, CardHeader, ConfirmDialog, DateTime, Field, Skeleton, Textarea, splitPointer, useToast, type Change, type JSONSchema } from '@owletly/ui'
import { AuditTrail } from '../../components/AuditTrail'
import { ProblemNotice } from '../../components/QueryState'
import { ScopePicker, useScopeLabel } from '../../components/ScopePicker'
import { auditedKey, useAuditedQuery } from '../../lib/audited'
import { NO_PERMISSION, useAccessReason, useCan } from '../../lib/access'
import { humanPath, plural } from '../../lib/format'
import { globalOnlyPaths, markGlobalOnly, markSecrets } from '../../lib/schema'
import { SettingsPanel } from '../../panels/SettingsPanel'
import type { ModuleTabProps } from './ModuleDetailPage'

/**
 * A merge patch of only what the operator changed: each changed leaf at its path, `null` for a
 * cleared value (removes the key from this layer so the inherited value applies again). Sending the
 * whole form would pin every inherited value into a tenant layer.
 */
export function patchFromChanges(changes: readonly Change[]): Record<string, unknown> {
  const out: Record<string, unknown> = {}
  for (const c of changes) {
    const parts = splitPointer(c.path)
    if (parts.length === 0) continue
    let node = out
    for (const p of parts.slice(0, -1)) {
      const next = node[p]
      if (next === null || typeof next !== 'object' || Array.isArray(next)) node[p] = {}
      node = node[p] as Record<string, unknown>
    }
    const leaf = parts[parts.length - 1] as string
    node[leaf] = c.kind === 'removed' || c.after === undefined ? null : c.after
  }
  return out
}

function LayerLine({ label, meta }: { label: string; meta: LayerMeta | undefined }) {
  if (!meta?.exists) return <span className="text-fg-subtle">{label}: no override</span>
  return (
    <span>
      <span className="text-fg-subtle">{label}: </span>
      <span className="text-fg">version {meta.version}</span>
      {meta.updated_by ? <span className="text-fg-muted">, by {meta.updated_by}</span> : null}
      {meta.updated_at ? (
        <span className="text-fg-muted">
          {' '}
          <DateTime value={meta.updated_at} format="relative" />
        </span>
      ) : null}
    </span>
  )
}

export function SettingsTab({ module: m, tenantId, setTenantId }: ModuleTabProps) {
  const id = m.manifest.id
  const globalOnly = id === 'ops'
  const scope = globalOnly ? null : tenantId
  const scopeLabel = useScopeLabel(scope)
  const { reason: accessReason } = useAccessReason()
  const can = useCan()
  const canWrite = can('ops.settings.write')
  const qc = useQueryClient()
  const { toast } = useToast()
  const [resetOpen, setResetOpen] = useState(false)
  const [resetReason, setResetReason] = useState('')

  // a tenant layer is an audited read: the reason it sends is in the key, so another reason reads (and is recorded) again
  const sentReason = scope ? accessReason : undefined
  const key = auditedKey(opsKeys.settings(id, scope), sentReason)
  const q = useAuditedQuery(key, (c) => ops.getSettings(c, id, scope, { reason: sentReason || undefined }))
  const v = q.data
  // global-only settings (SettingsView.global_only_paths) are refused on a tenant layer: read-only there
  const globalPaths = useMemo(() => globalOnlyPaths(v), [v])
  const schema = useMemo(
    () => markGlobalOnly(markSecrets((v?.schema ?? m.manifest.settings.schema) as JSONSchema), globalPaths, Boolean(scope)),
    [v?.schema, m.manifest.settings.schema, globalPaths, scope],
  )
  const layerMeta = scope ? v?.tenant_meta : v?.global_meta
  // The form starts from what is in force at this scope; only changed leaves are written to this layer.
  const formValue = v?.effective
  const version = `${scope ?? 'global'}:${layerMeta?.version ?? 0}:${v ? 'ready' : 'loading'}`

  const save = useOwletlyMutation((c, input: { values: Record<string, unknown>; reason: string; expected: number }) =>
    ops.patchSettings(c, id, { values: input.values, reason: input.reason || undefined, tenant_id: scope, expected_version: input.expected }),
  )
  const reset = useOwletlyMutation((c, reason: string) => ops.resetSettings(c, id, scope, reason || undefined))

  const afterWrite = (next: SettingsView) => {
    qc.setQueryData(key, next)
    void qc.invalidateQueries({ queryKey: ['ops', 'modules', id, 'settings'] })
    void qc.invalidateQueries({ queryKey: ['ops', 'audit'] })
    void qc.invalidateQueries({ queryKey: opsKeys.module(id), exact: true })
  }

  const overridden = scope && v?.tenant ? Object.keys(v.tenant) : !scope && v?.global ? Object.keys(v.global) : []

  return (
    <div className="grid gap-4 xl:grid-cols-[minmax(0,1fr)_340px]">
      <div className="flex min-w-0 flex-col gap-4">
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-line bg-surface px-4 py-3">
          <ScopePicker value={scope} onChange={setTenantId} globalOnly={globalOnly} label="Editing" />
          <div className="flex flex-col gap-0.5 text-xs">
            <LayerLine label={scope ? 'Tenant layer' : 'Global layer'} meta={layerMeta} />
            {!scope && v ? <span className="text-fg-subtle">{v.tenant_overrides ? `${plural(v.tenant_overrides, 'tenant')} override some of these` : 'No tenant overrides'}</span> : null}
          </div>
        </div>
        {globalOnly ? <p className="text-sm text-fg-muted">Owletly ops settings are platform-wide; there is no tenant layer.</p> : null}
        {scope ? (
          <p className="text-sm text-fg-muted">
            Values below are what {scopeLabel} runs with: defaults, then the global layer, then this tenant’s overrides. Saving writes only what you change to this tenant’s layer. Opening it was recorded in the tenant’s audit log.
          </p>
        ) : null}
        {overridden.length ? (
          <div className="flex flex-wrap items-center gap-1.5 text-xs">
            <span className="text-fg-subtle">Overridden at this layer:</span>
            {overridden.map((k) => (
              <Badge key={k} tone="accent" className="font-mono">
                {k}
              </Badge>
            ))}
          </div>
        ) : null}

        {q.isPending ? (
          <Card>
            <CardBody className="flex flex-col gap-5">
              {Array.from({ length: 5 }, (_, i) => (
                <div key={i} className="flex flex-col gap-2">
                  <Skeleton className="h-4 w-40" />
                  <Skeleton className="h-9 w-full max-w-md" />
                </div>
              ))}
            </CardBody>
          </Card>
        ) : q.isError ? (
          <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
        ) : (
          <SettingsPanel
            schema={schema}
            value={formValue}
            version={version}
            scopeLabel={scope ? scopeLabel : 'all tenants'}
            readOnly={!canWrite}
            description={!canWrite ? NO_PERMISSION : undefined}
            onSave={async ({ changes, reason }) => {
              try {
                const next = await save.mutateAsync({ values: patchFromChanges(changes), reason, expected: layerMeta?.version ?? 0 })
                afterWrite(next)
                toast({ tone: 'ok', title: 'Settings saved', description: `${plural(changes.length, 'change')} for ${scope ? scopeLabel : 'all tenants'}, audited.` })
              } catch (e) {
                if (e instanceof ProblemError && e.is('settings_version_conflict')) {
                  void q.refetch()
                  throw new Error('Someone saved these settings while you were editing. The latest values are loading; review them and save again.', { cause: e })
                }
                throw e
              }
            }}
          />
        )}

        {v && layerMeta?.exists && canWrite ? (
          <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-line px-4 py-3">
            <p className="text-sm text-fg-muted">{scope ? `Drop ${scopeLabel}’s overrides so it follows the global layer again.` : 'Drop the global layer so every tenant falls back to the module defaults (tenant overrides stay).'}</p>
            <Button
              variant="secondary"
              size="sm"
              icon={<RotateCcw />}
              onClick={() => {
                setResetReason('')
                setResetOpen(true)
              }}
            >
              Reset this layer
            </Button>
          </div>
        ) : null}
      </div>

      <div className="flex min-w-0 flex-col gap-4">
        {v && v.secrets.length ? (
          <Card>
            <CardHeader title="Secrets" description="Never shown or audited in full. Typing a new value replaces it; leaving the mask keeps it." />
            <ul className="divide-y divide-line border-t border-line">
              {v.secrets.map((s) => (
                <li key={s.path} className="flex items-center justify-between gap-3 px-4 py-2">
                  <span className="flex min-w-0 items-center gap-2 text-xs text-fg-muted">
                    <KeyRound className="size-3.5 shrink-0 text-fg-subtle" aria-hidden="true" />
                    <span className="truncate" title={s.path}>
                      {humanPath(s.path)}
                    </span>
                  </span>
                  {s.configured ? <Badge tone="ok">Set</Badge> : <Badge>Not set</Badge>}
                </li>
              ))}
            </ul>
          </Card>
        ) : null}
        <AuditTrail title="Settings history" filter={{ resource: 'platform.module_settings', resource_id: `${id}:${scope ?? 'global'}` }} />
      </div>

      <ConfirmDialog
        open={resetOpen}
        onClose={() => setResetOpen(false)}
        tone="danger"
        title={scope ? `Reset ${scopeLabel}’s settings?` : 'Reset the global layer?'}
        description={scope ? 'Every override this tenant has for this module is removed. It immediately runs with the global values.' : 'Every global override is removed. Tenants without their own override run with the module defaults.'}
        requireText={id}
        confirmLabel="Reset layer"
        onConfirm={async () => {
          const next = await reset.mutateAsync(resetReason.trim())
          afterWrite(next)
          toast({ tone: 'ok', title: 'Layer reset', description: scope ? scopeLabel : 'Global layer' })
        }}
      >
        <Field label="Reason" help="Recorded in the audit log.">
          <Textarea rows={2} value={resetReason} onChange={(e) => setResetReason(e.target.value)} />
        </Field>
      </ConfirmDialog>
    </div>
  )
}
