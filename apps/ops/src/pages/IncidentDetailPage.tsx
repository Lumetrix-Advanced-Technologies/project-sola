import { useState } from 'react'
import { Link, useNavigate, useParams } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { BookOpen, CheckCircle2, ChevronLeft, Pencil, RotateCcw, Trash2 } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { ops, opsKeys, type Incident, type IncidentSeverity, type IncidentStatus, type PatchIncidentInput } from '@owletly/sdk/modules/ops'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Button, Card, CardBody, CardHeader, ConfirmDialog, DateTime, Dialog, EmptyState, Field, Input, KeyValue, PageContainer, PageHeader, Select, Textarea, buttonClass, cn, useToast } from '@owletly/ui'
import { AuditTrail } from '../components/AuditTrail'
import { ModuleName } from '../components/ModuleName'
import { PageSkeleton, ProblemNotice } from '../components/QueryState'
import { NO_PERMISSION, useCan } from '../lib/access'
import { INCIDENT_STATUS, IncidentStatusBadge, SEVERITY, SeverityBadge } from '../lib/status'
import { TenantRef, useTenantLookup } from '../lib/tenants'

const OPEN_STATUSES: IncidentStatus[] = ['investigating', 'identified', 'monitoring']

export function IncidentDetailPage() {
  const { code = '' } = useParams()
  const q = useOwletlyQuery(opsKeys.incident(code), (c, { signal }) => ops.getIncident(c, code, { signal }), { refetchInterval: 20_000 })
  if (q.isError && q.error instanceof ProblemError && q.error.status === 404) {
    return (
      <PageContainer width="narrow">
        <EmptyState
          size="lg"
          title={`No incident ${code}`}
          description="It may have been a draft that was dismissed."
          action={
            <Link to="/incidents" className={buttonClass({ variant: 'primary' })}>
              All incidents
            </Link>
          }
        />
      </PageContainer>
    )
  }
  return (
    <PageContainer width="wide">
      {q.isPending ? (
        <>
          <PageHeader title={code} crumbs={<Back />} />
          <PageSkeleton tiles={0} />
        </>
      ) : !q.data ? (
        <>
          <PageHeader title={code} crumbs={<Back />} />
          <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
        </>
      ) : (
        <IncidentBody inc={q.data} />
      )}
    </PageContainer>
  )
}

function Back() {
  return (
    <Link to="/incidents" className="inline-flex items-center gap-1 hover:text-fg">
      <ChevronLeft className="size-4" aria-hidden="true" />
      Incidents
    </Link>
  )
}

