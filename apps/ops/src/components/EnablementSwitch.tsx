import { useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { ProblemError, describeError } from '@owletly/sdk'
import { ops } from '@owletly/sdk/modules/ops'
import { useOwletlyClient } from '@owletly/sdk/react'
import { ConfirmDialog, Field, Spinner, Switch, Textarea, useToast } from '@owletly/ui'

export interface EnablementSwitchProps {
  tenantId: string
  tenantName: string
  moduleId: string
  moduleName: string
  enabled: boolean
  disabled?: boolean
  /** Shown as the switch's accessible name. */
  label?: string
}

/**
 * Turns one module on or off for one tenant (PUT /ops/v1/tenants/{tid}/modules/{module}). Turning a
 * module off asks for a reason; when other enabled modules depend on it, the API answers 422
 * `dependents_enabled` and the operator can force it after reading which ones.
 */
export function EnablementSwitch({ tenantId, tenantName, moduleId, moduleName, enabled, disabled, label }: EnablementSwitchProps) {
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const { toast } = useToast()
  const [busy, setBusy] = useState(false)
  const [confirm, setConfirm] = useState<{ next: boolean; force: boolean; detail?: string } | null>(null)
  const [reason, setReason] = useState('')

  async function apply(next: boolean, force: boolean) {
    setBusy(true)
    try {
      const res = await ops.setTenantModule(client, tenantId, moduleId, next, { force: force || undefined, reason: reason.trim() || undefined })
      toast({ tone: 'ok', title: `${moduleName} ${res.enabled ? 'turned on' : 'turned off'} for ${tenantName}` })
      void qc.invalidateQueries({ queryKey: ['ops', 'tenants'] })
      void qc.invalidateQueries({ queryKey: ['ops', 'tenant-modules'] })
      void qc.invalidateQueries({ queryKey: ['ops', 'modules'] })
      void qc.invalidateQueries({ queryKey: ['ops', 'overview'] })
      void qc.invalidateQueries({ queryKey: ['ops', 'audit'] })
    } finally {
      setBusy(false)
    }
  }

  return (
    <span className="inline-flex items-center gap-2">
      {busy ? <Spinner label="Saving" /> : null}
      <Switch
        checked={enabled}
        disabled={disabled || busy}
        aria-label={label ?? `${moduleName} for ${tenantName}`}
        onCheckedChange={(next) => {
          setReason('')
          if (!next) {
            setConfirm({ next, force: false })
            return
          }
          apply(true, false).catch((e) => {
            toast({ tone: 'down', title: `Could not turn on ${moduleName}`, description: describeError(e) })
          })
        }}
      />
      <ConfirmDialog
        open={confirm !== null}
        onClose={() => setConfirm(null)}
        tone="danger"
        title={confirm?.force ? `Turn off ${moduleName} anyway?` : `Turn off ${moduleName} for ${tenantName}?`}
        description={
          confirm?.force ? (
            <>{confirm.detail} Modules that depend on it stop working properly for this tenant.</>
          ) : (
            <>Its pages and API answer 403 for {tenantName} until it is turned back on. Data is kept.</>
          )
        }
        confirmLabel={confirm?.force ? 'Turn off anyway' : `Turn off ${moduleName}`}
        onConfirm={async () => {
          if (!confirm) return
          try {
            await apply(confirm.next, confirm.force)
          } catch (e) {
            if (e instanceof ProblemError && e.is('dependents_enabled') && !confirm.force) {
              // Keep the dialog open, now offering to force it.
              setConfirm({ next: false, force: true, detail: e.detail ?? 'Other enabled modules depend on it.' })
              throw new Error(e.detail ?? 'Other enabled modules depend on it.', { cause: e })
            }
            throw e
          }
        }}
      >
        <Field label="Reason" help="Recorded in the tenant’s audit log.">
          <Textarea rows={2} value={reason} onChange={(e) => setReason(e.target.value)} />
        </Field>
      </ConfirmDialog>
    </span>
  )
}
