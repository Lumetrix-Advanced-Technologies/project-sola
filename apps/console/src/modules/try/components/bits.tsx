import { useMemo, useState } from 'react'
import { Search } from 'lucide-react'
import type { Product } from '@owletly/sdk/modules/stock'
import { Badge, Input, Skeleton, Tooltip, cn } from '@owletly/ui'
import type { AssetStatus } from '@owletly/sdk/modules/try'
import { NO_PERMISSION } from '../../pulse/lib/permissions'
import { ASSET_STATUS } from '../lib/labels'

function monogram(name: string): string {
  const words = name.split(/\s+/).filter((w) => /^[A-Za-z]/.test(w))
  return (
    words
      .slice(0, 2)
      .map((w) => w[0]!.toUpperCase())
      .join('') || name.slice(0, 1)
  )
}

/**
 * Product photo over a monogram tile. The monogram is always drawn; the photo fades in only once it has loaded, so a
 * missing photo (the demo seed points at paths nothing serves) never shows a broken-image icon.
 */
export function ProductThumb({ product, size = 40, className }: { product: Pick<Product, 'name' | 'images'> | undefined; size?: number; className?: string }) {
  const src = product?.images?.[0]
  const [loaded, setLoaded] = useState<string | null>(null)
  const [failed, setFailed] = useState<string | null>(null)
  return (
    <span
      aria-hidden="true"
      style={{ width: size, height: size }}
      className={cn('relative flex shrink-0 select-none items-center justify-center overflow-hidden rounded-md border border-line bg-surface-2', className)}
    >
      {loaded !== src ? <span className={cn('font-display font-medium text-fg-faint', size < 48 ? 'text-xs' : 'text-xl')}>{monogram(product?.name ?? '?')}</span> : null}
      {src && failed !== src ? (
        <img
          src={src}
          alt=""
          loading="lazy"
          referrerPolicy="no-referrer"
          onLoad={() => setLoaded(src)}
          onError={() => setFailed(src)}
          className={cn('absolute inset-0 size-full object-cover transition-opacity duration-200', loaded === src ? 'opacity-100' : 'opacity-0')}
        />
      ) : null}
    </span>
  )
}

export function AssetStatusBadge({ status, reason }: { status: AssetStatus; reason?: string }) {
  const s = ASSET_STATUS[status] ?? { label: status, tone: 'neutral' as const }
  const dot = <span className={cn('size-1.5 rounded-full', status === 'ready' ? 'bg-ok' : status === 'failed' ? 'bg-down' : 'animate-pulse bg-info motion-reduce:animate-none')} />
  const badge = (
    <Badge tone={s.tone} icon={dot} title={reason || undefined}>
      {s.label}
    </Badge>
  )
  return badge
}

/** An action the role cannot take: shown disabled with the reason on hover/focus, so the layout never jumps. */
export function Gate({ allowed, loading, children }: { allowed: boolean; loading?: boolean; children: React.ReactElement }) {
  if (allowed || loading) return children
  return (
    <Tooltip content={NO_PERMISSION}>
      <span tabIndex={0} className="inline-flex rounded-md outline-none focus-visible:ring-2 focus-visible:ring-[var(--area-ink)]">
        {children}
      </span>
    </Tooltip>
  )
}

/**
 * Pick a product from the catalogue: type to narrow by name, Bengali name or SKU. Keyboard: arrows move, Enter picks.
 */
export function ProductPicker({
  products,
  loading,
  onPick,
  exclude,
  note,
}: {
  products: Product[]
  loading?: boolean
  onPick: (p: Product) => void
  /** Products to mark (e.g. "has try-on"). */
  exclude?: Set<string>
  note?: (p: Product) => string | null
}) {
  const [q, setQ] = useState('')
  const [active, setActive] = useState(0)
  const list = useMemo(() => {
    const t = q.trim().toLowerCase()
    const hit = t ? products.filter((p) => p.name.toLowerCase().includes(t) || p.sku.toLowerCase().includes(t) || (p.name_bn ?? '').includes(q.trim())) : products
    return hit.slice(0, 50)
  }, [products, q])
  const cur = Math.min(active, Math.max(0, list.length - 1))
  return (
    <div className="flex flex-col gap-2">
      <Input
        // <dialog>.showModal() moves focus to the first [autofocus] element; React's autoFocus prop sets no attribute
        ref={(el) => {
          el?.setAttribute('autofocus', '')
        }}
        autoFocus
        size="md"
        leading={<Search className="size-4" aria-hidden="true" />}
        placeholder="Search by name or SKU"
        aria-label="Search products"
        value={q}
        onChange={(e) => {
          setQ(e.target.value)
          setActive(0)
        }}
        onKeyDown={(e) => {
          if (e.key === 'ArrowDown') {
            e.preventDefault()
            setActive((a) => Math.min(list.length - 1, a + 1))
          } else if (e.key === 'ArrowUp') {
            e.preventDefault()
            setActive((a) => Math.max(0, a - 1))
          } else if (e.key === 'Enter' && list[cur]) {
            e.preventDefault()
            onPick(list[cur]!)
          }
        }}
        aria-controls="try-product-options"
        aria-activedescendant={list[cur] ? `try-product-${list[cur]!.id}` : undefined}
        role="combobox"
        aria-expanded="true"
        aria-autocomplete="list"
      />
      {loading ? (
        <div className="flex flex-col gap-2">
          {[0, 1, 2, 3].map((i) => (
            <Skeleton key={i} className="h-11" />
          ))}
        </div>
      ) : list.length === 0 ? (
        <p className="px-1 py-6 text-center text-sm text-fg-muted">{q ? `No product matches “${q}”.` : 'The catalogue has no products yet. Add one in Stock first.'}</p>
      ) : (
        <ul id="try-product-options" role="listbox" aria-label="Products" className="owletly-scroll relative max-h-80 overflow-y-auto rounded-md border border-line">
          {list.map((p, i) => {
            const extra = note?.(p)
            return (
              <li
                key={p.id}
                id={`try-product-${p.id}`}
                role="option"
                aria-selected={i === cur}
                onMouseEnter={() => setActive(i)}
                onClick={() => onPick(p)}
                className={cn('flex cursor-pointer items-center gap-3 border-b border-line px-3 py-2 last:border-0', i === cur ? 'bg-surface-2' : 'bg-surface')}
              >
                <ProductThumb product={p} size={32} />
                <span className="min-w-0 flex-1">
                  <span className="block truncate text-sm font-medium text-fg">{p.name}</span>
                  <span className="block truncate text-xs text-fg-subtle">
                    {p.sku}
                    {p.name_bn ? <span className="ml-2 font-bengali" lang="bn">{p.name_bn}</span> : null}
                  </span>
                </span>
                {extra || exclude?.has(p.id) ? <span className="shrink-0 text-xs text-fg-subtle">{extra ?? 'has try-on'}</span> : null}
              </li>
            )
          })}
        </ul>
      )}
    </div>
  )
}
