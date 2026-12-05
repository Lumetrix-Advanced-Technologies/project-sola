import { useState } from 'react'
import { Check, CircleAlert, Pencil, Plus, Send, SlidersHorizontal, Trash2, Undo2, X } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { connectKeys, type Connection } from '@owletly/sdk/modules/connect'
import { developer, type ListingDraft } from '@owletly/sdk/modules/developer'
import { Badge, Button, DateTime, Field, IconButton, Input, SuccessBurst, Textarea, cn, useToast } from '@owletly/ui'
import { NO_PERMISSION } from '../../../connect/lib/access'
import { connectionName, infoOf } from '../../../connect/lib/platforms'
import { PlatformTile } from '../../../connect/components/bits'
import { DRAFT_STATUS, LANGUAGE_LABEL, MAX_DRAFT_ATTRIBUTES, attrRows, checkAttrs, checkDraft, draftDiff, fallbackText, providerLabel, warningText, type AttrRow } from '../../lib/channels'
import { useRefreshDrafts } from '../../lib/channelQueries'
import { listingProblem } from './problem'

/** Counter beside a field label: "42 / 150", red when over. */
function Count({ n, max, id }: { n: number; max: number; id?: string }) {
  return (
    <span id={id} className={cn('tabular-nums', n > max ? 'font-medium text-down' : n > max * 0.9 ? 'text-degraded' : 'text-fg-subtle')}>
      {n} / {max}
    </span>
  )
}

/**
 * One listing draft for one channel and language: read it, edit it within the channel's limits (shown live), approve
 * it, publish it. Published drafts are read-only; an edit sends an approved draft back to review.
 */