function IncidentBody({ inc }: { inc: Incident }) {
  const qc = useQueryClient()
  const navigate = useNavigate()
  const { toast } = useToast()
  const can = useCan()
  const manage = can('ops.incident.manage')
  const { byId } = useTenantLookup()
  const resolved = inc.status === 'resolved'
  const [note, setNote] = useState('')
  const [nextStatus, setNextStatus] = useState<IncidentStatus | ''>('')
  const [resolveOpen, setResolveOpen] = useState(false)
  const [rootCause, setRootCause] = useState(inc.root_cause ?? '')
  const [resolveNote, setResolveNote] = useState('')
  const [dismissOpen, setDismissOpen] = useState(false)
  const [editOpen, setEditOpen] = useState(false)
  // A postmortem file for this incident, if someone has written one (kb/logbook/incidents/INC-NNNN-*.md).
  const kb = useOwletlyQuery(opsKeys.kb(), (c, { signal }) => ops.listKb(c, { signal }), { staleTime: 5 * 60_000, retry: false })
  const postmortem = kb.data?.data.find((e) => e.kind === 'file' && e.path.startsWith(`logbook/incidents/${inc.code}`))

  const refresh = (next?: Incident) => {
    if (next) qc.setQueryData(opsKeys.incident(inc.code), next)
    void qc.invalidateQueries({ queryKey: ['ops', 'incidents'] })
    void qc.invalidateQueries({ queryKey: opsKeys.overview() })
    void qc.invalidateQueries({ queryKey: ['ops', 'audit'] })
  }
  const append = useOwletlyMutation((c, v: { note: string; status?: IncidentStatus }) => ops.appendIncidentTimeline(c, inc.code, v), { onSuccess: refresh })
  const patch = useOwletlyMutation((c, v: PatchIncidentInput) => ops.patchIncident(c, inc.code, v), { onSuccess: refresh })
  const resolve = useOwletlyMutation((c, v: { root_cause?: string; note?: string }) => ops.resolveIncident(c, inc.code, v), { onSuccess: refresh })
  const dismiss = useOwletlyMutation((c) => ops.deleteIncident(c, inc.code))

  const timeline = [...inc.timeline].sort((a, b) => b.at.localeCompare(a.at))

  return (
    <>
      <PageHeader
        crumbs={<Back />}
        title={inc.title}
        description={inc.summary || undefined}
        meta={
          <>
            <span className="font-mono text-sm text-fg">{inc.code}</span>
            <SeverityBadge severity={inc.severity} />
            <IncidentStatusBadge status={inc.status} />
            {inc.draft ? <IncidentStatusBadge status={inc.status} draft /> : null}
            <span className="text-xs text-fg-subtle">
              Opened by {inc.opened_by}, <DateTime value={inc.opened_at} format="relative" />
            </span>
          </>
        }
        actions={
          <div className="flex flex-wrap gap-2">
            <Button icon={<Pencil />} disabled={!manage} title={manage ? undefined : NO_PERMISSION} onClick={() => setEditOpen(true)}>
              Edit
            </Button>
            {resolved ? (
              <Button icon={<RotateCcw />} disabled={!manage || patch.isPending} loading={patch.isPending} onClick={() => patch.mutate({ status: 'investigating', note: 'Reopened' })}>
                Reopen
              </Button>
            ) : (
              <Button variant="primary" icon={<CheckCircle2 />} disabled={!manage || inc.draft} title={inc.draft ? 'Confirm the draft first' : undefined} onClick={() => setResolveOpen(true)}>
                Resolve
              </Button>
            )}
          </div>
        }
      />

      {inc.draft ? (
        <div role="status" className="mb-6 flex flex-wrap items-center justify-between gap-3 rounded-lg border border-accent/40 bg-accent-soft px-4 py-3">
          <p className="text-sm text-fg">
            This draft was opened {inc.source === 'kill_switch' ? 'automatically when a kill switch was engaged' : 'automatically'}. Confirm it to treat it as a real incident, or dismiss it if the stop was planned or a test.
          </p>
          <div className="flex gap-2">
            <Button size="sm" variant="ghost" icon={<Trash2 />} disabled={!manage} onClick={() => setDismissOpen(true)}>
              Dismiss draft
            </Button>
            <Button size="sm" variant="primary" disabled={!manage} loading={patch.isPending} onClick={() => patch.mutate({ draft: false })}>
              Confirm incident
            </Button>
          </div>
        </div>
      ) : null}
      {patch.error ? <ProblemNotice error={patch.error} compact className="mb-4" /> : null}

      <div className="grid gap-8 xl:grid-cols-[minmax(0,1fr)_360px]">
        <section aria-labelledby="tl-h" className="min-w-0">
          <h2 id="tl-h" className="mb-3 font-display text-lg font-medium text-fg">
            Timeline
          </h2>
          {!resolved ? (
            <Card className="mb-5">
              <CardBody>
                <form
                  className="flex flex-col gap-3"
                  onSubmit={(e) => {
                    e.preventDefault()
                    if (!note.trim()) return
                    append.mutate(
                      { note: note.trim(), status: nextStatus || undefined },
                      {
                        onSuccess: () => {
                          setNote('')
                          setNextStatus('')
                          toast({ tone: 'ok', title: 'Update posted', description: inc.code })
                        },
                      },
                    )
                  }}
                >
                  <Field label="Post an update" help="What you know now, what you are doing, when the next update is. No customer data.">
                    <Textarea rows={3} value={note} disabled={!manage} onChange={(e) => setNote(e.target.value)} placeholder="Steadfast confirmed an outage on their side; bookings are queued and retry every 5 minutes." />
                  </Field>
                  <div className="flex flex-wrap items-center justify-between gap-3">
                    <Select
                      aria-label="Move to status"
                      size="sm"
                      value={nextStatus}
                      disabled={!manage}
                      onChange={(e) => setNextStatus(e.target.value as IncidentStatus | '')}
                      options={[{ value: '', label: `Keep status (${INCIDENT_STATUS[inc.status]?.label ?? inc.status})` }, ...OPEN_STATUSES.filter((s) => s !== inc.status).map((s) => ({ value: s, label: `Move to ${INCIDENT_STATUS[s].label.toLowerCase()}` }))]}
                    />
                    <Button type="submit" variant="primary" size="sm" loading={append.isPending} disabled={!manage || !note.trim()}>
                      Post update
                    </Button>
                  </div>
                  {append.error ? <ProblemNotice error={append.error} compact /> : null}
                </form>
              </CardBody>
            </Card>
          ) : null}
          {inc.root_cause ? (
            <div className="mb-5 rounded-lg border border-ok/30 bg-ok/6 px-4 py-3">
              <p className="text-xs font-medium text-fg-subtle">Root cause</p>
              <p className="mt-1 whitespace-pre-wrap text-sm text-fg">{inc.root_cause}</p>
            </div>
          ) : null}
          {timeline.length === 0 ? (
            <p className="text-sm text-fg-subtle">No updates yet.</p>
          ) : (
            <ol className="relative ml-2 border-l border-line">
              {timeline.map((t, i) => (
                <li key={`${t.at}-${i}`} className="relative pb-6 pl-6 last:pb-0">
                  <span
                    className={cn('absolute -left-[5px] top-1.5 size-2.5 rounded-full border-2 border-bg', t.status === 'resolved' ? 'bg-ok' : t.status ? 'bg-fg-muted' : 'bg-line-strong')}
                    aria-hidden="true"
                  />
                  <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-fg-subtle">
                    <DateTime value={t.at} format="datetime" />
                    <span className="text-fg-muted">{t.author}</span>
                    {t.status ? <IncidentStatusBadge status={t.status} /> : null}
                  </div>
                  <p className="mt-1 whitespace-pre-wrap text-sm text-fg">{t.note}</p>
                </li>
              ))}
            </ol>
          )}
        </section>

        <aside className="flex min-w-0 flex-col gap-4">
          <Card>
            <CardHeader title="Details" />
            <CardBody>
              <KeyValue
                items={[
                  { label: 'Module', value: inc.module_id ? <ModuleName id={inc.module_id} to={`/modules/${inc.module_id}`} /> : 'Platform-wide' },
                  { label: 'Scope', value: <TenantRef id={inc.tenant_id} byId={byId} /> },
                  { label: 'Source', value: inc.source === 'kill_switch' ? 'Kill switch' : inc.source === 'seed' ? 'Demo seed' : 'Opened by an operator' },
                  { label: 'Opened', value: <DateTime value={inc.opened_at} format="datetime" /> },
                  { label: 'Resolved', value: inc.resolved_at ? <DateTime value={inc.resolved_at} format="datetime" /> : null },
                  { label: 'Last update', value: <DateTime value={inc.updated_at} format="relative" /> },
                ]}
              />
            </CardBody>
          </Card>
          <Card>
            <CardHeader title="Postmortem" description="Blameless, in the knowledge base, within 5 working days of resolving a Sev 1 or Sev 2." />
            <CardBody className="flex flex-col gap-2 text-sm">
              {postmortem ? (
                <Link to={`/kb/${postmortem.path}`} className="inline-flex items-center gap-2 font-medium text-fg underline underline-offset-2">
                  <BookOpen className="size-4" aria-hidden="true" />
                  {postmortem.title}
                </Link>
              ) : (
                <p className="text-fg-muted">
                  None yet. Copy the <Link to="/kb/logbook/incidents/TEMPLATE.md" className="underline underline-offset-2 hover:text-fg">template</Link> to <span className="font-mono text-xs">kb/logbook/incidents/{inc.code}-short-slug.md</span>.
                </p>
              )}
              <Link to="/kb/runbooks/incident-response.md" className="text-fg-muted underline underline-offset-2 hover:text-fg">
                Incident response runbook
              </Link>
              {inc.module_id ? (
                <Link to={`/kb/architecture/modules/${inc.module_id}.md`} className="text-fg-muted underline underline-offset-2 hover:text-fg">
                  {inc.module_id} module runbook
                </Link>
              ) : null}
            </CardBody>
          </Card>
          <AuditTrail title="Incident history" filter={{ resource: 'platform.incident', resource_id: inc.id }} />
        </aside>
      </div>

      <ConfirmDialog
        open={resolveOpen}
        onClose={() => setResolveOpen(false)}
        title={`Resolve ${inc.code}?`}
        description="Merchants are no longer affected. The incident closes with a final timeline entry."
        size="md"
        confirmLabel="Resolve incident"
        onConfirm={async () => {
          await resolve.mutateAsync({ root_cause: rootCause.trim() || undefined, note: resolveNote.trim() || undefined })
          toast({ tone: 'ok', title: `${inc.code} resolved` })
        }}
      >
        <Field label="Root cause" help="One or two sentences. The postmortem goes deeper.">
          <Textarea rows={3} value={rootCause} onChange={(e) => setRootCause(e.target.value)} />
        </Field>
        <Field label="Final note">
          <Textarea rows={2} value={resolveNote} onChange={(e) => setResolveNote(e.target.value)} placeholder="Bookings drained; error rate back to baseline for 30 minutes." />
        </Field>
      </ConfirmDialog>

      <ConfirmDialog
        open={dismissOpen}
        onClose={() => setDismissOpen(false)}
        tone="danger"
        title={`Dismiss draft ${inc.code}?`}
        description="The draft is deleted. Use this when the kill switch was planned or a test. The kill switch itself is not released."
        confirmLabel="Dismiss draft"
        onConfirm={async () => {
          await dismiss.mutateAsync()
          toast({ tone: 'ok', title: `Draft ${inc.code} dismissed` })
          navigate('/incidents', { replace: true })
          // The incident no longer exists: drop it instead of refetching a 404.
          qc.removeQueries({ queryKey: opsKeys.incident(inc.code) })
          refresh()
        }}
      />

      <EditIncidentDialog open={editOpen} inc={inc} onClose={() => setEditOpen(false)} onSave={async (v) => void (await patch.mutateAsync(v))} />
    </>
  )
}

