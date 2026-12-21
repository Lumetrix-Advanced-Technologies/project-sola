import { useState, type FormEvent } from 'react'
import { Link } from 'react-router'
import { Plus, Trash2 } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { crm, crmKeys, type Channel, type Contact, type ContactKind, type Lifecycle } from '@owletly/sdk/modules/crm'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { Button, Checkbox, Dialog, Field, Input, Select, Textarea, useToast } from '@owletly/ui'
import { AddressFields, cleanAddress, type AddressValue } from '../shared/AddressFields'
import { normTag } from '../shared/format'
import { CHANNELS, LIFECYCLE, channelLabel, type LifecycleId } from '../shared/labels'
import { useTeam } from '../shared/permissions'
import { ProblemNotice, fieldError } from '../shared/problem'
import { TagChip } from '../shared/ui'

type AddressRow = AddressValue & { is_default: boolean }

/**
 * Create or edit a contact: who they are, how to reach them, where parcels go, and consent. Editing sends
 * `version` (409 when someone else saved first). A phone held by another contact links to that contact.
 */
export function ContactFormDialog({ open, onClose, contact, initial, onSaved }: { open: boolean; onClose: () => void; contact?: Contact; initial?: { name?: string; phone?: string }; onSaved?: (c: Contact) => void }) {
  if (!open) return null
  return <ContactFormBody onClose={onClose} contact={contact} initial={initial} onSaved={onSaved} />
}

