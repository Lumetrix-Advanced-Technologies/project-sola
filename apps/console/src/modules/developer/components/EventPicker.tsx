import { useId, useState } from 'react'
import { ChevronDown, Search } from 'lucide-react'
import type { WebhookEventType } from '@owletly/sdk/modules/developer'
import { Checkbox, Input, cn } from '@owletly/ui'
import { groupEvents, groupState, matchEvent } from '../lib/webhooks'

/**
 * The event-type picker: the catalog the API exposes (GET /v1/connect/webhook-events), grouped, searchable, with a
 * group checkbox (all / some / none) and the payload fields each event delivers (never names, phones or addresses).
 */
export function EventPicker({
  types,
  selected,
  onChange,
  error,
  disabled,
}: {
  types: readonly WebhookEventType[]
  selected: ReadonlySet<string>
  onChange: (next: Set<string>) => void
  error?: string
  disabled?: boolean
}) {
  const [q, setQ] = useState('')
  const [open, setOpen] = useState<Set<string>>(() => new Set())
  const searchId = useId()
  const errorId = useId()
  const groups = groupEvents(types)
    .map((g) => ({ ...g, shown: g.types.filter((t) => matchEvent(t, q)) }))
    .filter((g) => g.shown.length > 0)

  const set = (types: readonly WebhookEventType[], on: boolean) => {
    const n = new Set(selected)
    for (const t of types) {
      if (on) n.add(t.type)
      else n.delete(t.type)
    }
    onChange(n)
  }

  return (
    <fieldset className="flex flex-col gap-2" aria-describedby={error ? errorId : undefined} disabled={disabled}>
      <legend className="mb-1 flex w-full flex-wrap items-baseline justify-between gap-2 text-sm font-medium text-fg">
        <span>Events to send</span>
        <span className="text-xs font-normal text-fg-subtle" aria-live="polite">
          {selected.size} of {types.length} chosen
        </span>
      </legend>
      <label htmlFor={searchId} className="sr-only">
        Search events
      </label>
      <Input id={searchId} type="search" value={q} onChange={(e) => setQ(e.target.value)} placeholder="Search events, for example dispatched" leading={<Search className="size-4" aria-hidden="true" />} size="sm" />
      {error ? (
        <p id={errorId} role="alert" className="text-xs font-medium text-down">
          {error}
        </p>
      ) : null}
      <div className="flex flex-col divide-y divide-line rounded-lg border border-line">
        {groups.length === 0 ? <p className="px-3 py-4 text-center text-sm text-fg-subtle">No event matches “{q}”.</p> : null}
        {groups.map((g) => {
          const state = groupState(g.types, selected)
          const expanded = open.has(g.id) || q.trim() !== ''
          const panelId = `${searchId}-${g.id}`
          return (
            <div key={g.id} className="px-3 py-2">
              <div className="flex items-start gap-2">
                <Checkbox
                  checked={state === 'all'}
                  indeterminate={state === 'some'}
                  onChange={(e) => set(g.types, e.target.checked)}
                  label={<span className="font-medium">{g.label}</span>}
                  description={g.blurb}
                  aria-label={`All ${g.label.toLowerCase()} events`}
                  className="min-w-0 flex-1"
                />
                <button
                  type="button"
                  aria-label={`${expanded ? 'Hide' : 'Show'} ${g.label} events (${g.types.filter((t) => selected.has(t.type)).length} of ${g.types.length} chosen)`}
                  aria-expanded={expanded}
                  aria-controls={panelId}
                  onClick={() =>
                    setOpen((s) => {
                      const n = new Set(s)
                      if (n.has(g.id)) n.delete(g.id)
                      else n.add(g.id)
                      return n
                    })
                  }
                  className="inline-flex shrink-0 items-center gap-1 rounded-sm px-1.5 py-1 text-xs text-fg-muted outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-focus"
                >
                  {g.types.filter((t) => selected.has(t.type)).length}/{g.types.length}
                  <ChevronDown className={cn('size-3.5 transition-transform', expanded && 'rotate-180')} aria-hidden="true" />
                </button>
              </div>
              {expanded ? (
                <ul id={panelId} className="mt-1.5 flex flex-col gap-1.5 pb-1 pl-6">
                  {g.shown.map((t) => (
                    <li key={t.type}>
                      <Checkbox
                        checked={selected.has(t.type)}
                        onChange={(e) => set([t], e.target.checked)}
                        label={<code className="font-mono text-xs text-fg">{t.type}</code>}
                        description={
                          <>
                            {t.description}{' '}
                            <span className="text-fg-subtle" title={[...t.fields, ...(t.line_fields ?? []).map((f) => `lines.${f}`)].join(', ')}>
                              ({t.fields.length} fields{t.line_fields?.length ? ' + lines' : ''})
                            </span>
                          </>
                        }
                      />
                    </li>
                  ))}
                </ul>
              ) : null}
            </div>
          )
        })}
      </div>
      <p className="text-xs text-fg-subtle">Deliveries carry ids, statuses, amounts and tracking only: never customer names, phone numbers or addresses.</p>
    </fieldset>
  )
}
