import { useId, useState, type KeyboardEvent, type MouseEvent } from 'react'
import { ArrowLeft, PackagePlus, Search } from 'lucide-react'
import { stock, stockKeys, type Product, type SearchResult } from '@owletly/sdk/modules/stock'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, Money, Spinner, cn } from '@owletly/ui'
import { useDebounced } from '../../crm/shared/hooks'
import { Bn } from '../../crm/shared/ui'
import { priceRuleLabel } from '../lib/labels'

export interface PickedProduct {
  product_id: string
  name: string
  sku: string
  /** Catalog price at the moment of picking (the order quote is authoritative). */
  price_minor: number
  currency: string
  attributes: Record<string, string>
}

type Option = { kind: 'product'; p: SearchResult } | { kind: 'variant'; p: Product } | { kind: 'back' }

/**
 * Catalog search for order lines (names in English or Bengali, SKU, live codes like "A12"). A product
 * with sizes or colours opens its variants in place: sales only accepts the variant itself.
 */
export function ProductPicker({ onPick, disabled }: { onPick: (p: PickedProduct) => void; disabled?: boolean }) {
  const [q, setQ] = useState('')
  const [open, setOpen] = useState(false)
  const [active, setActive] = useState(0)
  const [template, setTemplate] = useState<SearchResult | null>(null)
  const listId = useId()
  const dq = useDebounced(q.trim(), 200)

  const search = useOwletlyQuery(stockKeys.search(dq), (c, { signal }) => stock.search(c, dq, { limit: 8 }, { signal }), { enabled: open && dq.length >= 1 && !template, staleTime: 30_000 })
  const vparams = { parent_id: template?.id ?? '', limit: 50 }
  const variants = useOwletlyQuery(stockKeys.products(vparams), (c, { signal }) => stock.listProducts(c, vparams, { signal }), { enabled: Boolean(template), staleTime: 30_000 })

  const options: Option[] = template
    ? [{ kind: 'back' }, ...(variants.data?.data ?? []).filter((v) => !v.archived_at).map((p) => ({ kind: 'variant' as const, p }))]
    : (search.data?.data ?? []).map((p) => ({ kind: 'product' as const, p }))

  function reset() {
    setQ('')
    setTemplate(null)
    setActive(0)
  }

  function choose(i: number) {
    const o = options[i]
    if (!o) return
    if (o.kind === 'back') {
      setTemplate(null)
      setActive(0)
      return
    }
    if (o.kind === 'product' && o.p.variant_count > 0) {
      setTemplate(o.p)
      setActive(1)
      return
    }
    const p = o.p
    const price = o.kind === 'product' ? o.p.quote.price.minor : o.p.list_price_minor
    onPick({ product_id: p.id, name: p.name, sku: p.sku, price_minor: price, currency: p.currency, attributes: p.attributes ?? {} })
    reset()
    requestAnimationFrame(() => document.getElementById(`${listId}-input`)?.focus())
  }

  function onKeyDown(e: KeyboardEvent<HTMLInputElement>) {
    const n = options.length
    if (e.key === 'ArrowDown') {
      e.preventDefault()
      setOpen(true)
      setActive((a) => (n ? (a + 1) % n : 0))
    } else if (e.key === 'ArrowUp') {
      e.preventDefault()
      setActive((a) => (n ? (a - 1 + n) % n : 0))
    } else if (e.key === 'Enter') {
      if (open && n) {
        e.preventDefault()
        choose(active)
      }
    } else if (e.key === 'Escape') {
      if (template) {
        e.preventDefault()
        setTemplate(null)
      } else if (open) {
        e.preventDefault()
        e.stopPropagation()
        setOpen(false)
      }
    } else if (e.key === 'Backspace' && template && !q) {
      setTemplate(null)
    }
  }

  const expanded = open && (dq.length >= 1 || Boolean(template))
  const loading = template ? variants.isPending : search.isFetching
  return (
    <div className="relative">
      <div className="relative flex items-center">
        <Search className="pointer-events-none absolute left-3 size-4 text-fg-subtle" aria-hidden="true" />
        <input
          id={`${listId}-input`}
          role="combobox"
          aria-label="Add a product"
          aria-expanded={expanded}
          aria-controls={listId}
          aria-autocomplete="list"
          aria-activedescendant={expanded && options.length ? `${listId}-${active}` : undefined}
          autoComplete="off"
          spellCheck={false}
          disabled={disabled}
          value={q}
          placeholder={template ? `Pick a variant of ${template.name}` : 'Add a product: name, SKU or live code'}
          onChange={(e) => {
            setQ(e.target.value)
            setTemplate(null)
            setOpen(true)
            setActive(0)
          }}
          onFocus={() => setOpen(true)}
          onBlur={() => setTimeout(() => setOpen(false), 150)}
          onKeyDown={onKeyDown}
          className="h-10 w-full rounded-md border border-line-strong bg-surface pl-9 pr-9 text-sm text-fg shadow-xs outline-none placeholder:text-fg-faint focus-visible:border-focus focus-visible:ring-3 focus-visible:ring-focus/20 disabled:opacity-60"
        />
        {loading && expanded ? <Spinner className="absolute right-3 size-4 text-fg-subtle" /> : null}
      </div>
      {expanded ? (
        <ul id={listId} role="listbox" aria-label={template ? `Variants of ${template.name}` : 'Products'} className="owletly-pop absolute inset-x-0 top-full z-30 mt-1 max-h-96 overflow-y-auto rounded-lg border border-line bg-surface p-1 shadow-popover">
          {(template ? variants.isError : search.isError) ? <li className="px-3 py-2 text-sm text-down">The catalog is not answering. Try again in a moment.</li> : null}
          {!template && !search.isPending && !search.isError && options.length === 0 ? <li className="px-3 py-2 text-sm text-fg-subtle">Nothing in the catalog matches “{dq}”.</li> : null}
          {options.map((o, i) => {
            const common = {
              id: `${listId}-${i}`,
              role: 'option' as const,
              'aria-selected': active === i,
              onMouseDown: (e: MouseEvent) => e.preventDefault(),
              onClick: () => choose(i),
              onMouseEnter: () => setActive(i),
              className: cn('flex cursor-pointer items-center gap-3 rounded-md px-2.5 py-2', active === i && 'bg-surface-2'),
            }
            if (o.kind === 'back')
              return (
                <li key="back" {...common} className={cn(common.className, 'text-sm text-fg-muted')}>
                  <ArrowLeft className="size-4" aria-hidden="true" />
                  Back to results
                </li>
              )
            if (o.kind === 'variant') {
              const attrs = Object.values(o.p.attributes ?? {}).join(' / ') || o.p.name
              return (
                <li key={o.p.id} {...common}>
                  <PackagePlus className="size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
                  <div className="min-w-0 flex-1">
                    <span className="block truncate text-sm font-medium text-fg">{attrs}</span>
                    <span className="block font-mono text-xs text-fg-subtle">{o.p.sku}</span>
                  </div>
                  <Money fraction="auto" minor={o.p.list_price_minor} currency={o.p.currency} className="text-sm text-fg-muted" />
                </li>
              )
            }
            const p = o.p
            const rule = priceRuleLabel(p.quote.rule)
            return (
              <li key={p.id} {...common}>
                <div className="min-w-0 flex-1">
                  <span className="flex items-center gap-2">
                    <span className="truncate text-sm font-medium text-fg">{p.name}</span>
                    {p.variant_count > 0 ? <Badge>{p.variant_count} variants</Badge> : null}
                  </span>
                  <span className="flex min-w-0 items-center gap-2 text-xs text-fg-subtle">
                    <span className="font-mono">{p.sku}</span>
                    {p.codes?.length ? <span className="font-mono">{p.codes.join(', ')}</span> : null}
                    {p.name_bn ? <Bn className="truncate">{p.name_bn}</Bn> : null}
                  </span>
                </div>
                <span className="flex shrink-0 flex-col items-end gap-0.5">
                  <Money fraction="auto" minor={p.quote.price.minor} currency={p.quote.price.currency} className="text-sm text-fg" />
                  {rule ? <span className="text-xs text-fg-subtle">{rule}</span> : null}
                </span>
              </li>
            )
          })}
          {template && variants.data && options.length === 1 ? <li className="px-3 py-2 text-sm text-fg-subtle">This product has no active variants.</li> : null}
        </ul>
      ) : null}
    </div>
  )
}
