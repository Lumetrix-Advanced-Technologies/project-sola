import { useEffect, useId, useState } from 'react'
import { Check, Search, X } from 'lucide-react'
import { crm, crmKeys, type Contact } from '@owletly/sdk/modules/crm'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { IconButton, Input, Skeleton, cn } from '@owletly/ui'
import { formatBdPhone, langOf } from '../lib/text'
import { ContactName } from './ContactName'

function useDebounced<T>(value: T, ms = 250): T {
  const [v, setV] = useState(value)
  useEffect(() => {
    const t = setTimeout(() => setV(value), ms)
    return () => clearTimeout(t)
  }, [value, ms])
  return v
}

export interface ContactPickerProps {
  value: string[]
  onChange: (ids: string[]) => void
  multiple?: boolean
  /** Accessible name of the search box. */
  label: string
  invalid?: boolean
  describedBy?: string
  max?: number
}

/** Search contacts by name or phone and pick one (or several). Picked contacts show as removable chips. */
export function ContactPicker({ value, onChange, multiple, label, invalid, describedBy, max = 500 }: ContactPickerProps) {
  const [q, setQ] = useState('')
  const dq = useDebounced(q.trim())
  const listId = useId()
  const params = { q: dq || undefined, limit: 8 }
  const results = useOwletlyQuery(crmKeys.contacts(params), (c, { signal }) => crm.listContacts(c, params, { signal }), {
    enabled: dq.length >= 2,
    staleTime: 30_000,
  })
  const rows: Contact[] = results.data?.data ?? []
  const toggle = (id: string) => {
    if (value.includes(id)) onChange(value.filter((x) => x !== id))
    else if (multiple) onChange(value.length >= max ? value : [...value, id])
    else {
      onChange([id])
      setQ('')
    }
  }
  return (
    <div className="flex flex-col gap-2">
      {value.length ? (
        <ul className="flex flex-wrap gap-1.5" aria-label="Chosen contacts">
          {value.map((id) => (
            <li key={id} className="flex items-center gap-1 rounded-full border border-line bg-surface-2 py-0.5 pl-2.5 pr-0.5 text-sm">
              <ContactName id={id} className="max-w-48" />
              <IconButton size="sm" aria-label="Remove contact" className="size-6!" onClick={() => toggle(id)}>
                <X />
              </IconButton>
            </li>
          ))}
        </ul>
      ) : null}
      {multiple || value.length === 0 ? (
        <Input
          aria-label={label}
          aria-invalid={invalid || undefined}
          aria-describedby={describedBy}
          aria-controls={listId}
          placeholder="Search by name or mobile number"
          leading={<Search />}
          value={q}
          onChange={(e) => setQ(e.target.value)}
        />
      ) : null}
      {dq.length >= 2 && (multiple || value.length === 0) ? (
        <div id={listId} className="overflow-hidden rounded-md border border-line bg-surface">
          {results.isPending ? (
            <div className="flex flex-col gap-2 p-3">
              <Skeleton className="h-3.5 w-2/3" />
              <Skeleton className="h-3.5 w-1/2" />
            </div>
          ) : results.isError ? (
            <p className="px-3 py-2.5 text-sm text-fg-muted">Contacts are unavailable right now.</p>
          ) : rows.length === 0 ? (
            <p className="px-3 py-2.5 text-sm text-fg-muted">No contact matches “{dq}”.</p>
          ) : (
            <ul>
              {rows.map((c) => {
                const on = value.includes(c.id)
                return (
                  <li key={c.id}>
                    <button
                      type="button"
                      aria-pressed={on}
                      onClick={() => toggle(c.id)}
                      className={cn('flex w-full items-center gap-3 border-b border-line px-3 py-2 text-left text-sm focus-visible:-outline-offset-2 last:border-0 hover:bg-surface-2 focus-visible:bg-surface-2', on && 'bg-accent-soft/60')}
                    >
                      <span className="min-w-0 flex-1">
                        <span lang={langOf(c.name)} className="block truncate text-fg">
                          {c.name || 'Unnamed contact'}
                        </span>
                        <span className="block truncate text-xs text-fg-subtle">
                          {[c.phone && formatBdPhone(c.phone), c.district, c.marketing_opt_in ? 'opted in to offers' : null].filter(Boolean).join(', ') || 'No phone on file'}
                        </span>
                      </span>
                      {on ? <Check className="size-4 text-fg" aria-hidden="true" /> : null}
                    </button>
                  </li>
                )
              })}
            </ul>
          )}
        </div>
      ) : null}
    </div>
  )
}
