import { useEffect, useMemo, useState, type FormEvent } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { CircleAlert, Clock, Info, Users } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { closer, closerKeys, type Audience, type AudienceKind, type Broadcast, type BroadcastInput } from '@owletly/sdk/modules/closer'
import { crm, crmKeys } from '@owletly/sdk/modules/crm'
import { stock, stockKeys } from '@owletly/sdk/modules/stock'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Button, Drawer, Field, Input, Select, Skeleton, Textarea, cn, formatDateTime, useToast } from '@owletly/ui'
import { ContactPicker } from '../components/ContactPicker'
import { ProblemNotice, fieldError } from '../components/ProblemNotice'
import { CHANNEL_LABEL } from '../lib/labels'
import { fromDhakaInput, toDhakaInput, useNow } from '../lib/time'
import { langOf } from '../lib/text'

const KINDS: { kind: AudienceKind; title: string; help: string }[] = [
  { kind: 'past_buyers', title: 'Past buyers', help: 'People who bought from a category before.' },
  { kind: 'conversations', title: 'Recent chats', help: 'Everyone who messaged you lately.' },
  { kind: 'contacts', title: 'Chosen contacts', help: 'Pick people by name or number.' },
  { kind: 'segment', title: 'CRM segment', help: 'A saved list from CRM.' },
]

interface FormState {
  name: string
  kind: AudienceKind
  categoryId: string
  sinceDays: string
  contactIds: string[]
  segmentId: string
  channel: Broadcast['channel']
  body: string
  templateName: string
  templateLanguage: string
  templateParams: string
  scheduledAt: string
}

function initial(b?: Broadcast | null): FormState {
  return {
    name: b?.name ?? '',
    kind: b?.audience.kind ?? 'past_buyers',
    categoryId: b?.audience.category_id ?? '',
    sinceDays: String(b?.audience.since_days ?? 30),
    contactIds: b?.audience.contact_ids ?? [],
    segmentId: b?.audience.segment_id ?? b?.segment_id ?? '',
    channel: b?.channel ?? 'any',
    body: b?.body ?? '',
    templateName: b?.template_name ?? '',
    templateLanguage: b?.template_language || 'en',
    templateParams: (b?.template_params ?? []).join(' | '),
    scheduledAt: toDhakaInput(b?.scheduled_at),
  }
}

function audienceOf(f: FormState): Audience {
  switch (f.kind) {
    case 'past_buyers':
      return { kind: 'past_buyers', category_id: f.categoryId || undefined }
    case 'conversations':
      return { kind: 'conversations', since_days: Number(f.sinceDays) || 90 }
    case 'contacts':
      return { kind: 'contacts', contact_ids: f.contactIds }
    case 'segment':
      return { kind: 'segment', segment_id: f.segmentId || undefined }
  }
}

/** Live "who will get this" count while the form changes (debounced). */
function AudienceCount({ audience }: { audience: Audience }) {
  const [debounced, setDebounced] = useState(audience)
  const key = JSON.stringify(audience)
  useEffect(() => {
    const t = setTimeout(() => setDebounced(JSON.parse(key) as Audience), 350)
    return () => clearTimeout(t)
  }, [key])
  const ready = debounced.kind !== 'segment' || Boolean(debounced.segment_id)
  const q = useOwletlyQuery(['closer', 'audience-preview', debounced], (c, { signal }) => closer.previewAudience(c, debounced, { signal }), {
    enabled: ready && !(debounced.kind === 'contacts' && !debounced.contact_ids?.length),
    staleTime: 30_000,
    retry: false,
  })
  if (debounced.kind === 'contacts' && !debounced.contact_ids?.length) return <p className="text-sm text-fg-subtle">Pick at least one contact.</p>
  if (!ready) return <p className="text-sm text-fg-subtle">Choose a segment to count its members.</p>
  if (q.isPending) return <Skeleton className="h-5 w-48" />
  if (q.isError) {
    if (q.error instanceof ProblemError && q.error.code === 'segment_unavailable') {
      return (
        <p className="flex gap-2 text-sm text-fg">
          <CircleAlert className="mt-0.5 size-4 shrink-0 text-degraded" aria-hidden="true" />
          CRM segments cannot be messaged yet: CRM does not share segment members with closer. Use past buyers, recent chats or chosen contacts for now.
        </p>
      )
    }
    return <ProblemNotice error={q.error} compact />
  }
  return (
    <p className="flex items-center gap-2 text-sm text-fg">
      <Users className="size-4 text-fg-muted" aria-hidden="true" />
      <span>
        <span className="font-semibold tabular-nums">{q.data.count.toLocaleString('en-IN')}</span> {q.data.count === 1 ? 'person' : 'people'} in this audience
        {q.data.capped ? ' (capped at 5,000)' : ''}
      </span>
    </p>
  )
}

