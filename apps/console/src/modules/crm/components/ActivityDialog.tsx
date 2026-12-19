import { useState, type FormEvent } from 'react'
import { CalendarClock, MessageSquareText, NotebookPen, PhoneCall, Users, type LucideIcon } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { crm, crmKeys, type Activity, type ActivityType, type Contact } from '@owletly/sdk/modules/crm'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Button, Checkbox, Dialog, Field, Input, Select, Textarea, cn, useToast } from '@owletly/ui'
import { ContactPicker } from '../shared/ContactPicker'
import { addDays } from '../shared/format'
import { isoToZonedLocal, useWorkspaceZone, zonePlace, zoneToday, zonedLocalToIso } from '../../../lib/zone'
import { useTeam, usePermissions } from '../shared/permissions'
import { ProblemNotice, fieldError } from '../shared/problem'

export const ACTIVITY_TYPE: Record<ActivityType, { label: string; icon: LucideIcon; verb: string }> = {
  task: { label: 'Task', icon: CalendarClock, verb: 'Add task' },
  call: { label: 'Call', icon: PhoneCall, verb: 'Log call' },
  note: { label: 'Note', icon: NotebookPen, verb: 'Add note' },
  meeting: { label: 'Meeting', icon: Users, verb: 'Log meeting' },
  message: { label: 'Message', icon: MessageSquareText, verb: 'Log message' },
}

const TYPES: ActivityType[] = ['task', 'call', 'note', 'meeting', 'message']

/** Quick due-date presets (tasks), wall-clock times of tz: the workspace's zone (BUG-1043). */
function preset(kind: 'today' | 'tomorrow' | 'week', tz: string): string {
  const today = zoneToday(tz)
  const d = kind === 'today' ? today : addDays(today, kind === 'tomorrow' ? 1 : 7)
  return `${d}T${kind === 'today' ? '17' : '11'}:00`
}

export interface ActivityDialogProps {
  open: boolean
  onClose: () => void
  /** Fixed contact (contact page); otherwise a picker is shown. */
  contact?: Pick<Contact, 'id' | 'name' | 'phone'> | null
  dealId?: string
  activity?: Activity
  defaultType?: ActivityType
  onSaved?: (a: Activity) => void
}

/**
 * Log a call, note, meeting or message, or schedule a task with a due time (the workspace's time zone) and an assignee.
 * Calls, notes and messages are logged as done; tasks stay open until ticked.
 */
export function ActivityDialog(props: ActivityDialogProps) {
  if (!props.open) return null
  return <ActivityBody {...props} />
}