export function DraftCard({
  draft: d,
  connection,
  canManage,
  onDetails,
  allowPublish = true,
}: {
  draft: ListingDraft
  connection?: Connection
  canManage: boolean
  onDetails?: () => void
  /** false inside the publish dialog, whose own Publish button sends approved drafts. */
  allowPublish?: boolean
}) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const [editing, setEditing] = useState(false)
  const [title, setTitle] = useState(d.title)
  const [bullets, setBullets] = useState<string[]>(d.bullets)
  const [description, setDescription] = useState(d.description)
  const [category, setCategory] = useState(d.category_hint)
  const [attrs, setAttrs] = useState<AttrRow[]>(() => attrRows(d.attributes))
  const [win, setWin] = useState<number | null>(null)
  const channel = connection ? connectionName(connection) : infoOf(d.platform).short
  const st = DRAFT_STATUS[d.status] ?? { label: d.status, tone: 'neutral' as const }
  const check = checkDraft(d.platform, d.limits, { title, bullets, description })
  const attrCheck = checkAttrs(attrs)
  const patch = draftDiff(d, { title, bullets, description, category_hint: category, attributes: attrs })
  const dirty = Object.keys(patch).length > 0
  const editable = d.status === 'draft' || d.status === 'approved'
  const idBase = `draft-${d.id}`

  // every drafts query (this product's, and the connection's in Apps & channels)
  const refreshDrafts = useRefreshDrafts()
  const refresh = () => void refreshDrafts()
  const reset = (n: ListingDraft) => {
    setTitle(n.title)
    setBullets(n.bullets)
    setDescription(n.description)
    setCategory(n.category_hint)
    setAttrs(attrRows(n.attributes))
  }
  const save = useOwletlyMutation((c) => developer.editDraft(c, d.id, { ...patch, version: d.version }), {
    onSuccess: (n) => {
      reset(n)
      setEditing(false)
      toast({ tone: 'ok', title: 'Draft saved', description: d.status === 'approved' ? 'It is back in review: approve it again to publish.' : 'Approve it when it reads right.' })
      refresh()
    },
  })
  const approve = useOwletlyMutation((c) => developer.approveDraft(c, d.id), {
    onSuccess: () => {
      toast({ tone: 'ok', title: 'Approved', description: `Publish it when you are ready; ${channel} gets this copy.` })
      refresh()
    },
  })
  const reject = useOwletlyMutation((c) => developer.rejectDraft(c, d.id), {
    onSuccess: () => {
      toast({ tone: 'neutral', title: 'Draft rejected', description: 'Generate again for a new one.' })
      refresh()
    },
  })
  const publish = useOwletlyMutation((c) => developer.publishDraft(c, d.id), {
    onSuccess: () => {
      setWin(Date.now())
      toast({ tone: 'ok', title: `Published to ${channel}`, description: `${channel} may take a few minutes to show the new copy.` })
      refresh()
      void qc.invalidateQueries({ queryKey: connectKeys.links(d.connection_id) })
    },
  })
  const busy = save.isPending || approve.isPending || reject.isPending || publish.isPending
  const error = save.error ?? approve.error ?? reject.error ?? publish.error
  const fallback = fallbackText(d.fallback_reason)

  return (
    <article aria-labelledby={`${idBase}-h`} className={cn('flex flex-col gap-3 rounded-xl border bg-surface p-4', d.status === 'published' ? 'border-ok/30' : 'border-line')}>
      <header className="flex flex-wrap items-start gap-3">
        <PlatformTile platform={d.platform} size={32} />
        <div className="min-w-0 flex-1">
          <h4 id={`${idBase}-h`} className="text-sm font-medium text-fg">
            {channel} · {LANGUAGE_LABEL[d.language] ?? d.language}
          </h4>
          <p className="text-xs text-fg-subtle">
            {providerLabel(d.provider, d.model)} · <DateTime value={d.updated_at} format="relative" />
            {d.edited ? ' · edited by you' : ''}
          </p>
        </div>
        {win ? (
          <SuccessBurst particlesOnly size={24} playKey={win} label={`Published to ${channel}`}>
            <Badge tone={st.tone}>{st.label}</Badge>
          </SuccessBurst>
        ) : (
          <Badge tone={st.tone}>{st.label}</Badge>
        )}
      </header>

      {d.stale ? (
        <p className="flex items-start gap-2 rounded-md bg-degraded/8 px-3 py-2 text-xs text-fg-muted">
          <CircleAlert className="mt-0.5 size-3.5 shrink-0 text-degraded" aria-hidden="true" />
          Your product changed after this was written. Generate again for copy that matches it.
        </p>
      ) : null}
      {fallback ? <p className="text-xs text-fg-subtle">{fallback}</p> : null}
      {d.warnings.length ? (
        <ul className="flex flex-col gap-1 text-xs text-fg-muted">
          {d.warnings.map((w) => (
            <li key={w} className="flex gap-1.5">
              <CircleAlert className="mt-0.5 size-3.5 shrink-0 text-degraded" aria-hidden="true" />
              {warningText(w)}
            </li>
          ))}
        </ul>
      ) : null}
      {d.publish_error ? (
        <p role="alert" className="rounded-md bg-down/6 px-3 py-2 text-xs text-down">
          The last publish failed: {d.publish_error}
        </p>
      ) : null}

      {editing ? (
        <div className="flex flex-col gap-4">
          <Field label="Title" labelAside={<Count n={check.title} max={d.limits.title} />} error={check.titleError}>
            <Input value={title} onChange={(e) => setTitle(e.target.value)} lang={d.language === 'bn' ? 'bn' : undefined} />
          </Field>
          <fieldset className="flex flex-col gap-2">
            <legend className="mb-1 flex w-full items-baseline justify-between gap-2 text-sm font-medium text-fg">
              <span>Bullet points</span>
              <span className="text-xs font-normal">
                <Count n={bullets.length} max={d.limits.bullets} /> <span className="text-fg-subtle">· up to {d.limits.bullet} characters each</span>
              </span>
            </legend>
            {bullets.map((b, i) => (
              <div key={i} className="flex items-start gap-2">
                <div className="min-w-0 flex-1">
                  <Input
                    aria-label={`Bullet point ${i + 1}`}
                    aria-describedby={`${idBase}-b${i}`}
                    aria-invalid={Boolean(check.bulletErrors[i]) || undefined}
                    value={b}
                    lang={d.language === 'bn' ? 'bn' : undefined}
                    onChange={(e) => setBullets((x) => x.map((y, j) => (j === i ? e.target.value : y)))}
                  />
                  <p id={`${idBase}-b${i}`} className={cn('mt-0.5 text-xs', check.bulletErrors[i] ? 'font-medium text-down' : 'text-fg-subtle')}>
                    {check.bulletErrors[i] ?? <Count n={[...b.trim()].length} max={d.limits.bullet} />}
                  </p>
                </div>
                <IconButton aria-label={`Remove bullet point ${i + 1}`} onClick={() => setBullets((x) => x.filter((_, j) => j !== i))}>
                  <Trash2 />
                </IconButton>
              </div>
            ))}
            {check.bulletsError ? (
              <p role="alert" className="text-xs font-medium text-down">
                {check.bulletsError}
              </p>
            ) : null}
            <Button size="sm" variant="ghost" icon={<Plus />} className="self-start" disabled={bullets.length >= d.limits.bullets} onClick={() => setBullets((x) => [...x, ''])}>
              Add a bullet point
            </Button>
          </fieldset>
          <Field
            label="Description"
            labelAside={<Count n={check.description} max={d.limits.description} />}
            error={check.descriptionError}
            help={
              d.limits.html
                ? d.platform === 'daraz'
                  ? 'Each line becomes a paragraph. Daraz shows the bullet points separately, as the short description.'
                  : 'Each line becomes a paragraph; the bullet points follow as a list. The count includes both.'
                : 'Plain text; the bullet points follow as “•” lines. The count includes both.'
            }
          >
            <Textarea value={description} onChange={(e) => setDescription(e.target.value)} rows={6} lang={d.language === 'bn' ? 'bn' : undefined} />
          </Field>
          <Field label="Category" help="A hint for the channel’s category. The category the channel actually receives is set under Channel details.">
            <Input value={category} onChange={(e) => setCategory(e.target.value)} />
          </Field>
          <AttributeEditor idBase={idBase} channel={infoOf(d.platform).short} rows={attrs} onChange={setAttrs} errors={attrCheck.rows} listError={attrCheck.list} language={d.language} />
          <p className="text-xs text-fg-subtle">Limits: {d.limits.source}</p>
        </div>
      ) : (
        <div className="flex flex-col gap-2 text-sm">
          <p className="font-medium text-fg" lang={d.language === 'bn' ? 'bn' : undefined}>
            {d.title}
          </p>
          {d.bullets.length ? (
            <ul className="list-disc space-y-0.5 pl-5 text-fg-muted" lang={d.language === 'bn' ? 'bn' : undefined}>
              {d.bullets.map((b, i) => (
                <li key={i}>{b}</li>
              ))}
            </ul>
          ) : null}
          {d.description ? (
            <p className="whitespace-pre-line text-fg-muted" lang={d.language === 'bn' ? 'bn' : undefined}>
              {d.description}
            </p>
          ) : (
            <p className="text-fg-subtle">No description.</p>
          )}
          {d.category_hint ? (
            <p className="text-xs text-fg-subtle">
              Category: <span className="text-fg-muted">{d.category_hint}</span>
            </p>
          ) : null}
        </div>
      )}

      {!editing && Object.keys(d.attributes).length ? (
        <div className="text-xs">
          <p className="text-fg-subtle">Channel attributes (they fill only what Channel details leave empty)</p>
          <dl className="mt-1 flex flex-wrap gap-1.5">
            {Object.entries(d.attributes).map(([k, v]) => (
              <div key={k} className="rounded-sm bg-fg/6 px-1.5 py-0.5">
                <dt className="inline text-fg-subtle">{k}: </dt>
                <dd className="inline text-fg-muted">{v}</dd>
              </div>
            ))}
          </dl>
        </div>
      ) : null}

      {error ? (
        <p role="alert" className="rounded-md bg-down/6 px-3 py-2 text-sm text-down">
          {listingProblem(error)}
        </p>
      ) : null}

      {canManage || d.status === 'published' || d.status === 'draft' || d.status === 'approved' ? (
        <footer className="flex flex-wrap items-center gap-2 border-t border-line pt-3">
          {d.status === 'published' && d.published_at ? (
            <span className="mr-auto text-xs text-ok">
              Live on {channel} since <DateTime value={d.published_at} format="relative" />
            </span>
          ) : null}
          {onDetails && canManage ? (
            <Button size="sm" variant="ghost" icon={<SlidersHorizontal />} onClick={onDetails} className={d.status === 'published' ? '' : 'mr-auto'}>
              Channel details
            </Button>
          ) : null}
          {editing ? (
            <>
              <Button
                size="sm"
                variant="ghost"
                icon={<X />}
                disabled={busy}
                onClick={() => {
                  reset(d)
                  setEditing(false)
                }}
              >
                Cancel
              </Button>
              <Button size="sm" variant="primary" icon={<Check />} loading={save.isPending} disabled={!dirty || !check.ok || !attrCheck.ok || busy} onClick={() => save.mutate()}>
                Save changes
              </Button>
            </>
          ) : canManage ? (
            <>
              {editable ? (
                <Button size="sm" variant="ghost" icon={<Pencil />} disabled={busy} onClick={() => setEditing(true)}>
                  Edit
                </Button>
              ) : null}
              {editable ? (
                <Button size="sm" variant="ghost" icon={<Undo2 />} loading={reject.isPending} disabled={busy} onClick={() => reject.mutate()}>
                  Reject
                </Button>
              ) : null}
              {d.status === 'draft' ? (
                <Button size="sm" variant="secondary" icon={<Check />} loading={approve.isPending} disabled={busy} onClick={() => approve.mutate()}>
                  Approve
                </Button>
              ) : null}
              {allowPublish && (d.status === 'approved' || d.status === 'published') ? (
                <Button size="sm" variant={d.status === 'approved' ? 'primary' : 'secondary'} icon={<Send />} loading={publish.isPending} disabled={busy} onClick={() => publish.mutate()}>
                  {d.status === 'published' ? 'Publish again' : `Publish to ${infoOf(d.platform).short}`}
                </Button>
              ) : null}
            </>
          ) : (
            <span className="text-xs text-fg-subtle" title={NO_PERMISSION}>
              Only the owner or an admin can change drafts.
            </span>
          )}
        </footer>
      ) : null}
    </article>
  )
}