/** The Meta messaging rules for the chosen channel and message, said plainly before anything is sent. */
function WindowRules({ channel, hasTemplate }: { channel: Broadcast['channel']; hasTemplate: boolean }) {
  const lines: { tone: 'warn' | 'info'; text: string }[] = []
  if (channel === 'whatsapp' || channel === 'any') {
    lines.push(
      hasTemplate
        ? { tone: 'info', text: 'WhatsApp: people who have not written in the last 24 hours get your approved template; the rest get the message text.' }
        : { tone: 'warn', text: 'WhatsApp: without an approved template, everyone whose last message is older than 24 hours is skipped.' },
    )
  }
  if (channel === 'messenger' || channel === 'instagram' || channel === 'any') {
    lines.push({
      tone: 'warn',
      text: `${channel === 'any' ? 'Messenger and Instagram' : CHANNEL_LABEL[channel]}: offers only reach people who wrote in the last 24 hours. Older chats are skipped; Meta does not allow promotions outside that window.`,
    })
  }
  lines.push({ tone: 'info', text: 'Only contacts who opted in to offers receive a broadcast; blocked contacts never do.' })
  return (
    <ul className="flex flex-col gap-2 rounded-lg border border-line bg-surface-2/60 px-3.5 py-3">
      {lines.map((l) => (
        <li key={l.text} className="flex gap-2 text-xs text-fg">
          {l.tone === 'warn' ? <Clock className="mt-0.5 size-3.5 shrink-0 text-degraded" aria-hidden="true" /> : <Info className="mt-0.5 size-3.5 shrink-0 text-fg-subtle" aria-hidden="true" />}
          {l.text}
        </li>
      ))}
    </ul>
  )
}

export interface BroadcastFormProps {
  open: boolean
  onClose: () => void
  /** Edit this broadcast; omitted = create a draft. */
  broadcast?: Broadcast | null
  onSaved?: (b: Broadcast) => void
}