function ActivityBody({ onClose, contact, dealId, activity, defaultType = 'task', onSaved }: ActivityDialogProps) {
  const { toast } = useToast()
  const qc = useQueryClient()
  const team = useTeam()
  const me = usePermissions().userId
  const editing = Boolean(activity)
  const tz = useWorkspaceZone()
  const [type, setType] = useState<ActivityType>(activity?.type ?? defaultType)
  const [subject, setSubject] = useState(activity?.subject ?? '')
  const [body, setBody] = useState(activity?.body ?? '')
  const [due, setDue] = useState(activity?.due_at ? isoToZonedLocal(activity.due_at, tz) : defaultType === 'task' ? preset('tomorrow', tz) : '')
  const [assignee, setAssignee] = useState<string>(activity ? (activity.user_id ?? '') : (me ?? ''))
  const [done, setDone] = useState(activity?.done ?? false)
  const [picked, setPicked] = useState<Contact | null>(null)
  const fixedContact = contact ?? null
  const contactId = fixedContact?.id ?? picked?.id ?? activity?.contact_id ?? undefined
  const linkedContact = useOwletlyQuery(crmKeys.contact(activity?.contact_id ?? ''), (c, { signal }) => crm.getContact(c, activity!.contact_id!, { signal }), {
    enabled: Boolean(activity?.contact_id && !fixedContact),
  })

  const isTask = type === 'task' || type === 'meeting'
  const dueIso = due ? zonedLocalToIso(due, tz) : null

  const save = useOwletlyMutation(
    (c) => {
      if (activity)
        return crm.updateActivity(c, activity.id, {
          type,
          subject: subject.trim(),
          body: body.trim(),
          due_at: isTask ? dueIso : null,
          user_id: assignee || null,
          done,
        })
      return crm.createActivity(c, {
        type,
        subject: subject.trim(),
        ...(body.trim() ? { body: body.trim() } : {}),
        ...(isTask && dueIso ? { due_at: dueIso } : {}),
        ...(contactId ? { contact_id: contactId } : {}),
        ...(dealId ? { deal_id: dealId } : {}),
        user_id: assignee || null,
        ...(isTask ? { done } : {}),
      })
    },
    {
      onSuccess: (a) => {
        void qc.invalidateQueries({ queryKey: ['crm', 'activities'] })
        void qc.invalidateQueries({ queryKey: ['crm', 'tasks'] })
        void qc.invalidateQueries({ queryKey: crmKeys.summary() })
        if (a.contact_id) void qc.invalidateQueries({ queryKey: crmKeys.timeline(a.contact_id) })
        if (a.deal_id) void qc.invalidateQueries({ queryKey: crmKeys.deal(a.deal_id) })
        void qc.invalidateQueries({ queryKey: ['crm', 'board'] })
        toast({ title: editing ? 'Saved' : type === 'task' ? 'Task added' : `${ACTIVITY_TYPE[type].label} logged`, tone: 'ok' })
        onSaved?.(a)
        onClose()
      },
    },
  )

  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (subject.trim() && (contactId || dealId)) save.mutate()
  }
  const needsTarget = !contactId && !dealId

  return (
    <Dialog
      open
      size="md"
      onClose={() => !save.isPending && onClose()}
      title={editing ? `Edit ${ACTIVITY_TYPE[type].label.toLowerCase()}` : 'Log activity or add a task'}
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={save.isPending}>
            Cancel
          </Button>
          <Button type="submit" form="activity-form" variant="primary" loading={save.isPending} disabled={!subject.trim() || needsTarget || (isTask && due !== '' && !dueIso)}>
            {editing ? 'Save' : ACTIVITY_TYPE[type].verb}
          </Button>
        </>
      }
    >
      <form id="activity-form" onSubmit={submit} className="flex flex-col gap-4">
        <div role="radiogroup" aria-label="Type" className="flex flex-wrap gap-1.5">
          {TYPES.map((t) => {
            const Icon = ACTIVITY_TYPE[t].icon
            const on = type === t
            return (
              <button
                key={t}
                type="button"
                role="radio"
                aria-checked={on}
                onClick={() => {
                  setType(t)
                  if ((t === 'task' || t === 'meeting') && !due) setDue(preset('tomorrow', tz))
                }}
                className={cn(
                  'inline-flex h-8 items-center gap-1.5 rounded-md border px-2.5 text-sm outline-none transition-colors focus-visible:ring-2 focus-visible:ring-focus',
                  on ? 'border-fg bg-inverse text-on-inverse' : 'border-line-strong bg-surface text-fg-muted hover:text-fg',
                )}
              >
                <Icon className="size-4" aria-hidden="true" />
                {ACTIVITY_TYPE[t].label}
              </button>
            )
          })}
        </div>
        {!fixedContact && !dealId ? (
          <Field label="Contact" required error={needsTarget && save.isError ? 'Pick a contact' : undefined}>
            {activity?.contact_id && !picked ? (
              <p className="text-sm text-fg">{linkedContact.data?.name || linkedContact.data?.phone || 'Linked contact'}</p>
            ) : (
              <ContactPicker value={picked} onChange={setPicked} />
            )}
          </Field>
        ) : null}
        <Field label={type === 'task' ? 'What needs doing' : 'Subject'} required error={fieldError(save.error, 'subject')}>
          <Input
            value={subject}
            onChange={(e) => setSubject(e.target.value)}
            lang="bn"
            autoFocus
            placeholder={type === 'task' ? 'Call back about the wholesale price' : type === 'call' ? 'Confirmed the address' : 'Wants the maroon colour'}
            maxLength={200}
          />
        </Field>
        <Field label="Details" error={fieldError(save.error, 'body')}>
          <Textarea rows={3} value={body} onChange={(e) => setBody(e.target.value)} lang="bn" />
        </Field>
        {isTask ? (
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label="Due" help={`${zonePlace(tz)} time`} error={fieldError(save.error, 'due_at') ?? (due && !dueIso ? 'Pick a date and time' : undefined)}>
              <Input type="datetime-local" value={due} onChange={(e) => setDue(e.target.value)} />
            </Field>
            <Field label="Assigned to">
              <Select
                value={assignee}
                onChange={(e) => setAssignee(e.target.value)}
                options={[{ value: '', label: 'Team queue (nobody)' }, ...(team.data ?? []).map((u) => ({ value: u.id, label: u.id === me ? `${u.name} (me)` : u.name }))]}
              />
            </Field>
            <div className="flex flex-wrap gap-1.5 sm:col-span-2">
              {(['today', 'tomorrow', 'week'] as const).map((k) => (
                <Button key={k} size="sm" variant="ghost" onClick={() => setDue(preset(k, tz))}>
                  {k === 'today' ? 'Today 5 pm' : k === 'tomorrow' ? 'Tomorrow 11 am' : 'In a week'}
                </Button>
              ))}
            </div>
          </div>
        ) : null}
        {editing && isTask ? <Checkbox checked={done} onChange={(e) => setDone(e.target.checked)} label="Done" /> : null}
        {save.error ? <ProblemNotice error={save.error} compact /> : null}
      </form>
    </Dialog>
  )
}