/**
 * The draft's channel attributes (`PATCH /listing-drafts/{id} {attributes}`), in the channel's own names. On publish
 * they fill only the attributes the owner's Channel details leave empty: the owner's values always win (D-836).
 */
function AttributeEditor({
  idBase,
  channel,
  rows,
  onChange,
  errors,
  listError,
  language,
}: {
  idBase: string
  channel: string
  rows: AttrRow[]
  onChange: (rows: AttrRow[]) => void
  errors: (string | undefined)[]
  listError?: string
  language: string
}) {
  const set = (i: number, patch: Partial<AttrRow>) => onChange(rows.map((r, j) => (j === i ? { ...r, ...patch } : r)))
  return (
    <fieldset className="flex flex-col gap-2" aria-describedby={`${idBase}-attrs-help`}>
      <legend className="mb-1 flex w-full items-baseline justify-between gap-2 text-sm font-medium text-fg">
        <span>Channel attributes</span>
        <span className="text-xs font-normal">
          <Count n={rows.filter((r) => r.key.trim() && r.value.trim()).length} max={MAX_DRAFT_ATTRIBUTES} />
        </span>
      </legend>
      <p id={`${idBase}-attrs-help`} className="-mt-1 text-xs text-fg-subtle">
        In {channel}’s own names (for example “material” or “color_family”). They fill only what your Channel details leave empty; your Channel details always win. Clear a value to drop it.
      </p>
      {rows.map((r, i) => {
        const err = errors[i]
        return (
          <div key={i} className="flex flex-col gap-1">
            <div className="flex items-start gap-2">
              <div className="w-32 shrink-0 sm:w-44">
                <Input
                  aria-label={`Attribute ${i + 1} name`}
                  value={r.key}
                  onChange={(e) => set(i, { key: e.target.value })}
                  placeholder="Name"
                  spellCheck={false}
                  aria-invalid={Boolean(err) || undefined}
                  aria-describedby={err ? `${idBase}-a${i}` : undefined}
                />
              </div>
              <div className="min-w-0 flex-1">
                <Input
                  aria-label={r.key.trim() ? `Value of ${r.key.trim()}` : `Attribute ${i + 1} value`}
                  value={r.value}
                  onChange={(e) => set(i, { value: e.target.value })}
                  placeholder="Value"
                  lang={language === 'bn' ? 'bn' : undefined}
                  aria-invalid={Boolean(err) || undefined}
                  aria-describedby={err ? `${idBase}-a${i}` : undefined}
                />
              </div>
              <IconButton aria-label={`Remove attribute ${r.key.trim() || i + 1}`} onClick={() => onChange(rows.filter((_, j) => j !== i))}>
                <Trash2 />
              </IconButton>
            </div>
            {err ? (
              <p id={`${idBase}-a${i}`} className="text-xs font-medium text-down">
                {err}
              </p>
            ) : null}
          </div>
        )
      })}
      {listError ? (
        <p role="alert" className="text-xs font-medium text-down">
          {listError}
        </p>
      ) : null}
      <Button size="sm" variant="ghost" icon={<Plus />} className="self-start" disabled={rows.length >= MAX_DRAFT_ATTRIBUTES} onClick={() => onChange([...rows, { key: '', value: '' }])}>
        Add an attribute
      </Button>
    </fieldset>
  )
}
