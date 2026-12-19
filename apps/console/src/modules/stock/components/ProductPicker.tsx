import { useId, useMemo, useRef, useState, type KeyboardEvent } from 'react'
import { Search, X } from 'lucide-react'
import { cn, useFieldControl } from '@owletly/ui'
import type { Product } from '@owletly/sdk/modules/stock'
import { useCatalogIndex } from '../lib/queries'
import { Bn, ProductThumb } from './bits'

function norm(s: string): string {
  return s.toLowerCase().normalize('NFC')
}

/** Rank products for a query: exact code/SKU/barcode first, then prefix, then substring over names. */
export function matchProducts(products: Product[], q: string, limit = 30): Product[] {
  const query = norm(q.trim()).replace(/^#/, '')
  if (!query) return products.slice(0, limit)
  const scored: Array<[number, Product]> = []
  for (const p of products) {
    const codes = p.codes.map(norm)
    const sku = norm(p.sku)
    let score = 0
    if (codes.includes(query) || sku === query || (p.barcode && p.barcode === query)) score = 100
    else if (sku.startsWith(query) || codes.some((c) => c.startsWith(query))) score = 60
    else if (norm(p.name).startsWith(query) || norm(p.name_bn).startsWith(query)) score = 40
    else if (norm(p.name).includes(query) || norm(p.name_bn).includes(query) || sku.includes(query)) score = 20
    if (score) scored.push([score, p])
  }
  return scored
    .sort((a, b) => b[0] - a[0] || a[1].name.localeCompare(b[1].name))
    .slice(0, limit)
    .map(([, p]) => p)
}

export interface ProductPickerProps {
  value: string | null
  onChange: (id: string | null, product: Product | null) => void
  /** Default: stock-holding products (no services, no templates). */
  filter?: (p: Product) => boolean
  placeholder?: string
  disabled?: boolean
  id?: string
  className?: string
  'aria-invalid'?: boolean
  'aria-describedby'?: string
}

/**
 * Combobox over the catalog (name, Bangla name, SKU, live code, barcode). Arrow keys move, Enter picks, Esc
 * closes. Only stock-holding products are offered by default: templates must be resolved to a size or colour.
 */
export function ProductPicker({ value, onChange, filter, placeholder = 'Search name, SKU or live code', disabled, className, ...rest }: ProductPickerProps) {
  const p = useFieldControl({ ...rest, disabled })
  const { index, isPending } = useCatalogIndex()
  const [query, setQuery] = useState('')
  const [open, setOpen] = useState(false)
  const [active, setActive] = useState(0)
  const listId = useId()
  const inputRef = useRef<HTMLInputElement>(null)
  const selected = value ? index.byId.get(value) : undefined

  const pool = useMemo(() => (filter ? index.all.filter((x) => !x.archived_at && filter(x)) : index.leaves), [index, filter])
  const results = useMemo(() => matchProducts(pool, query), [pool, query])

  function pick(prod: Product) {
    onChange(prod.id, prod)
    setQuery('')
    setOpen(false)
  }

  function onKeyDown(e: KeyboardEvent<HTMLInputElement>) {
    if (e.key === 'ArrowDown') {
      e.preventDefault()
      setOpen(true)
      setActive((a) => Math.min(results.length - 1, a + 1))
    } else if (e.key === 'ArrowUp') {
      e.preventDefault()
      setActive((a) => Math.max(0, a - 1))
    } else if (e.key === 'Enter') {
      if (open && results[active]) {
        e.preventDefault()
        pick(results[active]!)
      }
    } else if (e.key === 'Escape') {
      if (open) {
        e.preventDefault()
        e.stopPropagation()
        setOpen(false)
      }
    }
  }

  if (selected && !open) {
    return (
      <div
        className={cn(
          'flex h-auto min-h-8.5 w-full min-w-0 items-center gap-2 rounded-md border border-line-strong bg-surface px-2 py-1 shadow-xs',
          p['aria-invalid'] && 'border-down',
          disabled && 'opacity-70',
          className,
        )}
      >
        <ProductThumb product={selected} size={24} />
        <button
          type="button"
          id={p.id}
          disabled={disabled}
          aria-describedby={p['aria-describedby']}
          onClick={() => {
            setOpen(true)
            requestAnimationFrame(() => inputRef.current?.focus())
          }}
          className="min-w-0 flex-1 rounded-sm text-left outline-none focus-visible:ring-2 focus-visible:ring-[var(--stock-ink)]"
        >
          <span className="block truncate text-sm text-fg">{selected.name}</span>
          <span className="block truncate font-mono text-2xs text-fg-subtle">
            {selected.sku}
            {selected.codes[0] ? `  ${selected.codes[0]}` : ''}
          </span>
        </button>
        {!disabled ? (
          <button
            type="button"
            aria-label="Clear product"
            onClick={() => onChange(null, null)}
            className="rounded-sm p-1 text-fg-subtle outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-[var(--stock-ink)]"
          >
            <X className="size-3.5" aria-hidden="true" />
          </button>
        ) : null}
      </div>
    )
  }

  return (
    <div className={cn('relative min-w-0', className)}>
      <Search className="pointer-events-none absolute left-2.5 top-1/2 size-4 -translate-y-1/2 text-fg-subtle" aria-hidden="true" />
      <input
        ref={inputRef}
        id={p.id}
        role="combobox"
        aria-expanded={open}
        aria-controls={listId}
        aria-autocomplete="list"
        aria-activedescendant={open && results[active] ? `${listId}-${results[active]!.id}` : undefined}
        aria-invalid={p['aria-invalid']}
        aria-describedby={p['aria-describedby']}
        disabled={disabled}
        value={query}
        placeholder={isPending ? 'Loading catalog…' : placeholder}
        autoComplete="off"
        spellCheck={false}
        onChange={(e) => {
          setQuery(e.target.value)
          setActive(0)
          setOpen(true)
        }}
        onFocus={() => setOpen(true)}
        onBlur={() => setTimeout(() => setOpen(false), 120)}
        onKeyDown={onKeyDown}
        className={cn(
          'h-8.5 w-full min-w-0 rounded-md border border-line-strong bg-surface pl-8.5 pr-3 text-sm text-fg shadow-xs outline-none placeholder:text-fg-faint',
          'focus-visible:border-[var(--stock-ink)] focus-visible:ring-3 focus-visible:ring-[var(--stock-season)]/20',
          // an invalid field keeps its red border, so its focus cue is a solid red ring (BUG-1051, as BUG-0271)
          'aria-invalid:border-down aria-invalid:focus-visible:ring-2 aria-invalid:focus-visible:ring-down',
        )}
      />
      {open ? (
        <ul
          id={listId}
          role="listbox"
          aria-label="Products"
          className="owletly-scroll absolute left-0 right-0 top-full z-30 mt-1 max-h-72 overflow-y-auto rounded-lg border border-line bg-surface p-1 shadow-popover"
        >
          {results.length === 0 ? (
            <li className="px-3 py-2.5 text-sm text-fg-subtle">{isPending ? 'Loading…' : `No product matches "${query}".`}</li>
          ) : (
            results.map((r, i) => (
              <li
                key={r.id}
                id={`${listId}-${r.id}`}
                role="option"
                aria-selected={i === active}
                onMouseDown={(e) => {
                  e.preventDefault()
                  pick(r)
                }}
                onMouseEnter={() => setActive(i)}
                className={cn('flex cursor-pointer items-center gap-2.5 rounded-md px-2 py-1.5', i === active && 'bg-surface-2')}
              >
                <ProductThumb product={r} size={28} />
                <span className="min-w-0 flex-1">
                  <span className="block truncate text-sm text-fg">{r.name}</span>
                  {r.name_bn ? <Bn className="block truncate text-fg-subtle">{r.name_bn}</Bn> : null}
                </span>
                <span className="shrink-0 text-right font-mono text-2xs text-fg-subtle">
                  <span className="block">{r.sku}</span>
                  {r.codes[0] ? <span className="block text-fg-muted">{r.codes[0]}</span> : null}
                </span>
              </li>
            ))
          )}
        </ul>
      ) : null}
    </div>
  )
}
