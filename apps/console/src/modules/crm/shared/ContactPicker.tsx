import { useId, useRef, useState, type KeyboardEvent } from 'react'
import { Search, UserPlus, X } from 'lucide-react'
import { crm, crmKeys, type Contact } from '@owletly/sdk/modules/crm'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { Avatar, IconButton, Spinner, cn, useFieldControl } from '@owletly/ui'
import { useDebounced } from '../../../lib/hooks'
import { formatPhone } from './format'
import { Bn, LifecycleBadge, RiskBadge } from './ui'

export interface ContactPickerProps {
  value: Contact | null
  onChange: (contact: Contact | null) => void
  /** Offer "New contact" with the typed text (name or phone). */
  onCreate?: (query: string) => void
  /** Contact ids that may not be picked (e.g. the contact itself in a merge). */
  exclude?: string[]
  placeholder?: string
  autoFocus?: boolean
  id?: string
  'aria-describedby'?: string
  'aria-label'?: string
  invalid?: boolean
  disabled?: boolean
}

/**
 * Search-as-you-type contact combobox (ARIA 1.2 pattern): phone in any format, name, email or tag.
 * Arrow keys move, Enter picks, Esc closes. The picked contact renders as a compact card with a clear button.
 */
export function ContactPicker({ value, onChange, onCreate, exclude, placeholder, autoFocus, id, invalid, disabled, ...rest }: ContactPickerProps) {
  const [q, setQ] = useState('')
  const [open, setOpen] = useState(false)
  const [active, setActive] = useState(0)
  const listId = useId()
  const inputRef = useRef<HTMLInputElement>(null)
  // Inside a <Field> the visible label names the box; standalone it gets an aria-label.
  const ctl = useFieldControl({ id, 'aria-describedby': rest['aria-describedby'], 'aria-invalid': invalid || undefined, disabled })
  const dq = useDebounced(q.trim(), 220)
  const params = { q: dq, limit: 8 }
  const results = useOwletlyQuery(crmKeys.contacts(params), (c, { signal }) => crm.listContacts(c, params, { signal }), {
    enabled: open && dq.length >= 2,
    staleTime: 15_000,
  })
  const items = (results.data?.data ?? []).filter((c) => !exclude?.includes(c.id))
  // No "New contact" when the typed phone already belongs to a result (phones are unique per contact).
  const typedDigits = dq.replace(/\D/g, '').replace(/^(880|0)/, '')
  const exactPhone = typedDigits.length >= 10 && items.some((c) => c.phone.replace(/\D/g, '').endsWith(typedDigits))
  const showCreate = Boolean(onCreate && dq.length >= 2 && !exactPhone)
  const count = items.length + (showCreate ? 1 : 0)

  if (value) {
    return (
      <div className="flex min-h-12 items-center gap-3 rounded-md border border-line-strong bg-surface px-3 py-2 shadow-xs">
        <Avatar name={value.name || value.phone || '?'} size={30} />
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
            <Bn className="truncate font-medium text-fg">{value.name || 'Unnamed contact'}</Bn>
            <LifecycleBadge lifecycle={value.lifecycle} />
            {value.risk ? <RiskBadge score={value.risk.score} decision={value.risk.decision} /> : null}
          </div>
          <p className="truncate text-xs text-fg-subtle">
            {[formatPhone(value.phone), value.district].filter(Boolean).join(', ') || 'No phone yet'}
          </p>
        </div>
        {!disabled ? (
          <IconButton
            aria-label="Change contact"
            size="sm"
            onClick={() => {
              onChange(null)
              setQ('')
              requestAnimationFrame(() => inputRef.current?.focus())
            }}
          >
            <X />
          </IconButton>
        ) : null}
      </div>
    )
  }

  function pick(i: number) {
    if (i < items.length) {
      onChange(items[i]!)
      setOpen(false)
      setQ('')
    } else if (showCreate) {
      onCreate?.(dq)
      setOpen(false)
    }
  }

  function onKeyDown(e: KeyboardEvent<HTMLInputElement>) {
    if (e.key === 'ArrowDown') {
      e.preventDefault()
      setOpen(true)
      setActive((a) => (count ? (a + 1) % count : 0))
    } else if (e.key === 'ArrowUp') {
      e.preventDefault()
      setActive((a) => (count ? (a - 1 + count) % count : 0))
    } else if (e.key === 'Enter') {
      if (open && count) {
        e.preventDefault()
        pick(active)
      }
    } else if (e.key === 'Escape') {
      if (open) {
        e.preventDefault()
        e.stopPropagation()
        setOpen(false)
      }
    }
  }

  const expanded = open && dq.length >= 2
  return (
    <div className="relative">
      <div className="relative flex items-center">
        <Search className="pointer-events-none absolute left-3 size-4 text-fg-subtle" aria-hidden="true" />
        <input
          ref={inputRef}
          id={ctl.id}
          role="combobox"
          aria-label={ctl.id ? rest['aria-label'] : (rest['aria-label'] ?? 'Search contacts')}
          aria-expanded={expanded}
          aria-controls={listId}
          aria-autocomplete="list"
          aria-activedescendant={expanded && count ? `${listId}-${active}` : undefined}
          aria-invalid={ctl['aria-invalid'] ? true : undefined}
          aria-describedby={ctl['aria-describedby']}
          autoFocus={autoFocus}
          disabled={disabled}
          autoComplete="off"
          spellCheck={false}
          value={q}
          placeholder={placeholder ?? 'Search by phone, name or email'}
          onChange={(e) => {
            setQ(e.target.value)
            setOpen(true)
            setActive(0)
          }}
          onFocus={() => setOpen(true)}
          onBlur={() => setTimeout(() => setOpen(false), 120)}
          onKeyDown={onKeyDown}
          className={cn(
            'h-10 w-full rounded-md border border-line-strong bg-surface pl-9 pr-9 text-sm text-fg shadow-xs outline-none placeholder:text-fg-faint',
            'focus-visible:border-focus focus-visible:ring-3 focus-visible:ring-focus/20 aria-invalid:border-down aria-invalid:focus-visible:ring-2 aria-invalid:focus-visible:ring-down disabled:opacity-60',
          )}
        />
        {results.isFetching ? <Spinner className="absolute right-3 size-4 text-fg-subtle" /> : null}
      </div>
      {expanded ? (
        <ul
          id={listId}
          role="listbox"
          aria-label="Contacts"
          className="owletly-pop absolute inset-x-0 top-full z-30 mt-1 max-h-80 overflow-y-auto rounded-lg border border-line bg-surface p-1 shadow-popover"
        >
          {results.isError ? (
            <li className="px-3 py-2 text-sm text-down">Search failed. Keep typing to try again.</li>
          ) : null}
          {!results.isPending && !results.isError && items.length === 0 ? (
            <li className="px-3 py-2 text-sm text-fg-subtle">No contact matches “{dq}”.</li>
          ) : null}
          {items.map((c, i) => (
            <li
              key={c.id}
              id={`${listId}-${i}`}
              role="option"
              aria-selected={active === i}
              onMouseDown={(e) => e.preventDefault()}
              onClick={() => pick(i)}
              onMouseEnter={() => setActive(i)}
              className={cn('flex cursor-pointer items-center gap-3 rounded-md px-2.5 py-2', active === i && 'bg-surface-2')}
            >
              <Avatar name={c.name || c.phone || '?'} size={26} />
              <div className="min-w-0 flex-1">
                <Bn className="block truncate text-sm font-medium text-fg">{c.name || 'Unnamed contact'}</Bn>
                <span className="block truncate text-xs text-fg-subtle">{[formatPhone(c.phone), c.district].filter(Boolean).join(', ') || 'No phone'}</span>
              </div>
              {c.risk && c.risk.score >= 70 ? <RiskBadge score={c.risk.score} decision={c.risk.decision} /> : <LifecycleBadge lifecycle={c.lifecycle} />}
            </li>
          ))}
          {showCreate ? (
            <li
              id={`${listId}-${items.length}`}
              role="option"
              aria-selected={active === items.length}
              onMouseDown={(e) => e.preventDefault()}
              onClick={() => pick(items.length)}
              onMouseEnter={() => setActive(items.length)}
              className={cn('flex cursor-pointer items-center gap-2 rounded-md border-t border-line px-2.5 py-2 text-sm text-fg', active === items.length && 'bg-surface-2')}
            >
              <UserPlus className="size-4 text-fg-subtle" aria-hidden="true" />
              New contact “{dq}”
            </li>
          ) : null}
        </ul>
      ) : null}
    </div>
  )
}
