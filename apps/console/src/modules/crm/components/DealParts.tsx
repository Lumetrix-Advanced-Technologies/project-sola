import { useState, type FormEvent } from 'react'
import { Link } from 'react-router'
import { Archive, CalendarClock, Pencil, Plus, Trophy } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { crm, crmKeys, type Contact, type Deal, type Pipeline, type Stage } from '@owletly/sdk/modules/crm'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, Button, ConfirmDialog, DateTime, Dialog, Drawer, Field, Input, KeyValue, Money, Select, Skeleton, Textarea, cn, useToast } from '@owletly/ui'
import { ContactPicker } from '../shared/ContactPicker'
import { formatPhone, minorToTaka, shortDay, takaToMinor } from '../shared/format'
import { NO_PERMISSION, PERM, usePermissions, useTeam, useUserName } from '../shared/permissions'
import { ProblemNotice, fieldError, problemMessage } from '../shared/problem'
import { Bn } from '../shared/ui'
import { useWorkspaceZone, zonePlace } from '../../../lib/zone'
import { ACTIVITY_TYPE, ActivityDialog } from './ActivityDialog'

export const LOST_REASONS = ['Price too high', 'Went with another supplier', 'No reply', 'Timeline did not work', 'Out of stock']

export function usePipelines() {
  return useOwletlyQuery(crmKeys.pipelines(), (c, { signal }) => crm.listPipelines(c, undefined, { signal }), { staleTime: 5 * 60_000 })
}

export function DealStatusBadge({ deal }: { deal: Pick<Deal, 'status' | 'is_stale'> }) {
  if (deal.status === 'won') return <Badge tone="ok" icon={<Trophy aria-hidden="true" />}>Won</Badge>
  if (deal.status === 'lost') return <Badge tone="neutral">Lost</Badge>
  if (deal.is_stale) return <Badge tone="degraded" title="No stage move or activity for a while">Needs follow-up</Badge>
  return <Badge tone="info">Open</Badge>
}

/** After any deal write: refresh the boards, lists, the deal and the contact's timeline. */
export function useDealWritten() {
  const qc = useQueryClient()
  return (d: Deal) => {
    qc.setQueryData(crmKeys.deal(d.id), d)
    void qc.invalidateQueries({ queryKey: ['crm', 'board'] })
    void qc.invalidateQueries({ queryKey: ['crm', 'deals'] })
    void qc.invalidateQueries({ queryKey: crmKeys.summary() })
    void qc.invalidateQueries({ queryKey: crmKeys.timeline(d.contact_id) })
  }
}

// ───────────────────────── create / edit ─────────────────────────

export function DealDialog({ open, onClose, deal, contact, pipelineId, stageId, onSaved }: { open: boolean; onClose: () => void; deal?: Deal; contact?: Contact | null; pipelineId?: string; stageId?: string; onSaved?: (d: Deal) => void }) {
  if (!open) return null
  return <DealBody onClose={onClose} deal={deal} contact={contact} pipelineId={pipelineId} stageId={stageId} onSaved={onSaved} />
}

