import { useDeferredValue, useId, useState } from 'react'
import { Search } from 'lucide-react'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { stock, type Product } from '@owletly/sdk/modules/stock'
import { Checkbox, Input, SkeletonText, cn } from '@owletly/ui'
import { ProblemNotice } from '../lib/problem'

/**
 * Search the workspace's products (server-side, by name or SKU).
 *  - `link`: a sellable unit, i.e. a variant or a product without variants (a channel listing links to one of those).
 *  - `publish`: a product as a whole, i.e. a template (its variants go along) or a product without variants.
 */
export type PickMode = 'link' | 'publish'

export function pickable(p: Pick<Product, 'parent_id' | 'variant_count' | 'archived_at' | 'type'>, mode: PickMode): boolean {
  if (p.archived_at || p.type === 'service') return false
  return mode === 'link' ? p.variant_count === 0 : p.parent_id === null
}

interface BaseProps {
  mode: PickMode
  label: string
  /** Pre-fills the search (a listing's title or SKU). */
  initialQuery?: string
}

export function useProductSearch(q: string, mode: PickMode) {
  const query = useDeferredValue(q.trim())
  return useOwletlyQuery(
    ['connect', 'product-search', mode, query],
    (c, { signal }) => stock.listProducts(c, { q: query || undefined, include_variants: mode === 'link', limit: 30 }, { signal }),
    { staleTime: 30_000 },
  )
}

/** Single choice (link a listing). */
export function ProductPicker({ mode, label, initialQuery = '', value, onChange }: BaseProps & { value: string | undefined; onChange: (p: Product) => void }) {
  const [q, setQ] = useState(initialQuery)
  const res = useProductSearch(q, mode)
  const id = useId()
  const rows = (res.data?.data ?? []).filter((p) => pickable(p, mode))
  return (
    <div className="flex flex-col gap-2">
      <label htmlFor={id} className="text-sm font-medium text-fg">
        {label}
      </label>
      <Input id={id} value={q} onChange={(e) => setQ(e.target.value)} leading={<Search />} placeholder="Search by name or SKU" spellCheck={false} />
      <div role="radiogroup" aria-label={label} className="max-h-64 overflow-y-auto rounded-lg border border-line">
        {res.isPending ? (
          <div className="p-3">
            <SkeletonText lines={3} label="Searching products" />
          </div>
        ) : res.isError ? (
          <ProblemNotice error={res.error} compact className="m-2" />
        ) : rows.length === 0 ? (
          <p className="p-3 text-sm text-fg-muted">No product matches “{q}”.</p>
        ) : (
          rows.map((p) => (
            <label key={p.id} className={cn('flex cursor-pointer items-center gap-3 border-b border-line px-3 py-2 text-sm last:border-b-0 has-[:focus-visible]:bg-fg/5', value === p.id && 'bg-accent-soft')}>
              <input type="radio" name={id} checked={value === p.id} onChange={() => onChange(p)} className="accent-[var(--color-accent-fill)]" />
              <span className="min-w-0 flex-1">
                <span className="block truncate text-fg">{p.name}</span>
                <span className="block truncate font-mono text-xs text-fg-subtle">{p.sku}</span>
              </span>
            </label>
          ))
        )}
      </div>
    </div>
  )
}

/** Several choices (publish products), at most `max`. */
export function ProductMultiPicker({ mode, label, selected, onToggle, max = 50 }: BaseProps & { selected: Map<string, Product>; onToggle: (p: Product) => void; max?: number }) {
  const [q, setQ] = useState('')
  const res = useProductSearch(q, mode)
  const id = useId()
  const rows = (res.data?.data ?? []).filter((p) => pickable(p, mode))
  return (
    <div className="flex flex-col gap-2">
      <label htmlFor={id} className="text-sm font-medium text-fg">
        {label}
      </label>
      <Input id={id} value={q} onChange={(e) => setQ(e.target.value)} leading={<Search />} placeholder="Search by name or SKU" spellCheck={false} />
      <div className="max-h-72 overflow-y-auto rounded-lg border border-line" role="group" aria-label={label}>
        {res.isPending ? (
          <div className="p-3">
            <SkeletonText lines={4} label="Searching products" />
          </div>
        ) : res.isError ? (
          <ProblemNotice error={res.error} compact className="m-2" />
        ) : rows.length === 0 ? (
          <p className="p-3 text-sm text-fg-muted">{q ? `No product matches “${q}”.` : 'No products yet. Add products in Stock first.'}</p>
        ) : (
          rows.map((p) => (
            <div key={p.id} className="border-b border-line px-3 py-2 last:border-b-0">
              <Checkbox
                checked={selected.has(p.id)}
                disabled={!selected.has(p.id) && selected.size >= max}
                onChange={() => onToggle(p)}
                label={p.name}
                description={`${p.sku}${p.variant_count ? ` · ${p.variant_count} variants` : ''}`}
              />
            </div>
          ))
        )}
      </div>
      <p className="text-xs text-fg-subtle" aria-live="polite">
        {selected.size} selected{selected.size >= max ? ` (the most at once is ${max})` : ''}
      </p>
    </div>
  )
}
