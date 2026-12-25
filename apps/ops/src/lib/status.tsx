import { CircleCheck, CircleDashed, CircleDot, CircleX, Clock, Loader, RotateCcw, Skull, type LucideIcon } from 'lucide-react'
import type { IncidentSeverity, IncidentStatus, JobStatus, SystemComponent } from '@owletly/sdk/modules/ops'
import { Badge, StatusPill, type HealthStatus, type Tone } from '@owletly/ui'

export const SEVERITY: Record<IncidentSeverity, { tone: Tone; label: string; meaning: string }> = {
  sev1: { tone: 'down', label: 'Sev 1', meaning: 'Platform down or money at risk for many tenants' },
  sev2: { tone: 'down', label: 'Sev 2', meaning: 'A core flow is broken for many tenants' },
  sev3: { tone: 'degraded', label: 'Sev 3', meaning: 'Degraded or broken for some tenants' },
  sev4: { tone: 'neutral', label: 'Sev 4', meaning: 'Minor, with a workaround' },
}

export function SeverityBadge({ severity }: { severity: IncidentSeverity | string }) {
  const s = SEVERITY[severity as IncidentSeverity]
  return <Badge tone={s?.tone ?? 'neutral'}>{s?.label ?? severity}</Badge>
}

export const INCIDENT_STATUS: Record<IncidentStatus, { label: string; tone: Tone }> = {
  investigating: { label: 'Investigating', tone: 'down' },
  identified: { label: 'Identified', tone: 'degraded' },
  monitoring: { label: 'Monitoring', tone: 'info' },
  resolved: { label: 'Resolved', tone: 'ok' },
}

export function IncidentStatusBadge({ status, draft }: { status: IncidentStatus | string; draft?: boolean }) {
  if (draft) return <Badge tone="accent">Draft</Badge>
  const s = INCIDENT_STATUS[status as IncidentStatus]
  return <Badge tone={s?.tone ?? 'neutral'}>{s?.label ?? status}</Badge>
}

const JOB: Record<JobStatus, { tone: Tone; icon: LucideIcon; label: string }> = {
  pending: { tone: 'neutral', icon: Clock, label: 'Pending' },
  running: { tone: 'info', icon: Loader, label: 'Running' },
  done: { tone: 'ok', icon: CircleCheck, label: 'Done' },
  failed: { tone: 'degraded', icon: RotateCcw, label: 'Failed, retrying' },
  dead: { tone: 'down', icon: Skull, label: 'Dead' },
}

/** Who opened an incident, from its source: an operator, a kill switch, the demo seed or a module (the Incidents port: the autopilot's anomaly stop). */
export function incidentSourceLabel(source: string, moduleId?: string): string {
  switch (source) {
    case 'kill_switch':
      return 'Kill switch'
    case 'seed':
      return 'Demo seed'
    case 'module':
      return moduleId ? `Opened automatically by module ${moduleId}` : 'Opened automatically by a module'
    case 'manual':
    case '':
      return 'Opened by an operator'
  }
  return source
}

export const JOB_STATUSES: JobStatus[] = ['pending', 'running', 'failed', 'dead', 'done']

export function JobStatusBadge({ status }: { status: string }) {
  const s = JOB[status as JobStatus]
  if (!s) return <Badge>{status}</Badge>
  const Icon = s.icon
  return (
    <Badge tone={s.tone} icon={<Icon aria-hidden="true" />}>
      {s.label}
    </Badge>
  )
}

export function jobStatusLabel(status: string): string {
  return JOB[status as JobStatus]?.label ?? status
}

/** Health of a dependency (postgres, nats, redis, brain). "disabled" is not configured, which is fine. */
export function ComponentPill({ c }: { c: SystemComponent | undefined }) {
  if (!c) return <StatusPill status="unknown" />
  if (c.status === 'disabled') return <StatusPill status="neutral" label="Not configured" />
  return <StatusPill status={c.status as HealthStatus} />
}

/** Module health with the kill switch taking precedence: a killed module is down on purpose. */
export function ModuleHealthPill({ status, killed }: { status: string; killed?: boolean }) {
  if (killed) return <StatusPill status="down" label="Killed" />
  return <StatusPill status={(['ok', 'degraded', 'down'].includes(status) ? status : 'unknown') as HealthStatus} />
}

export const TENANT_STATUS: Record<string, { tone: Tone; icon: LucideIcon; label: string }> = {
  active: { tone: 'ok', icon: CircleCheck, label: 'Active' },
  suspended: { tone: 'down', icon: CircleX, label: 'Suspended' },
  archived: { tone: 'neutral', icon: CircleDashed, label: 'Archived' },
}

export function TenantStatusBadge({ status }: { status: string }) {
  const s = TENANT_STATUS[status] ?? { tone: 'neutral' as Tone, icon: CircleDot, label: status }
  const Icon = s.icon
  return (
    <Badge tone={s.tone} icon={<Icon aria-hidden="true" />}>
      {s.label}
    </Badge>
  )
}

/** Labels for the platform dependencies in GET /system components. */
export const COMPONENT_LABEL: Record<string, { name: string; role: string }> = {
  postgres: { name: 'PostgreSQL', role: 'Every module’s data, the outbox and the job queue' },
  nats: { name: 'NATS JetStream', role: 'Event delivery between modules' },
  redis: { name: 'Redis', role: 'Cache, rate limits and idempotency' },
  brain: { name: 'AI service', role: 'owlKEEPER’s agent, embeddings and scoring (owletly-brain)' },
}