function DealBody({ onClose, deal, contact, pipelineId, stageId, onSaved }: { onClose: () => void; deal?: Deal; contact?: Contact | null; pipelineId?: string; stageId?: string; onSaved?: (d: Deal) => void }) {
  const { toast } = useToast()
  // a close date is a day of the workspace's zone, the one the pipeline's overdue check uses (BUG-1043)
  const place = zonePlace(useWorkspaceZone())
  const written = useDealWritten()
  const pipelines = usePipelines()
  const team = useTeam()
  const me = usePermissions().userId
  // undefined = untouched: show the deal's (or the given) contact until the person picks another.
  const [picked, setPicked] = useState<Contact | null | undefined>(undefined)
  const linked = useOwletlyQuery(crmKeys.contact(deal?.contact_id ?? ''), (c, { signal }) => crm.getContact(c, deal!.contact_id, { signal }), { enabled: Boolean(deal) && !contact })
  const chosen = picked === undefined ? (contact ?? linked.data ?? null) : picked
  const [title, setTitle] = useState(deal?.title ?? '')
  const [value, setValue] = useState(deal ? minorToTaka(deal.value_minor) : '')
  const [close, setClose] = useState(deal?.expected_close ?? '')
  const [owner, setOwner] = useState(deal ? (deal.owner_user_id ?? '') : (me ?? ''))
  const [notes, setNotes] = useState(deal?.notes ?? '')
  const defaultPipeline = pipelines.data?.data.find((p) => p.is_default) ?? pipelines.data?.data[0]
  const [pid, setPid] = useState(pipelineId ?? '')
  const effectivePid = pid || defaultPipeline?.id || ''
  const pipeline = pipelines.data?.data.find((p) => p.id === effectivePid)
  const openStages = pipeline?.stages.filter((s) => !s.is_won && !s.is_lost) ?? []
  const [sid, setSid] = useState(stageId ?? '')
  const valueMinor = value.trim() ? takaToMinor(value) : 0

  const save = useOwletlyMutation(
    (c) => {
      if (deal)
        return crm.updateDeal(c, deal.id, {
          title: title.trim(),
          value_minor: valueMinor ?? 0,
          expected_close: close || null,
          owner_user_id: owner || null,
          notes: notes.trim(),
          ...(chosen && chosen.id !== deal.contact_id ? { contact_id: chosen.id } : {}),
          version: deal.version,
        })
      return crm.createDeal(c, {
        contact_id: chosen!.id,
        title: title.trim(),
        value_minor: valueMinor ?? 0,
        ...(effectivePid ? { pipeline_id: effectivePid } : {}),
        ...(sid ? { stage_id: sid } : {}),
        ...(close ? { expected_close: close } : {}),
        owner_user_id: owner || null,
        ...(notes.trim() ? { notes: notes.trim() } : {}),
        source: { kind: 'manual' },
      })
    },
    {
      onSuccess: (d) => {
        written(d)
        toast({ title: deal ? 'Deal saved' : `Deal “${d.title}” added to ${d.stage_name}`, tone: 'ok' })
        onSaved?.(d)
        onClose()
      },
    },
  )

  const valid = Boolean(title.trim() && chosen && valueMinor !== null)
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (valid) save.mutate()
  }

  return (
    <Dialog
      open
      size="md"
      onClose={() => !save.isPending && onClose()}
      title={deal ? 'Edit deal' : 'New deal'}
      description={deal ? undefined : 'Wholesale orders, corporate gifts, bulk pre-orders: anything that takes more than one conversation.'}
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={save.isPending}>
            Cancel
          </Button>
          <Button type="submit" form="deal-form" variant="primary" loading={save.isPending} disabled={!valid}>
            {deal ? 'Save deal' : 'Add deal'}
          </Button>
        </>
      }
    >
      <form id="deal-form" onSubmit={submit} className="flex flex-col gap-4">
        <Field label="Contact" required error={fieldError(save.error, 'contact_id')}>
          {deal && picked === undefined && !contact && linked.isPending ? (
            <Skeleton className="h-12" />
          ) : (
            <ContactPicker value={chosen} onChange={setPicked} placeholder="Company or person, by name or phone" />
          )}
        </Field>
        <Field label="Title" required error={fieldError(save.error, 'title')}>
          <Input value={title} onChange={(e) => setTitle(e.target.value)} lang="bn" placeholder="200 Eid panjabis for Aarong Traders" maxLength={200} />
        </Field>
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Value (৳)" error={fieldError(save.error, 'value_minor') ?? (valueMinor === null ? 'Enter an amount in taka' : undefined)}>
            <Input value={value} onChange={(e) => setValue(e.target.value)} inputMode="decimal" className="tabular-nums" placeholder="1,80,000" />
          </Field>
          <Field label="Expected close" help={`${place} date`} error={fieldError(save.error, 'expected_close')}>
            <Input type="date" value={close} onChange={(e) => setClose(e.target.value)} />
          </Field>
          {!deal ? (
            <>
              <Field label="Pipeline">
                <Select
                  value={effectivePid}
                  onChange={(e) => {
                    setPid(e.target.value)
                    setSid('')
                  }}
                  options={(pipelines.data?.data ?? []).map((p) => ({ value: p.id, label: p.name }))}
                />
              </Field>
              <Field label="Stage">
                <Select value={sid || openStages[0]?.id || ''} onChange={(e) => setSid(e.target.value)} options={openStages.map((s) => ({ value: s.id, label: `${s.name} (${s.probability}%)` }))} />
              </Field>
            </>
          ) : null}
          <Field label="Owner">
            <Select value={owner} onChange={(e) => setOwner(e.target.value)} options={[{ value: '', label: 'Nobody (team)' }, ...(team.data ?? []).map((u) => ({ value: u.id, label: u.id === me ? `${u.name} (me)` : u.name }))]} />
          </Field>
        </div>
        <Field label="Notes">
          <Textarea rows={2} value={notes} onChange={(e) => setNotes(e.target.value)} lang="bn" />
        </Field>
        {save.error ? <ProblemNotice error={save.error} compact /> : null}
      </form>
    </Dialog>
  )
}

