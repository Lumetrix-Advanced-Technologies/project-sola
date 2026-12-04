import { useState, type ReactNode } from 'react'
import { Link } from 'react-router'
import { Play, TriangleAlert } from 'lucide-react'
import { ProblemError, describeError } from '@owletly/sdk'
import type { ActionResult, ActionView, RunActionInput } from '@owletly/sdk/modules/ops'
import { Badge, Button, Card, CardBody, CardHeader, ConfirmDialog, DateTime, EmptyState, Field, JsonViewer, SchemaForm, Textarea, type JSONSchema } from '@owletly/ui'
import { ProblemNotice } from '../components/QueryState'
import { hasInputFields, markSecrets } from '../lib/schema'

export interface ActionScope {
  /** Tenant chosen for tenant-scoped actions (null = none chosen yet). */
  tenantId: string | null
  /** Display name and slug of that tenant, for confirmations. */
  tenantName?: string
  tenantSlug?: string
}

export interface ActionsPanelProps {
  moduleId: string
  actions: ActionView[]
  scope: ActionScope
  /** POST /ops/v1/modules/{id}/actions/{key}. `confirm` is true for dangerous actions. */
  onRun: (key: string, input: RunActionInput) => Promise<ActionResult>
  readOnly?: boolean
  readOnlyReason?: string
}

/**
 * One card per manifest action. Inputs come from the action's JSON Schema. Tenant-scoped actions run
 * for the tenant picked above the list; dangerous ones need a reason and the target typed out.
 */
export function ActionsPanel({ moduleId, actions, scope, onRun, readOnly = false, readOnlyReason }: ActionsPanelProps) {
  if (actions.length === 0) {
    return (
      <Card>
        <EmptyState size="sm" title="No actions" description="This module's manifest declares no operator actions." />
      </Card>
    )
  }
  return (
    <div className="flex flex-col gap-4">
      {actions.map((a) => (
        <ActionCard key={a.key} moduleId={moduleId} action={a} scope={scope} onRun={onRun} readOnly={readOnly} readOnlyReason={readOnlyReason} />
      ))}
    </div>
  )
}

type Outcome = { ok: true; data: ActionResult } | { ok: false; error: unknown }

