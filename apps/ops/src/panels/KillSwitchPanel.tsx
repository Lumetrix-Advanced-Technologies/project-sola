import { useState, type ReactNode } from 'react'
import { Link } from 'react-router'
import { Lock, OctagonX, Power, Siren } from 'lucide-react'
import type { ID } from '@owletly/sdk'
import type { KillSwitch, KillSwitchInput, ReleaseResult } from '@owletly/sdk/modules/ops'
import { Button, Card, CardBody, CardHeader, ConfirmDialog, DateTime, Field, Input, Textarea } from '@owletly/ui'

export interface KillSwitchPanelProps {
  moduleId: string
  moduleName: string
  /** Engaged switches for this module (global has tenant_id null). */
  switches: KillSwitch[]
  /** The layer the operator is looking at: null = global, or one tenant. */
  tenantId?: ID | null
  scopeLabel: ReactNode
  /** Platform-tier / protected modules can never be killed (422 kill_switch_forbidden). */
  protectedModule?: boolean
  /** POST /ops/v1/modules/{id}/kill-switch */
  onEngage: (input: KillSwitchInput) => Promise<KillSwitch | void>
  /** DELETE /ops/v1/modules/{id}/kill-switch?tenant_id= */
  onRelease: (tenantId: ID | null, reason: string) => Promise<ReleaseResult | void>
  readOnly?: boolean
  /**
   * Kill-switch policy from the ops settings, so the operator knows the consequences before engaging.
   * Omitted while it loads (or when it cannot be read): the panel then makes no promise either way.
   */
  policy?: KillSwitchPolicy
}

export interface KillSwitchPolicy {
  /** auto_incident_on_kill_switch: engaging without an incident opens a DRAFT incident. */
  autoIncident: boolean
  /** auto_incident_severity of that draft. */
  severity?: string
  /** require_incident_for_global_kill: a global kill needs an open incident or a second operator. */
  twoPersonRule: boolean
}

const INCIDENT_CODE = /^INC-\d{4,}$/

/**
 * The emergency stop. Engaging makes every request to the module answer 503 `module_killed`
 * (contract §10) for the chosen scope, so it needs a reason and a typed confirmation. With
 * auto_incident_on_kill_switch on, engaging also opens a draft incident.
 */