function EditIncidentDialog({ open, inc, onClose, onSave }: { open: boolean; inc: Incident; onClose: () => void; onSave: (v: PatchIncidentInput) => Promise<void> }) {
  const [title, setTitle] = useState(inc.title)
  const [severity, setSeverity] = useState<IncidentSeverity>(inc.severity)
  const [summary, setSummary] = useState(inc.summary)
  const [error, setError] = useState<unknown>(null)
  const [saving, setSaving] = useState(false)
  const changes: PatchIncidentInput = {}
  if (title.trim() !== inc.title) changes.title = title.trim()
  if (severity !== inc.severity) changes.severity = severity
  if (summary.trim() !== inc.summary) changes.summary = summary.trim()
  const fe = error instanceof ProblemError ? error.fieldErrors() : {}
  return (
    <Dialog
      open={open}
      onClose={onClose}
      title={`Edit ${inc.code}`}
      description="Severity changes are recorded on the timeline and in the audit log."
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button
            variant="primary"
            loading={saving}
            disabled={!Object.keys(changes).length}
            onClick={async () => {
              setSaving(true)
              setError(null)
              try {
                await onSave(changes)
                onClose()
              } catch (e) {
                setError(e)
              } finally {
                setSaving(false)
              }
            }}
          >
            Save changes
          </Button>
        </>
      }
    >
      <form className="flex flex-col gap-4" onSubmit={(e) => e.preventDefault()}>
        <Field label="Title" error={fe.title}>
          <Input value={title} onChange={(e) => setTitle(e.target.value)} maxLength={200} />
        </Field>
        <Field label="Severity" error={fe.severity}>
          <Select value={severity} onChange={(e) => setSeverity(e.target.value as IncidentSeverity)} options={Object.entries(SEVERITY).map(([k, s]) => ({ value: k, label: `${s.label}: ${s.meaning}` }))} />
        </Field>
        <Field label="Summary" error={fe.summary}>
          <Textarea rows={3} value={summary} onChange={(e) => setSummary(e.target.value)} />
        </Field>
        {error ? <ProblemNotice error={error} compact shownOnFields={['title', 'severity', 'summary']} /> : null}
      </form>
    </Dialog>
  )
}
