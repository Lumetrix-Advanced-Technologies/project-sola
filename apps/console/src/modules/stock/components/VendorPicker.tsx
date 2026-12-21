import { useEffect, useId, useState, type KeyboardEvent } from 'react'
import { Building2, Search, X } from 'lucide-react'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { crm, crmKeys } from '@owletly/sdk/modules/crm'
import { cn, useFieldControl } from '@owletly/ui'
import { PERM, usePermissions } from '../lib/permissions'

export interface VendorValue {
  contact_id: string | null
  name: string
}

/**
 * Supplier picker. Suppliers are crm contacts (owlKEEPER) referenced by id; a PO can only be sent to a linked
 * contact. Typing a name that is not in crm keeps it as a name-only vendor (fine for reorder rules and drafts).
 */
export function VendorPicker({ value, onChange, disabled, id, ...rest }: { value: VendorValue; onChange: (v: VendorValue) => void; disabled?: boolean; id?: string; 'aria-invalid'?: boolean; 'aria-describedby'?: string }) {
  const p = useFieldControl({ ...rest, id, disabled })
  const perms = usePermissions()
  const canSearch = perms.can(PERM.crmRead)
  const [text, setText] = useState(value.name)
  const [q, setQ] = useState('')
  const [open, setOpen] = useState(false)
  const [active, setActive] = useState(0)
  const listId = useId()

  useEffect(() => {
    const t = setTimeout(() => setQ(text.trim()), 200)
    return () => clearTimeout(t)
  }, [text])

  const params = { q: q || undefined, tags: q ? undefined : 'supplier', limit: 8 }
  const results = useOwletlyQuery(crmKeys.contacts(params), (c, { signal }) => crm.listContacts(c, params, { signal }), {
    enabled: open && canSearch,
    staleTime: 60_000,
  })
  const list = results.data?.data ?? []

  function pick(i: number) {
    const c = list[i]
    if (!c) return
    onChange({ contact_id: c.id, name: c.name })
    setText(c.name)
    setOpen(false)
  }

  function onKeyDown(e: KeyboardEvent<HTMLInputElement>) {
    if (e.key === 'ArrowDown') {
      e.preventDefault()
      setOpen(true)
      setActive((a) => Math.min(list.length - 1, a + 1))
    } else if (e.key === 'ArrowUp') {
      e.preventDefault()
      setActive((a) => Math.max(0, a - 1))
    } else if (e.key === 'Enter' && open && list[active]) {
      e.preventDefault()
      pick(active)
    } else if (e.key === 'Escape' && open) {
      e.preventDefault()
      e.stopPropagation()
      setOpen(false)
    }
  }

  return (
    <div className="relative min-w-0">
      {value.contact_id ? (
        <Building2 className="pointer-events-none absolute left-2.5 top-1/2 size-4 -translate-y-1/2 text-[var(--stock-ink)]" aria-hidden="true" />
      ) : (
        <Search className="pointer-events-none absolute left-2.5 top-1/2 size-4 -translate-y-1/2 text-fg-subtle" aria-hidden="true" />
      )}
      <input
        id={p.id}
        role="combobox"
        aria-expanded={open}
        aria-controls={listId}
        aria-autocomplete="list"
        aria-invalid={p['aria-invalid']}
        aria-describedby={p['aria-describedby']}
        aria-activedescendant={open && list[active] ? `${listId}-${list[active]!.id}` : undefined}
        disabled={disabled}
        value={text}
        autoComplete="off"
        placeholder={canSearch ? 'Search suppliers in owlKEEPER' : 'Supplier name'}
        onChange={(e) => {
          setText(e.target.value)
          setActive(0)
          setOpen(true)
          onChange({ contact_id: null, name: e.target.value })
        }}
        onFocus={() => setOpen(true)}
        onBlur={() => setTimeout(() => setOpen(false), 120)}
        onKeyDown={onKeyDown}
        className={cn(
          'h-8.5 w-full min-w-0 rounded-md border border-line-strong bg-surface pl-8.5 pr-8 text-sm text-fg shadow-xs outline-none placeholder:text-fg-faint',
          'focus-visible:border-[var(--stock-ink)] focus-visible:ring-3 focus-visible:ring-[var(--stock-season)]/20 disabled:opacity-70',
          // an invalid field keeps its red border, so its focus cue is a solid red ring (BUG-1051, as BUG-0271)
          'aria-invalid:border-down aria-invalid:focus-visible:ring-2 aria-invalid:focus-visible:ring-down',
        )}
      />
      {text && !disabled ? (
        <button
          type="button"
          aria-label="Clear supplier"
          onClick={() => {
            setText('')
            onChange({ contact_id: null, name: '' })
          }}
          className="absolute right-1.5 top-1/2 -translate-y-1/2 rounded-sm p-1 text-fg-subtle outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-[var(--stock-ink)]"
        >
          <X className="size-3.5" aria-hidden="true" />
        </button>
      ) : null}
      {open && canSearch ? (
        <ul id={listId} role="listbox" aria-label="Suppliers" className="owletly-scroll absolute left-0 right-0 top-full z-30 mt-1 max-h-64 overflow-y-auto rounded-lg border border-line bg-surface p-1 shadow-popover">
          {results.isPending ? (
            <li className="px-3 py-2 text-sm text-fg-subtle">Searching…</li>
          ) : results.error ? (
            <li className="px-3 py-2 text-sm text-fg-subtle">Supplier search is unavailable. The name is kept as typed.</li>
          ) : list.length === 0 ? (
            <li className="px-3 py-2 text-sm text-fg-subtle">{q ? `No contact matches "${q}". The name is kept as typed.` : 'No contacts tagged supplier yet.'}</li>
          ) : (
            list.map((c, i) => (
              <li
                key={c.id}
                id={`${listId}-${c.id}`}
                role="option"
                aria-selected={i === active}
                onMouseDown={(e) => {
                  e.preventDefault()
                  pick(i)
                }}
                onMouseEnter={() => setActive(i)}
                className={cn('flex cursor-pointer items-center justify-between gap-3 rounded-md px-2.5 py-1.5', i === active && 'bg-surface-2')}
              >
                <span className="min-w-0">
                  <span className="block truncate text-sm text-fg">{c.name}</span>
                  <span className="block truncate text-2xs text-fg-subtle">{[c.district, c.phone].filter(Boolean).join(', ')}</span>
                </span>
                {c.tags.includes('supplier') ? <span className="shrink-0 text-2xs text-fg-subtle">supplier</span> : null}
              </li>
            ))
          )}
        </ul>
      ) : null}
      {value.name && !value.contact_id ? <p className="mt-1 text-2xs text-fg-subtle">Not linked to a contact: fine for drafts, but sending a PO needs one.</p> : null}
    </div>
  )
}