export function KillSwitchPanel({ moduleId, moduleName, switches, tenantId = null, scopeLabel, protectedModule = false, onEngage, onRelease, readOnly = false, policy }: KillSwitchPanelProps) {
  const [reason, setReason] = useState('')
  const [incident, setIncident] = useState('')
  const [approver, setApprover] = useState('')
  const [releaseReason, setReleaseReason] = useState('')
  const [confirmEngage, setConfirmEngage] = useState(false)
  const [confirmRelease, setConfirmRelease] = useState(false)
  const [last, setLast] = useState<{ kind: 'engaged'; ks: KillSwitch } | { kind: 'released'; res: ReleaseResult } | null>(null)
  const engaged = switches.find((s) => s.tenant_id === tenantId) ?? null
  const globalKill = tenantId !== null ? switches.find((s) => s.tenant_id === null) : undefined
  const incidentInvalid = incident.trim() !== '' && !INCIDENT_CODE.test(incident.trim().toUpperCase())
  // The server also accepts an INC-NNNN code written in the reason.
  const linksIncident = (incident.trim() !== '' && !incidentInvalid) || /\bINC-\d{4,}\b/i.test(reason)
  const needsApproval = tenantId === null && Boolean(policy?.twoPersonRule) && !linksIncident && approver.trim() === ''

  if (protectedModule) {
    return (
      <Card>
        <CardHeader title="Kill switch" />
        <CardBody>
          <p className="flex items-start gap-2 text-sm text-fg-muted">
            <Lock className="mt-0.5 size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
            {moduleName} is a protected platform module. It can never be killed or disabled, so operators can always sign in and reach this console.
          </p>
        </CardBody>
      </Card>
    )
  }

  return (
    <Card className={engaged ? 'border-down/50' : undefined}>
      <CardHeader title="Kill switch" description={<>Stops {moduleName} for {scopeLabel}: its API answers 503 and its workers pause. Webhooks keep being verified and stored.</>} />
      <CardBody className="flex flex-col gap-4">
        {globalKill ? <p className="rounded-md bg-down/10 px-3 py-2 text-sm text-down">This module is killed for all tenants, which overrides any tenant setting.</p> : null}
        {last?.kind === 'engaged' && last.ks.incident_code ? (
          <p role="status" className="flex items-start gap-2 rounded-md border border-accent/40 bg-accent-soft px-3 py-2.5 text-sm text-fg">
            <Siren className="mt-0.5 size-4 shrink-0 text-accent-strong" aria-hidden="true" />
            <span>
              {last.ks.incident_created ? 'A draft incident was opened and linked: ' : 'Linked to incident '}
              <Link to={`/incidents/${last.ks.incident_code}`} className="font-medium underline underline-offset-2">
                {last.ks.incident_code}
              </Link>
              {last.ks.incident_created ? '. Confirm it to notify, or dismiss it if this was a test.' : '.'}
            </span>
          </p>
        ) : null}
        {last?.kind === 'released' ? (
          <p role="status" className="rounded-md border border-ok/30 bg-ok/8 px-3 py-2.5 text-sm text-fg">
            {last.res.released ? `Released. ${moduleName} is serving ${typeof scopeLabel === 'string' ? scopeLabel : 'this scope'} again.` : 'Nothing was engaged at this scope.'}
            {last.res.incident_codes.length ? (
              <>
                {' '}A note was added to{' '}
                {last.res.incident_codes.map((c, i) => (
                  <span key={c}>
                    {i ? ', ' : ''}
                    <Link to={`/incidents/${c}`} className="font-medium underline underline-offset-2">
                      {c}
                    </Link>
                  </span>
                ))}
                .
              </>
            ) : null}
          </p>
        ) : null}
        {engaged ? (
          <div className="flex flex-col gap-3 rounded-lg border border-down/30 bg-down/8 p-4">
            <div className="flex items-center gap-2 text-sm font-medium text-down">
              <OctagonX className="size-4" aria-hidden="true" />
              Engaged for {scopeLabel}
            </div>
            <p className="text-sm text-fg">{engaged.reason}</p>
            <p className="text-xs text-fg-subtle">
              By {engaged.engaged_by}, <DateTime value={engaged.engaged_at} format="relative" />
              {engaged.incident_code ? (
                <>
                  {', incident '}
                  <Link to={`/incidents/${engaged.incident_code}`} className="underline underline-offset-2 hover:text-fg">
                    {engaged.incident_code}
                  </Link>
                </>
              ) : null}
            </p>
            <div>
              <Button
                variant="secondary"
                icon={<Power />}
                disabled={readOnly}
                onClick={() => {
                  setReleaseReason('')
                  setConfirmRelease(true)
                }}
              >
                Release kill switch
              </Button>
            </div>
          </div>
        ) : (
          <>
            <Field label="Reason" required help="Shown to other operators, copied into the incident and recorded in the audit log.">
              <Textarea rows={2} maxLength={500} value={reason} onChange={(e) => setReason(e.target.value)} placeholder="Courier API returning bad statuses; stopping dispatch" disabled={readOnly} />
            </Field>
            <div className="grid gap-4 sm:grid-cols-2">
              <Field label="Existing incident" help="Link it instead of opening a new draft." error={incidentInvalid ? 'Use the code, like INC-0007.' : undefined}>
                <Input value={incident} onChange={(e) => setIncident(e.target.value)} placeholder="INC-0007" disabled={readOnly} spellCheck={false} />
              </Field>
              {tenantId === null ? (
                <Field label="Approved by" help="A second operator, when the two-person rule is on.">
                  <Input value={approver} onChange={(e) => setApprover(e.target.value)} placeholder="their email" disabled={readOnly} autoComplete="off" />
                </Field>
              ) : null}
            </div>
            {policy ? <PolicyNotice policy={policy} linksIncident={linksIncident} global={tenantId === null} needsApproval={needsApproval} /> : null}
            <div>
              <Button variant="danger" icon={<OctagonX />} disabled={readOnly || reason.trim().length < 5 || incidentInvalid || needsApproval} onClick={() => setConfirmEngage(true)}>
                Engage kill switch
              </Button>
            </div>
          </>
        )}
      </CardBody>
      <ConfirmDialog
        open={confirmEngage}
        onClose={() => setConfirmEngage(false)}
        tone="danger"
        title={`Stop ${moduleName}?`}
        description={<>Every request to {moduleName} for {scopeLabel} fails with 503 until someone releases the switch. This is audited.</>}
        requireText={moduleId}
        confirmLabel={`Stop ${moduleName}`}
        onConfirm={async () => {
          const ks = await onEngage({
            reason: reason.trim(),
            tenant_id: tenantId,
            incident_code: incident.trim() ? incident.trim().toUpperCase() : undefined,
            approved_by: approver.trim() || undefined,
          })
          if (ks) setLast({ kind: 'engaged', ks })
          setReason('')
          setIncident('')
          setApprover('')
          setConfirmEngage(false)
        }}
      >
        <div className="flex flex-col gap-2">
          <p className="rounded-md bg-surface-2 px-3 py-2 text-sm text-fg-muted">“{reason.trim()}”</p>
          {policy?.autoIncident && !linksIncident ? (
            <p className="text-sm text-fg-muted">A draft {policy.severity ? `${policy.severity} ` : ''}incident will be opened and linked to this switch.</p>
          ) : null}
        </div>
      </ConfirmDialog>
      <ConfirmDialog
        open={confirmRelease}
        onClose={() => setConfirmRelease(false)}
        title={`Release ${moduleName}?`}
        description={<>{moduleName} starts serving {scopeLabel} again immediately.</>}
        confirmLabel="Release kill switch"
        onConfirm={async () => {
          const res = await onRelease(tenantId, releaseReason.trim())
          if (res) setLast({ kind: 'released', res })
          setConfirmRelease(false)
        }}
      >
        <Field label="Reason" help="Recorded in the audit log and on the linked incident.">
          <Textarea rows={2} value={releaseReason} onChange={(e) => setReleaseReason(e.target.value)} placeholder="Courier statuses back to normal" />
        </Field>
      </ConfirmDialog>
    </Card>
  )
}

function PolicyNotice({ policy, linksIncident, global, needsApproval }: { policy: KillSwitchPolicy; linksIncident: boolean; global: boolean; needsApproval: boolean }) {
  return (
    <ul className="flex flex-col gap-1.5 rounded-md bg-surface-2/60 px-3 py-2.5 text-sm text-fg-muted">
      <li className="flex items-start gap-2">
        <Siren className="mt-0.5 size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
        <span>
          {linksIncident
            ? 'The switch is linked to that incident; no new draft is opened.'
            : policy.autoIncident
              ? `Engaging opens a draft ${policy.severity ? `${policy.severity} ` : ''}incident linked to this switch. Link an existing incident instead to skip it.`
              : 'No incident is opened automatically (auto_incident_on_kill_switch is off). Open one yourself if customers are affected.'}
        </span>
      </li>
      {global && policy.twoPersonRule ? (
        <li className={needsApproval ? 'flex items-start gap-2 text-fg' : 'flex items-start gap-2'}>
          <Lock className="mt-0.5 size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
          <span>The two-person rule is on: a global kill needs an open incident or a second operator in “Approved by” (not you).</span>
        </li>
      ) : null}
    </ul>
  )
}