function ContactFormBody({ onClose, contact, initial, onSaved }: { onClose: () => void; contact?: Contact; initial?: { name?: string; phone?: string }; onSaved?: (c: Contact) => void }) {
  const { toast } = useToast()
  const qc = useQueryClient()
  const team = useTeam()
  const editing = Boolean(contact)
  const [kind, setKind] = useState<ContactKind>(contact?.kind ?? 'person')
  const [name, setName] = useState(contact?.name ?? initial?.name ?? '')
  const [phone, setPhone] = useState(contact?.phone ?? initial?.phone ?? '')
  const [email, setEmail] = useState(contact?.email ?? '')
  const [lifecycle, setLifecycle] = useState<Lifecycle>(contact?.lifecycle ?? 'lead')
  const [source, setSource] = useState<string>(contact?.source_channel || 'manual')
  const [locale, setLocale] = useState<string>(contact?.locale || '')
  const [owner, setOwner] = useState<string>(contact?.owner_user_id ?? '')
  const [optIn, setOptIn] = useState(contact?.marketing_opt_in ?? false)
  const [notes, setNotes] = useState(contact?.notes ?? '')
  const [tags, setTags] = useState<string[]>(contact?.tags.filter((t) => !t.startsWith('risk:')) ?? [])
  const [tagText, setTagText] = useState('')
  const [addresses, setAddresses] = useState<AddressRow[]>(() =>
    contact?.addresses.length
      ? contact.addresses.map((a) => ({ ...a, area: a.area ?? '', district: a.district ?? '', post_code: a.post_code ?? '' }))
      : [{ line1: '', area: '', district: '', post_code: '', is_default: true }],
  )

  const addTag = () => {
    const t = normTag(tagText)
    if (t && !tags.includes(t) && !t.startsWith('risk:')) setTags([...tags, t])
    setTagText('')
  }

  const save = useOwletlyMutation(
    (c) => {
      const addrs = addresses.filter((a) => a.line1.trim() || a.district).map((a) => ({ ...cleanAddress(a), is_default: a.is_default }))
      if (contact) {
        const systemTags = contact.tags.filter((t) => t.startsWith('risk:'))
        return crm.updateContact(c, contact.id, {
          kind,
          name: name.trim(),
          phone: phone.trim() || null,
          email: email.trim() || null,
          addresses: addrs,
          tags: [...systemTags, ...tags],
          lifecycle,
          source_channel: (source || null) as Channel | null,
          locale: locale || null,
          owner_user_id: owner || null,
          marketing_opt_in: optIn,
          notes: notes.trim(),
          version: contact.version,
        })
      }
      return crm.createContact(c, {
        kind,
        ...(name.trim() ? { name: name.trim() } : {}),
        ...(phone.trim() ? { phone: phone.trim() } : {}),
        ...(email.trim() ? { email: email.trim() } : {}),
        addresses: addrs,
        tags,
        lifecycle,
        source_channel: source as Channel,
        ...(locale ? { locale } : {}),
        ...(owner ? { owner_user_id: owner } : {}),
        marketing_opt_in: optIn,
        ...(notes.trim() ? { notes: notes.trim() } : {}),
      })
    },
    {
      onSuccess: (c) => {
        qc.setQueryData(crmKeys.contact(c.id), c)
        void qc.invalidateQueries({ queryKey: ['crm', 'contacts'] })
        void qc.invalidateQueries({ queryKey: crmKeys.summary() })
        void qc.invalidateQueries({ queryKey: crmKeys.tags() })
        toast({ title: editing ? 'Contact saved' : `${c.name || c.phone} added`, tone: 'ok' })
        onSaved?.(c)
        onClose()
      },
    },
  )

  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (name.trim() || phone.trim()) save.mutate()
  }
  const takenId = save.error?.code === 'phone_taken' ? (save.error.problem.contact_id as string | undefined) : undefined

  return (
    <Dialog
      open
      size="lg"
      onClose={() => !save.isPending && onClose()}
      title={editing ? 'Edit contact' : 'New contact'}
      description={editing ? undefined : 'A contact needs a name or a mobile number. Phones are unique: one person, one contact.'}
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={save.isPending}>
            Cancel
          </Button>
          <Button type="submit" form="contact-form" variant="primary" loading={save.isPending} disabled={!name.trim() && !phone.trim()}>
            {editing ? 'Save contact' : 'Add contact'}
          </Button>
        </>
      }
    >
      <form id="contact-form" onSubmit={submit} className="flex flex-col gap-5">
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label={kind === 'company' ? 'Company name' : 'Name'} required={kind === 'company'} error={fieldError(save.error, 'name')}>
            <Input value={name} onChange={(e) => setName(e.target.value)} lang="bn" autoComplete="name" autoFocus placeholder={kind === 'company' ? 'Tangail Tant Weavers' : 'Farhana Akter'} />
          </Field>
          <Field label="Kind">
            <Select
              value={kind}
              onChange={(e) => setKind(e.target.value as ContactKind)}
              options={[
                { value: 'person', label: 'Person' },
                { value: 'company', label: 'Company' },
              ]}
            />
          </Field>
          <Field label="Mobile number" error={fieldError(save.error, 'phone')} help="Any format: 01712345678, +880 1712-345678">
            <Input value={phone} onChange={(e) => setPhone(e.target.value)} inputMode="tel" autoComplete="tel" className="tabular-nums" />
          </Field>
          <Field label="Email" error={fieldError(save.error, 'email')}>
            <Input value={email} onChange={(e) => setEmail(e.target.value)} type="email" autoComplete="email" />
          </Field>
          <Field label="Lifecycle" help={LIFECYCLE[lifecycle as LifecycleId]?.hint}>
            <Select value={lifecycle} onChange={(e) => setLifecycle(e.target.value as Lifecycle)} options={Object.entries(LIFECYCLE).map(([v, l]) => ({ value: v, label: l.label }))} />
          </Field>
          <Field label="First came from">
            <Select value={source} onChange={(e) => setSource(e.target.value)} options={CHANNELS.map((c) => ({ value: c, label: channelLabel(c) }))} />
          </Field>
          <Field label="Language for messages">
            <Select
              value={locale}
              onChange={(e) => setLocale(e.target.value)}
              options={[
                { value: '', label: 'Not set' },
                { value: 'bn', label: 'Bengali' },
                { value: 'en', label: 'English' },
                { value: 'banglish', label: 'Banglish' },
              ]}
            />
          </Field>
          <Field label="Owner" help="The teammate who looks after this contact.">
            <Select
              value={owner}
              onChange={(e) => setOwner(e.target.value)}
              options={[{ value: '', label: 'Nobody (team)' }, ...(team.data ?? []).map((u) => ({ value: u.id, label: u.name }))]}
            />
          </Field>
        </div>

        <fieldset className="flex flex-col gap-3">
          <legend className="mb-1 text-sm font-medium text-fg">Addresses</legend>
          {addresses.map((a, i) => (
            <div key={i} className="flex flex-col gap-3 rounded-md border border-line p-3">
              <div className="flex items-center justify-between gap-2">
                <label className="flex items-center gap-2 text-sm text-fg">
                  <input
                    type="radio"
                    name="default-address"
                    checked={a.is_default}
                    onChange={() => setAddresses(addresses.map((x, j) => ({ ...x, is_default: j === i })))}
                    className="size-4 accent-[var(--color-fg)]"
                  />
                  Default for deliveries
                </label>
                {addresses.length > 1 ? (
                  <Button
                    size="sm"
                    variant="ghost"
                    icon={<Trash2 />}
                    onClick={() => {
                      const next = addresses.filter((_, j) => j !== i)
                      if (a.is_default && next[0]) next[0] = { ...next[0], is_default: true }
                      setAddresses(next)
                    }}
                  >
                    Remove
                  </Button>
                ) : null}
              </div>
              <AddressFields value={a} onChange={(v) => setAddresses(addresses.map((x, j) => (j === i ? { ...x, ...v } : x)))} error={save.error} errorPrefix={`addresses[${i}]`} showLabel />
            </div>
          ))}
          <Button size="sm" variant="secondary" icon={<Plus />} className="self-start" onClick={() => setAddresses([...addresses, { line1: '', area: '', district: '', post_code: '', is_default: false }])}>
            Add another address
          </Button>
        </fieldset>

        <Field label="Tags" help="Lower-case words for segments: winter, vip, wholesale. Risk tags come from Order risk in owlERP.">
          <div className="flex flex-col gap-2">
            {tags.length ? (
              <div className="flex flex-wrap gap-1.5">
                {tags.map((t) => (
                  <TagChip key={t} tag={t} onRemove={() => setTags(tags.filter((x) => x !== t))} />
                ))}
              </div>
            ) : null}
            <Input
              value={tagText}
              onChange={(e) => setTagText(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter' || e.key === ',') {
                  e.preventDefault()
                  addTag()
                }
              }}
              onBlur={addTag}
              placeholder="Type a tag and press Enter"
            />
          </div>
        </Field>

        <Checkbox
          checked={optIn}
          onChange={(e) => setOptIn(e.target.checked)}
          label="Agreed to receive offers"
          description="Only opted-in contacts get broadcasts and campaign messages."
        />
        <Field label="Notes" error={fieldError(save.error, 'notes')}>
          <Textarea rows={2} value={notes} onChange={(e) => setNotes(e.target.value)} lang="bn" />
        </Field>
        {save.error ? (
          <div className="flex flex-col gap-2">
            <ProblemNotice error={save.error} compact />
            {takenId ? (
              <Link to={`/crm/contacts/${takenId}`} onClick={onClose} className="self-start text-sm font-medium text-fg underline underline-offset-4">
                Open the contact with this phone
              </Link>
            ) : null}
          </div>
        ) : null}
      </form>
    </Dialog>
  )
}