export function BroadcastForm({ open, onClose, broadcast, onSaved }: BroadcastFormProps) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const [f, setF] = useState<FormState>(() => initial(broadcast))
  // Client-side checks show only after the first submit; the server re-checks everything (its field errors still show).
  const [tried, setTried] = useState(false)
  const now = useNow()
  // Opening the drawer (or switching broadcast) starts from the saved values. Keyed on the id, not the object, so a
  // background refetch never wipes a half-edited form. State is adjusted while rendering, not in an effect.
  const formKey = open ? (broadcast?.id ?? 'new') : null
  const [loadedKey, setLoadedKey] = useState(formKey)
  if (formKey !== loadedKey) {
    setLoadedKey(formKey)
    if (formKey) {
      setF(initial(broadcast))
      setTried(false)
    }
  }
  const set = <K extends keyof FormState>(k: K, v: FormState[K]) => setF((s) => ({ ...s, [k]: v }))

  const categories = useOwletlyQuery(stockKeys.categories(), (c, { signal }) => stock.listCategories(c, undefined, { signal }), { enabled: open, staleTime: 5 * 60_000 })
  const segments = useOwletlyQuery([...crmKeys.all, 'segments'], (c, { signal }) => crm.listSegments(c, { counts: true }, { signal }), {
    enabled: open && f.kind === 'segment',
    staleTime: 60_000,
  })

  const save = useOwletlyMutation(
    (c, input: BroadcastInput) => (broadcast ? closer.updateBroadcast(c, broadcast.id, input) : closer.createBroadcast(c, input)),
    {
      onSuccess: (b) => {
        void qc.invalidateQueries({ queryKey: ['closer', 'broadcasts'] })
        qc.setQueryData(closerKeys.broadcast(b.id), b)
        toast({ tone: 'ok', title: broadcast ? 'Broadcast saved' : 'Draft created', description: 'Nothing is sent until you press Send.' })
        onSaved?.(b)
        onClose()
      },
    },
  )

  const audience = useMemo(() => audienceOf(f), [f])
  const scheduledIso = f.scheduledAt ? fromDhakaInput(f.scheduledAt) : null
  const scheduleInPast = scheduledIso ? new Date(scheduledIso).getTime() < now : false

  const local = {
    name: f.name.trim() ? undefined : 'Give the broadcast a name your team will recognise.',
    contacts: f.kind === 'contacts' && f.contactIds.length === 0 ? 'Pick at least one contact.' : undefined,
    segment: f.kind === 'segment' && !f.segmentId ? 'Choose a segment.' : undefined,
  }
  const le = (k: keyof typeof local) => (tried ? local[k] : undefined)

  function submit(e: FormEvent) {
    e.preventDefault()
    setTried(true)
    if (local.name || local.contacts || local.segment) return
    const input: BroadcastInput = {
      name: f.name.trim(),
      audience,
      channel: f.channel,
      body: f.body.trim(),
      template_name: f.templateName.trim(),
      template_language: f.templateLanguage.trim() || 'en',
      template_params: f.templateParams
        .split('|')
        .map((s) => s.trim())
        .filter(Boolean),
      scheduled_at: scheduledIso,
    }
    save.mutate(input)
  }

  const err = save.error
  const fe = (...k: string[]) => fieldError(err, ...k)
  const showTemplate = f.channel === 'whatsapp' || f.channel === 'any'
  const bodyLen = [...f.body].length

  return (
    <Drawer
      open={open}
      onClose={() => !save.isPending && onClose()}
      title={broadcast ? 'Edit broadcast' : 'New broadcast'}
      description="Saved as a draft. You send or schedule it from the broadcast page."
      width={560}
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={save.isPending}>
            Cancel
          </Button>
          <Button variant="primary" type="submit" form="broadcast-form" loading={save.isPending}>
            {broadcast ? 'Save changes' : 'Save draft'}
          </Button>
        </>
      }
    >
      <form id="broadcast-form" onSubmit={submit} className="flex flex-col gap-6 px-5 py-5" noValidate>
        <Field label="Name" required error={le('name') ?? fe('name')} help="Only your team sees this.">
          <Input value={f.name} onChange={(e) => set('name', e.target.value)} placeholder="Winter restock for past buyers" maxLength={160} />
        </Field>

        <fieldset className="flex flex-col gap-3">
          <legend className="mb-2 text-sm font-medium text-fg">Who gets it</legend>
          <div className="grid grid-cols-2 gap-2">
            {KINDS.map((k) => (
              <label
                key={k.kind}
                className={cn(
                  'flex cursor-pointer flex-col gap-0.5 rounded-lg border px-3 py-2.5 transition-colors has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-offset-2 has-[:focus-visible]:outline-focus',
                  f.kind === k.kind ? 'border-inverse bg-surface shadow-xs' : 'border-line hover:border-line-strong',
                )}
              >
                <input type="radio" name="audience-kind" value={k.kind} checked={f.kind === k.kind} onChange={() => set('kind', k.kind)} className="sr-only" />
                <span className="text-sm font-medium text-fg">{k.title}</span>
                <span className="text-xs text-fg-subtle">{k.help}</span>
              </label>
            ))}
          </div>
          {f.kind === 'past_buyers' ? (
            <Field label="Category" error={fe('audience.category_id', 'audience.category')}>
              <Select
                value={f.categoryId}
                onChange={(e) => set('categoryId', e.target.value)}
                options={[{ value: '', label: 'Everyone who bought anything' }, ...(categories.data?.data ?? []).filter((c) => !c.archived_at).map((c) => ({ value: c.id, label: c.name }))]}
                disabled={categories.isPending}
              />
            </Field>
          ) : null}
          {f.kind === 'conversations' ? (
            <Field label="Wrote within the last" error={fe('audience.since_days')}>
              <Select
                value={f.sinceDays}
                onChange={(e) => set('sinceDays', e.target.value)}
                options={['1', '7', '30', '90', '180'].map((d) => ({ value: d, label: d === '1' ? '24 hours' : `${d} days` }))}
              />
            </Field>
          ) : null}
          {f.kind === 'contacts' ? (
            <Field label="Contacts" error={le('contacts') ?? fe('audience.contact_ids')}>
              <ContactPicker
                multiple
                value={f.contactIds}
                onChange={(ids) => set('contactIds', ids)}
                label="Search contacts to add"
                invalid={Boolean(le('contacts') ?? fe('audience.contact_ids'))}
              />
            </Field>
          ) : null}
          {f.kind === 'segment' ? (
            <Field label="Segment" error={le('segment') ?? fe('audience.segment_id')}>
              <Select
                value={f.segmentId}
                onChange={(e) => set('segmentId', e.target.value)}
                placeholder={segments.isPending ? 'Loading segments…' : 'Choose a segment'}
                options={(segments.data?.data ?? []).map((s) => ({ value: s.id, label: s.count !== undefined ? `${s.name} (${s.count})` : s.name }))}
              />
            </Field>
          ) : null}
          <AudienceCount audience={audience} />
        </fieldset>

        <Field label="Channel" error={fe('channel')} help={f.channel === 'any' ? "Each person gets it on the channel they last used." : undefined}>
          <Select
            value={f.channel}
            onChange={(e) => set('channel', e.target.value as Broadcast['channel'])}
            options={[
              { value: 'any', label: 'Where they last wrote' },
              { value: 'messenger', label: 'Messenger' },
              { value: 'instagram', label: 'Instagram' },
              { value: 'whatsapp', label: 'WhatsApp' },
            ]}
          />
        </Field>

        <Field label="Message" error={fe('body')} labelAside={<span className={cn('tabular-nums', bodyLen > 2000 && 'text-down')}>{bodyLen} / 2000</span>}>
          <Textarea
            rows={5}
            value={f.body}
            lang={langOf(f.body)}
            onChange={(e) => set('body', e.target.value)}
            placeholder="Sheet eshe gelo! Fleece Hoodie abar stock e. Code likhe reply din, ekhoni order kore dibo."
          />
        </Field>

        {showTemplate ? (
          <fieldset className="flex flex-col gap-3 rounded-lg border border-line px-3.5 pb-3.5 pt-2">
            <legend className="px-1 text-sm font-medium text-fg">WhatsApp template</legend>
            <p className="text-xs text-fg-subtle">Approved in Meta Business Manager. Needed to reach WhatsApp customers outside the 24-hour window.</p>
            <div className="grid gap-3 sm:grid-cols-[1fr_96px]">
              <Field label="Template name" error={fe('template_name')}>
                <Input value={f.templateName} onChange={(e) => set('templateName', e.target.value)} placeholder="winter_restock" autoComplete="off" spellCheck={false} />
              </Field>
              <Field label="Language" error={fe('template_language')}>
                <Input value={f.templateLanguage} onChange={(e) => set('templateLanguage', e.target.value)} placeholder="en" autoComplete="off" spellCheck={false} />
              </Field>
            </div>
            <Field label="Parameters" help="In template order, separated by |" error={fe('template_params')}>
              <Input value={f.templateParams} onChange={(e) => set('templateParams', e.target.value)} placeholder="Fleece Hoodie | 30 November" />
            </Field>
          </fieldset>
        ) : null}

        <WindowRules channel={f.channel} hasTemplate={Boolean(f.templateName.trim())} />

        <Field
          label="Planned send time (Dhaka)"
          error={fe('scheduled_at') ?? (scheduleInPast ? 'That time has passed. Leave it empty to send when you press Send.' : undefined)}
          help={scheduledIso && !scheduleInPast ? `Goes out ${formatDateTime(scheduledIso, 'datetime')} once you press Schedule.` : 'Optional. Leave empty to send right away from the broadcast page.'}
        >
          <Input type="datetime-local" value={f.scheduledAt} onChange={(e) => set('scheduledAt', e.target.value)} />
        </Field>

        {err && !(err instanceof ProblemError && err.errors.some((x) => x.field !== '$')) ? <ProblemNotice error={err} /> : null}
        {err instanceof ProblemError && err.errors.some((x) => x.field !== '$') ? <ProblemNotice error={err} compact title="Check the highlighted fields" /> : null}
      </form>
    </Drawer>
  )
}