// ───────────────────────── move with a reason ─────────────────────────

/** Asks why a deal was lost (required when the require_lost_reason setting is on; always offered). */
export function LostReasonDialog({ deal, stage, onClose, onConfirm, pending, error }: { deal: Deal | null; stage: Stage | null; onClose: () => void; onConfirm: (reason: string) => void; pending: boolean; error: unknown }) {
  const [preset, setPreset] = useState(LOST_REASONS[0]!)
  const [text, setText] = useState('')
  if (!deal || !stage) return null
  const reason = preset === 'other' ? text.trim() : preset
  return (
    <Dialog
      open
      size="sm"
      onClose={() => !pending && onClose()}
      title={`Mark “${deal.title}” as lost`}
      description={`It moves to ${stage.name}. You can reopen it later by moving it back.`}
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={pending}>
            Keep it open
          </Button>
          <Button type="submit" form="lost-form" variant="danger" loading={pending} disabled={!reason}>
            Mark as lost
          </Button>
        </>
      }
    >
      <form
        id="lost-form"
        className="flex flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault()
          if (reason) onConfirm(reason)
        }}
      >
        <Field label="Why was it lost?">
          <Select value={preset} onChange={(e) => setPreset(e.target.value)}>
            {LOST_REASONS.map((r) => (
              <option key={r} value={r}>
                {r}
              </option>
            ))}
            <option value="other">Something else</option>
          </Select>
        </Field>
        {preset === 'other' ? (
          <Field label="In your words" required>
            <Input value={text} onChange={(e) => setText(e.target.value)} autoFocus />
          </Field>
        ) : null}
        {error ? <ProblemNotice error={error} compact /> : null}
      </form>
    </Dialog>
  )
}

/**
 * Moving a deal between stages (kanban drop, stage menu): lost stages ask for a reason first; `version`
 * guards against a stale board. Optimistic updates are the caller's (the board patches its columns).
 */
export function useMoveDeal(opts?: { onMoved?: (d: Deal) => void; onFailed?: (e: unknown) => void }) {
  const written = useDealWritten()
  const { toast } = useToast()
  const [pendingLost, setPendingLost] = useState<{ deal: Deal; stage: Stage } | null>(null)
  const move = useOwletlyMutation((c, v: { deal: Deal; stage: Stage; lost_reason?: string }) => crm.moveDeal(c, v.deal.id, { stage_id: v.stage.id, lost_reason: v.lost_reason, version: v.deal.version }), {
    onSuccess: (d, v) => {
      written(d)
      setPendingLost(null)
      toast({ title: d.status === 'won' ? `Won: ${d.title}` : d.status === 'lost' ? `Lost: ${d.title}` : `${d.title} moved to ${v.stage.name}`, tone: d.status === 'won' ? 'ok' : 'neutral' })
      opts?.onMoved?.(d)
    },
    onError: (e, v) => {
      if (!(v.stage.is_lost && e.code === 'lost_reason_required')) {
        toast({ title: `Could not move ${v.deal.title}`, description: problemMessage(e), tone: 'down' })
        opts?.onFailed?.(e)
      }
    },
  })
  const request = (deal: Deal, stage: Stage) => {
    if (deal.stage_id === stage.id) return
    if (stage.is_lost) setPendingLost({ deal, stage })
    else move.mutate({ deal, stage })
  }
  const dialog = (
    <LostReasonDialog
      deal={pendingLost?.deal ?? null}
      stage={pendingLost?.stage ?? null}
      onClose={() => {
        setPendingLost(null)
        move.reset()
      }}
      onConfirm={(reason) => pendingLost && move.mutate({ ...pendingLost, lost_reason: reason })}
      pending={move.isPending}
      error={pendingLost ? move.error : null}
    />
  )
  return { request, dialog, isPending: move.isPending, variables: move.variables }
}

