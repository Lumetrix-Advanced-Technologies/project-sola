import { useRef, useState } from 'react'
import { Search } from 'lucide-react'
import { keepPreviousData } from '@tanstack/react-query'
import { stock, type Product } from '@owletly/sdk/modules/stock'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { Money, cn } from '@owletly/ui'
import { useCombobox } from '../../../lib/combobox'
import { useDebounced } from '../../../lib/hooks'
import { Bn } from './bits'

interface ProductSearchProps {
  onPick: (product: Product) => void
  /** Products already featured (shown, not offered twice). */
  exclude?: ReadonlySet<string>
  placeholder?: string
  disabled?: boolean
  id?: string
  className?: string
  'aria-describedby'?: string
}

/**
 * Combobox over the Stock catalog (server search: name, Bangla name, SKU, live code). Size/colour
 * templates are offered as one product: live picks the variant from the comment ("A2 M kalo").
 * Arrow keys move, Enter picks, Esc closes.
 */
export function ProductSearch({ onPick, exclude, placeholder = 'Search name, SKU or live code', disabled, className, ...rest }: ProductSearchProps) {
  const [query, setQuery] = useState('')
  const cb = useCombobox()
  const { open, setOpen, active, listId } = cb
  const inputRef = useRef<HTMLInputElement>(null)
  const q = useDebounced(query.trim(), 250)
  const results = useOwletlyQuery(
    ['live', 'product-search', q],
    (c, { signal }) => stock.listProducts(c, { q: q || undefined, limit: 12 }, { signal }),
    { enabled: open, staleTime: 30_000, placeholderData: keepPreviousData },
  )
  const items = (results.data?.data ?? []).filter((p) => !p.archived_at && p.type !== 'service' && !p.parent_id)

  function pick(p: Product) {
    if (exclude?.has(p.id)) return
    onPick(p)
    setQuery('')
    setOpen(false)
    inputRef.current?.focus()
  }

  // eslint-disable-next-line react-hooks/refs -- pick reads the input's ref when an option is picked, never while rendering
  const { input, option } = cb.bind(items, pick)

  const forbidden = results.error?.status === 403
  return (
    <div className={cn('relative min-w-0', className)}>
      <Search className="pointer-events-none absolute left-2.5 top-1/2 z-[1] size-4 -translate-y-1/2 text-fg-subtle" aria-hidden="true" />
      <input
        ref={inputRef}
        id={rest.id}
        {...input}
        aria-label={rest.id ? undefined : 'Add a product'}
        aria-describedby={rest['aria-describedby']}
        disabled={disabled}
        value={query}
        placeholder={placeholder}
        spellCheck={false}
        onChange={(e) => {
          setQuery(e.target.value)
          cb.typed()
        }}
        className={cn(
          'h-8.5 w-full min-w-0 rounded-md border border-line-strong bg-surface pl-8.5 pr-3 text-sm text-fg shadow-xs outline-none placeholder:text-fg-faint',
          'focus-visible:border-[var(--area-ink)] focus-visible:ring-3 focus-visible:ring-[var(--area-ink)]/20 disabled:opacity-60',
        )}
      />
      {open ? (
        <ul
          id={listId}
          role="listbox"
          aria-label="Products"
          className="owletly-scroll absolute left-0 right-0 top-full z-30 mt-1 max-h-80 overflow-y-auto rounded-lg border border-line bg-surface p-1 shadow-popover"
        >
          {forbidden ? (
            <li className="px-3 py-2.5 text-sm text-fg-subtle">Your role cannot read the Stock catalog.</li>
          ) : results.isError ? (
            <li className="px-3 py-2.5 text-sm text-down">Search failed. Type again to retry.</li>
          ) : items.length === 0 ? (
            <li className="px-3 py-2.5 text-sm text-fg-subtle">{results.isPending || results.isFetching ? 'Searching…' : q ? `No product matches "${q}".` : 'No products yet.'}</li>
          ) : (
            items.map((p, i) => {
              const taken = exclude?.has(p.id)
              return (
                <li
                  key={p.id}
                  {...option(p, i)}
                  aria-disabled={taken || undefined}
                  className={cn('flex cursor-pointer items-center gap-3 rounded-md px-2.5 py-1.5', i === active && 'bg-surface-2', taken && 'cursor-not-allowed opacity-50')}
                >
                  <span className="min-w-0 flex-1">
                    <span className="block truncate text-sm text-fg">{p.name}</span>
                    <span className="block truncate text-xs text-fg-subtle">
                      {p.variant_count > 0 ? `${p.variant_count} sizes or colours` : p.sku}
                      {taken ? ', already featured' : ''}
                    </span>
                    {p.name_bn ? <Bn className="block truncate text-fg-subtle">{p.name_bn}</Bn> : null}
                  </span>
                  <span className="shrink-0 text-right">
                    <span className="block font-mono text-[12px] font-medium text-fg">{p.codes[0] ?? '—'}</span>
                    <Money minor={p.list_price_minor} currency={p.currency} fraction="auto" className="text-xs text-fg-muted" />
                  </span>
                </li>
              )
            })
          )}
        </ul>
      ) : null}
    </div>
  )
}