function ActionCard({ moduleId, action, scope, onRun, readOnly, readOnlyReason }: { moduleId: string; action: ActionView; scope: ActionScope; onRun: ActionsPanelProps['onRun']; readOnly: boolean; readOnlyReason?: string }) {
  const [pendingInput, setPendingInput] = useState<{ input: unknown } | null>(null)
  const [reason, setReason] = useState('')
  const [running, setRunning] = useState(false)
  const [outcome, setOutcome] = useState<Outcome | null>(null)
  const schema = action.input_schema ? markSecrets(action.input_schema as JSONSchema) : undefined
  const hasInput = hasInputFields(schema)
  const tenantScoped = action.scope === 'tenant'
  const needsTenant = tenantScoped && !scope.tenantId
  const targetLabel: ReactNode = tenantScoped ? (scope.tenantName ?? 'the chosen tenant') : 'every tenant'
  const confirmText = tenantScoped ? (scope.tenantSlug ?? moduleId) : moduleId
  const blocked = readOnly || !action.runnable || needsTenant
  const blockedWhy = readOnly ? readOnlyReason : !action.runnable ? 'This module does not run actions on this API replica.' : needsTenant ? 'Choose a tenant above to run this action.' : undefined

  async function run(input: unknown, confirm: boolean) {
    setRunning(true)
    setOutcome(null)
    try {
      const data = await onRun(action.key, { input, confirm, reason: reason.trim() || undefined, tenant_id: tenantScoped ? scope.tenantId : undefined })
      setOutcome({ ok: true, data })
    } catch (e) {
      setOutcome({ ok: false, error: e })
      throw e
    } finally {
      setRunning(false)
    }
  }

  // Safe actions run straight from the form; dangerous ones go through typed confirmation first.
  const request = (input: unknown) => {
    if (blocked) {
      setOutcome({ ok: false, error: new Error(blockedWhy ?? 'This action cannot run right now.') })
      return
    }
    if (action.dangerous) {
      setReason('')
      setPendingInput({ input })
    } else {
      void run(input, false).catch(() => undefined)
    }
  }

  return (
    <Card className={action.dangerous ? 'border-down/30' : undefined}>
      <CardHeader
        title={action.title}
        description={action.description}
        actions={
          <div className="flex flex-wrap items-center justify-end gap-1.5">
            <Badge>{tenantScoped ? 'One tenant' : 'All tenants'}</Badge>
            {action.dangerous ? (
              <Badge tone="down" icon={<TriangleAlert />}>
                Dangerous
              </Badge>
            ) : null}
          </div>
        }
      >
        <p className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-2xs text-fg-subtle">
          <span className="font-mono">{action.key}</span>
          {action.last_run ? (
            <span>
              Last run by {action.last_run.actor}, <DateTime value={action.last_run.at} format="relative" />
              {action.last_run.ok ? '' : ' (failed)'}
            </span>
          ) : (
            <span>Never run</span>
          )}
        </p>
      </CardHeader>
      <CardBody className="flex flex-col gap-4">
        {blockedWhy && !readOnly ? <p className="text-sm text-fg-muted">{blockedWhy}</p> : null}
        {hasInput && schema ? (
          <SchemaForm
            schema={schema}
            requireChanges={false}
            showDiff={false}
            readOnly={readOnly}
            submitting={running}
            submitVariant={action.dangerous ? 'danger' : 'primary'}
            submitLabel={action.dangerous ? `Review ${action.title.toLowerCase()}` : action.title}
            onSubmit={({ value }) => request(value)}
          />
        ) : (
          <div>
            <Button variant={action.dangerous ? 'danger' : 'secondary'} icon={<Play />} loading={running} disabled={blocked} title={blockedWhy} onClick={() => request(undefined)}>
              {action.dangerous ? `Review ${action.title.toLowerCase()}` : action.title}
            </Button>
          </div>
        )}
        {outcome ? (
          outcome.ok ? (
            <div className="flex flex-col gap-2 rounded-md border border-line bg-surface-2/60 p-3">
              <p className="text-sm text-fg">
                {outcome.data.ok ? 'Finished' : 'Finished with problems'} in {outcome.data.duration_ms} ms
                {outcome.data.tenant_id ? ` for ${scope.tenantName ?? 'the tenant'}` : ''}.{' '}
                <Link to={`/audit?resource=action&resource_id=${encodeURIComponent(action.key)}`} className="text-fg-muted underline underline-offset-2 hover:text-fg">
                  See the audit entry
                </Link>
              </p>
              {outcome.data.result !== undefined && outcome.data.result !== null ? <JsonViewer value={outcome.data.result} maxHeight={280} /> : null}
            </div>
          ) : outcome.error instanceof ProblemError ? (
            <ProblemNotice error={outcome.error} compact />
          ) : (
            <p role="alert" className="text-sm text-down">
              {describeError(outcome.error)}
            </p>
          )
        ) : null}
      </CardBody>
      <ConfirmDialog
        open={pendingInput !== null}
        onClose={() => setPendingInput(null)}
        tone="danger"
        size="md"
        title={`${action.title}?`}
        description={<>This runs immediately for {targetLabel} and cannot be undone from here. It is audited with your reason.</>}
        requireText={confirmText}
        confirmLabel={action.title}
        onConfirm={async () => {
          if (!pendingInput) return
          if (reason.trim().length < 3) throw new Error('Give a reason: it is recorded in the audit log next to this run.')
          await run(pendingInput.input, true)
          setPendingInput(null)
        }}
      >
        <div className="flex flex-col gap-4">
          {pendingInput?.input !== undefined ? <JsonViewer value={pendingInput.input} maxHeight={200} copyable={false} /> : null}
          <Field label="Reason" required help="Recorded in the audit log.">
            <Textarea rows={2} value={reason} onChange={(e) => setReason(e.target.value)} />
          </Field>
        </div>
      </ConfirmDialog>
    </Card>
  )
}