// ───────────────────────── drawer ─────────────────────────

export function DealDrawer({ dealId, onClose }: { dealId: string | null; onClose: () => void }) {
  const perms = usePermissions()
  const userName = useUserName()
  const pipelines = usePipelines()
  const written = useDealWritten()
  const { toast } = useToast()
  const q = useOwletlyQuery(crmKeys.deal(dealId ?? ''), (c, { signal }) => crm.getDeal(c, dealId!, { signal }), { enabled: Boolean(dealId) })
  const acts = { deal_id: dealId ?? '', limit: 50 }
  const activities = useOwletlyQuery(crmKeys.activities(acts), (c, { signal }) => crm.listActivities(c, acts, { signal }), { enabled: Boolean(dealId) })
  const [editing, setEditing] = useState(false)
  const [logging, setLogging] = useState(false)
  const [archiving, setArchiving] = useState(false)
  const mover = useMoveDeal()
  const archive = useOwletlyMutation((c, id: string) => crm.archiveDeal(c, id))
  const d = q.data
  const pipeline: Pipeline | undefined = pipelines.data?.data.find((p) => p.id === d?.pipeline_id)
  const canDeal = perms.can(PERM.dealManage)
  const canAct = perms.can(PERM.activityManage)

  return (
    <Drawer
      open={Boolean(dealId)}
      onClose={onClose}
      width={540}
      title={d ? <Bn>{d.title}</Bn> : 'Deal'}
      description={
        d ? (
          <span className="flex flex-wrap items-center gap-2">
            <DealStatusBadge deal={d} />
            <Money fraction="auto" minor={d.value_minor} currency={d.currency} className="font-medium text-fg" />
            <span>
              in {d.stage_name} ({d.probability}%)
            </span>
          </span>
        ) : undefined
      }
      footer={
        d ? (
          <div className="flex w-full flex-wrap justify-between gap-2">
            <Button variant="ghost" icon={<Archive />} onClick={() => setArchiving(true)} disabled={!canDeal} title={canDeal ? undefined : NO_PERMISSION}>
              Archive
            </Button>
            <div className="flex gap-2">
              <Button variant="secondary" icon={<CalendarClock />} onClick={() => setLogging(true)} disabled={!canAct} title={canAct ? undefined : NO_PERMISSION}>
                Log activity
              </Button>
              <Button variant="primary" icon={<Pencil />} onClick={() => setEditing(true)} disabled={!canDeal} title={canDeal ? undefined : NO_PERMISSION}>
                Edit
              </Button>
            </div>
          </div>
        ) : undefined
      }
    >
      {q.isError ? (
        <ProblemNotice error={q.error} title="This deal could not be loaded" onRetry={() => void q.refetch()} />
      ) : !d ? (
        <div className="flex flex-col gap-3">
          <Skeleton className="h-6 w-2/3" />
          <Skeleton className="h-24" />
          <Skeleton className="h-40" />
        </div>
      ) : (
        <div className="flex flex-col gap-6">
          {pipeline ? (
            <section aria-label="Stage">
              <h3 className="mb-2 text-sm font-medium text-fg">Stage</h3>
              <div className="flex flex-wrap gap-1.5" role="group" aria-label="Move to stage">
                {pipeline.stages.map((s) => {
                  const current = s.id === d.stage_id
                  return (
                    <button
                      key={s.id}
                      type="button"
                      aria-pressed={current}
                      disabled={!canDeal || mover.isPending}
                      onClick={() => mover.request(d, s)}
                      className={cn(
                        'inline-flex h-8 items-center gap-1.5 rounded-md border px-2.5 text-sm outline-none transition-colors focus-visible:ring-2 focus-visible:ring-focus disabled:cursor-not-allowed disabled:opacity-60',
                        current ? 'border-fg bg-inverse text-on-inverse' : 'border-line-strong bg-surface text-fg-muted hover:text-fg',
                      )}
                    >
                      {s.is_won ? <Trophy className="size-3.5" aria-hidden="true" /> : null}
                      {s.name}
                    </button>
                  )
                })}
              </div>
              {d.status === 'lost' && d.lost_reason ? <p className="mt-2 text-sm text-fg-muted">Lost because: {d.lost_reason}</p> : null}
            </section>
          ) : null}
          <KeyValue
            items={[
              {
                label: 'Contact',
                value: d.contact ? (
                  <Link to={`/crm/contacts/${d.contact_id}`} className="font-medium text-fg underline underline-offset-4">
                    <Bn>{d.contact.name || formatPhone(d.contact.phone)}</Bn>
                  </Link>
                ) : (
                  '—'
                ),
              },
              { label: 'Owner', value: userName(d.owner_user_id) },
              { label: 'Expected close', value: d.expected_close ? shortDay(d.expected_close) : 'Not set' },
              { label: 'In this stage since', value: <DateTime value={d.stage_entered_at} format="relative" /> },
              { label: 'Last activity', value: d.last_activity_at ? <DateTime value={d.last_activity_at} format="relative" /> : 'None yet' },
              { label: 'Source', value: d.source.kind ? d.source.kind.replace(/_/g, ' ') : 'Manual' },
              ...(d.closed_at ? [{ label: 'Closed', value: <DateTime value={d.closed_at} /> }] : []),
            ]}
          />
          {d.notes ? (
            <Bn as="p" className="whitespace-pre-line rounded-md bg-surface-2 px-3 py-2 text-sm text-fg-muted">
              {d.notes}
            </Bn>
          ) : null}
          <section aria-label="Activities">
            <div className="mb-2 flex items-center justify-between">
              <h3 className="text-sm font-medium text-fg">Activities</h3>
              <Button size="sm" variant="ghost" icon={<Plus />} onClick={() => setLogging(true)} disabled={!canAct}>
                Add
              </Button>
            </div>
            {activities.isPending ? (
              <Skeleton className="h-16" />
            ) : activities.isError ? (
              <ProblemNotice error={activities.error} compact />
            ) : activities.data.data.length === 0 ? (
              <p className="text-sm text-fg-subtle">No calls, notes or tasks yet.</p>
            ) : (
              <ul className="flex flex-col divide-y divide-line">
                {activities.data.data.map((a) => {
                  const Icon = ACTIVITY_TYPE[a.type]?.icon ?? CalendarClock
                  return (
                    <li key={a.id} className="flex gap-2.5 py-2">
                      <Icon className="mt-0.5 size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
                      <div className="min-w-0 flex-1">
                        <Bn className={cn('block text-sm', a.done && a.type === 'task' ? 'text-fg-subtle line-through' : 'text-fg')}>{a.subject}</Bn>
                        <span className="text-xs text-fg-subtle">
                          {a.type === 'task' && a.due_at ? (
                            <>
                              {a.overdue ? <span className="font-medium text-down">Overdue, </span> : null}due <DateTime value={a.due_at} format="relative" />
                            </>
                          ) : (
                            <DateTime value={a.created_at} format="relative" />
                          )}
                          , {userName(a.user_id)}
                        </span>
                      </div>
                    </li>
                  )
                })}
              </ul>
            )}
          </section>
        </div>
      )}
      {d ? <DealDialog open={editing} onClose={() => setEditing(false)} deal={d} /> : null}
      {d ? <ActivityDialog open={logging} onClose={() => setLogging(false)} dealId={d.id} contact={d.contact ? { id: d.contact_id, name: d.contact.name, phone: d.contact.phone } : null} /> : null}
      {mover.dialog}
      <ConfirmDialog
        open={archiving}
        onClose={() => setArchiving(false)}
        title="Archive this deal?"
        description="It leaves the board and lists. Its activities stay on the contact's timeline."
        confirmLabel="Archive deal"
        tone="danger"
        onConfirm={async () => {
          if (!d) return
          try {
            await archive.mutateAsync(d.id)
          } catch (e) {
            throw new Error(problemMessage(e), { cause: e })
          }
          written({ ...d, archived_at: new Date().toISOString() })
          toast({ title: 'Deal archived', tone: 'neutral' })
          onClose()
        }}
      />
    </Drawer>
  )
}
