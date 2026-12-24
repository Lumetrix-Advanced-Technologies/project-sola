import { useEffect, useMemo, useState } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router'
import { useInfiniteQuery } from '@tanstack/react-query'
import { Archive, LayoutGrid, List, PackagePlus, Search, TriangleAlert } from 'lucide-react'
import { useOwletlyClient } from '@owletly/sdk/react'
import type { ProblemError } from '@owletly/sdk'
import { stock, stockKeys, type Product, type ProductListParams, type ProductType } from '@owletly/sdk/modules/stock'
import { Badge, Button, Card, DataTable, EmptyState, Input, Select, Skeleton, Tooltip, buttonClass, cn, safeStorage, type Column } from '@owletly/ui'
import { StockPage } from '../components/StockPage'
import { Bn, CodeChips, Gate, ProductThumb, Segmented } from '../components/bits'
import { SeasonGlyph } from '../components/SeasonRing'
import { LiveQuote } from '../components/QuoteBits'
import { ProblemNotice } from '../lib/problem'
import { PERM, useCatalogPricing, usePermissions } from '../lib/permissions'
import { useCategories } from '../lib/queries'
import { LOW_STOCK_DEFAULT, useStockTotals, type StockTotals } from '../lib/hooks'
import { formatSeason } from '../lib/season'
import { dhakaMonth } from '../lib/dates'
import { formatQty } from '../lib/qty'
import { PRODUCT_TYPE } from '../lib/labels'

const VIEW_KEY = 'owletly.console.stock.productsView'
const PAGE = 24
/** Why a branch manager (or a member narrowed to branches) cannot add a product (B7 review fix). */
const NEW_PRODUCT_PRICES = 'A new product sets a price for every branch and the online shop, so an owner or admin adds it.'

type SeasonFilter = 'all' | 'seasonal' | 'regular'

function useDebounced<T>(value: T, ms = 250): T {
  const [v, setV] = useState(value)
  useEffect(() => {
    const t = setTimeout(() => setV(value), ms)
    return () => clearTimeout(t)
  }, [value, ms])
  return v
}

function StockLine({ t, loading, threshold = LOW_STOCK_DEFAULT, type }: { t: StockTotals | undefined; loading: boolean; threshold?: number; type: ProductType }) {
  if (type === 'service') return <span className="text-xs text-fg-subtle">No stock (service)</span>
  if (loading) return <Skeleton className="h-4 w-28" />
  if (!t) return <span className="text-xs text-fg-subtle">—</span>
  const low = t.available < threshold
  return (
    <span className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-fg-muted">
      <span>
        <span className="font-medium tabular-nums text-fg">{formatQty(t.available)}</span> available
      </span>
      {t.reserved > 0 ? <span className="tabular-nums">{formatQty(t.reserved)} held</span> : null}
      {low ? (
        <Badge tone={t.available <= 0 ? 'down' : 'degraded'} icon={<TriangleAlert aria-hidden="true" />}>
          {t.available <= 0 ? 'Sold out' : 'Low'}
        </Badge>
      ) : null}
    </span>
  )
}

function ProductCard({ p, t, stockLoading, nowMonth }: { p: Product; t: StockTotals | undefined; stockLoading: boolean; nowMonth: number }) {
  return (
    <Card interactive className="group relative flex flex-col overflow-hidden">
      <ProductThumb product={p} size="fill" className="rounded-none border-0 border-b" />
      <div className="flex flex-1 flex-col gap-2.5 p-3.5">
        <div className="min-w-0">
          <Link
            to={`/stock/products/${p.id}`}
            className="line-clamp-2 text-sm font-medium text-fg outline-none after:absolute after:inset-0 after:rounded-lg focus-visible:after:ring-2 focus-visible:after:ring-[var(--stock-ink)]"
          >
            {p.name}
          </Link>
          {p.name_bn ? <Bn className="mt-0.5 block truncate text-fg-muted">{p.name_bn}</Bn> : null}
        </div>
        <LiveQuote productId={p.id} fallbackMinor={p.list_price_minor} currency={p.currency} />
        <div className="mt-auto flex flex-col gap-1.5 border-t border-line pt-2.5">
          <div className="flex items-center justify-between gap-2">
            <CodeChips codes={p.codes} max={2} />
            {p.is_seasonal ? (
              <span className="flex items-center gap-1 text-2xs text-fg-muted">
                <SeasonGlyph months={p.active_months} nowMonth={nowMonth} size={16} />
                {formatSeason(p.active_months)}
              </span>
            ) : null}
          </div>
          <StockLine t={t} loading={stockLoading} type={p.type} />
          <span className="font-mono text-2xs text-fg-subtle">
            {p.sku}
            {p.variant_count ? <span className="font-sans"> with {p.variant_count} variants</span> : null}
          </span>
        </div>
      </div>
      {p.archived_at ? (
        <Badge tone="neutral" icon={<Archive aria-hidden="true" />} className="absolute left-2 top-2">
          Archived
        </Badge>
      ) : null}
    </Card>
  )
}

export function Component() {
  const client = useOwletlyClient()
  const navigate = useNavigate()
  const perms = usePermissions()
  const pricing = useCatalogPricing()
  const canCreate = perms.can(PERM.product) && pricing.allowed
  const [params, setParams] = useSearchParams()
  const [view, setView] = useState<'grid' | 'list'>(() => (safeStorage.get(VIEW_KEY) === 'list' ? 'list' : 'grid'))
  const [text, setText] = useState(params.get('q') ?? '')
  const q = useDebounced(text.trim())
  const category = params.get('category') ?? ''
  const season = (params.get('season') as SeasonFilter | null) ?? 'all'
  const type = (params.get('type') as ProductType | null) ?? ''
  const archived = params.get('archived') === '1'
  const categories = useCategories()
  const nowMonth = dhakaMonth(new Date())

  useEffect(() => {
    safeStorage.set(VIEW_KEY, view)
  }, [view])

  // keep ?q= in the URL so a search can be shared and survives a reload
  useEffect(() => {
    const cur = params.get('q') ?? ''
    if (cur === q) return
    const next = new URLSearchParams(params)
    if (q) next.set('q', q)
    else next.delete('q')
    setParams(next, { replace: true })
  }, [q, params, setParams])

  function setFilter(key: string, value: string) {
    const next = new URLSearchParams(params)
    if (value) next.set(key, value)
    else next.delete(key)
    setParams(next, { replace: true })
  }

  const listParams: ProductListParams = {
    limit: PAGE,
    q: q || undefined,
    category_id: category || undefined,
    seasonal: season === 'all' ? undefined : season === 'seasonal',
    type: type || undefined,
    include_archived: archived || undefined,
  }

  const list = useInfiniteQuery<Awaited<ReturnType<typeof stock.listProducts>>, ProblemError>({
    queryKey: stockKeys.products(listParams),
    initialPageParam: null as string | null,
    queryFn: ({ pageParam, signal }) => stock.listProducts(client, { ...listParams, cursor: pageParam as string | null }, { signal }),
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    staleTime: 30_000,
  })
  const products = useMemo(() => list.data?.pages.flatMap((p) => p.data) ?? [], [list.data])
  const { totals, isPending: stockPending } = useStockTotals(products)
  const filtered = Boolean(q || category || season !== 'all' || type || archived)

  const columns: Column<Product>[] = [
    {
      id: 'name',
      header: 'Product',
      accessor: (p) => p.name,
      sortable: true,
      cell: (p) => (
        <div className="flex min-w-[180px] max-w-[260px] items-center gap-3">
          <ProductThumb product={p} size={40} />
          <div className="min-w-0">
            <Link to={`/stock/products/${p.id}`} className="block truncate font-medium text-fg outline-none hover:underline focus-visible:underline" onClick={(e) => e.stopPropagation()}>
              {p.name}
            </Link>
            {p.name_bn ? <Bn className="block truncate text-fg-muted">{p.name_bn}</Bn> : null}
          </div>
        </div>
      ),
    },
    { id: 'codes', header: 'Live codes', cell: (p) => <CodeChips codes={p.codes} max={2} /> },
    {
      // the category rides under the SKU, so the list fits a laptop without sideways scrolling
      id: 'sku',
      header: 'SKU and category',
      accessor: (p) => p.sku,
      sortable: true,
      hideOnMobile: true,
      cell: (p) => (
        <span className="flex flex-col">
          <span className="whitespace-nowrap font-mono text-xs text-fg-muted">{p.sku}</span>
          <span className="text-xs text-fg-subtle">{p.category_name ?? 'No category'}</span>
        </span>
      ),
    },
    {
      id: 'season',
      header: 'Season',
      hideOnMobile: true,
      accessor: (p) => (p.is_seasonal ? formatSeason(p.active_months) : ''),
      cell: (p) =>
        p.is_seasonal ? (
          <span className="flex items-center gap-1.5 whitespace-nowrap text-sm">
            <SeasonGlyph months={p.active_months} nowMonth={nowMonth} />
            {formatSeason(p.active_months)}
          </span>
        ) : (
          <span className="text-fg-faint">All year</span>
        ),
    },
    {
      id: 'variants',
      header: 'Variants',
      align: 'right',
      hideOnMobile: true,
      accessor: (p) => p.variant_count,
      sortable: true,
      cell: (p) => (p.variant_count ? <span className="tabular-nums">{p.variant_count}</span> : <span className="text-fg-faint">—</span>),
    },
    { id: 'price', header: 'Price now', cell: (p) => <LiveQuote productId={p.id} layout="inline" fallbackMinor={p.list_price_minor} currency={p.currency} /> },
    {
      id: 'available',
      header: 'Available',
      align: 'right',
      accessor: (p) => totals.get(p.id)?.available ?? null,
      sortable: true,
      cell: (p) => {
        if (p.type === 'service') return <span className="text-fg-faint">Service</span>
        const t = totals.get(p.id)
        if (!t) return stockPending ? <Skeleton className="ml-auto h-3.5 w-10" /> : <span className="text-fg-faint">—</span>
        const low = t.available < LOW_STOCK_DEFAULT
        return (
          <span className={cn('inline-flex items-center justify-end gap-1.5 whitespace-nowrap tabular-nums', low && 'font-medium text-degraded')}>
            {low ? <TriangleAlert className="size-3.5" aria-label={t.available <= 0 ? 'Sold out' : 'Low stock'} /> : null}
            {formatQty(t.available)}
            {t.reserved > 0 ? <span className="text-xs font-normal text-fg-subtle">+{formatQty(t.reserved)} held</span> : null}
          </span>
        )
      },
    },
  ]

  const typeOptions = [{ value: '', label: 'Every type' }, ...(['stockable', 'consumable', 'service'] as const).map((t) => ({ value: t, label: PRODUCT_TYPE[t].label }))]

  return (
    <StockPage
      title="Products"
      description="Your catalog: sizes and colours, live codes for Facebook Live and chat, Bangla names, and seasonal prices."
      actions={
        <Gate allowed={canCreate} loading={perms.loading || pricing.loading} reason={perms.can(PERM.product) ? NEW_PRODUCT_PRICES : undefined}>
          <Button variant="primary" icon={<PackagePlus />} onClick={() => navigate('/stock/products/new')}>
            New product
          </Button>
        </Gate>
      }
    >
      <div className="flex flex-wrap items-center gap-2">
        <div className="w-full sm:w-72 xl:w-96">
          <label htmlFor="stock-q" className="sr-only">
            Search products
          </label>
          <Input
            id="stock-q"
            type="search"
            leading={<Search />}
            placeholder="Name, বাংলা নাম, SKU or live code (A12)"
            value={text}
            onChange={(e) => setText(e.target.value)}
          />
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Select
            aria-label="Category"
            value={category}
            onChange={(e) => setFilter('category', e.target.value)}
            className="w-44"
            options={[{ value: '', label: 'Every category' }, ...categories.list.filter((c) => !c.archived_at).map((c) => ({ value: c.id, label: c.name }))]}
          />
          <Select aria-label="Product type" value={type} onChange={(e) => setFilter('type', e.target.value)} className="w-36" options={typeOptions} />
          <Segmented<SeasonFilter>
            label="Season"
            value={season}
            onChange={(v) => setFilter('season', v === 'all' ? '' : v)}
            options={[
              { value: 'all', label: 'All' },
              { value: 'seasonal', label: 'Seasonal' },
              { value: 'regular', label: 'All year' },
            ]}
          />
          <Button size="sm" variant={archived ? 'secondary' : 'ghost'} aria-pressed={archived} icon={<Archive />} onClick={() => setFilter('archived', archived ? '' : '1')}>
            Archived
          </Button>
        </div>
        <div className="ml-auto flex items-center gap-1">
          <Tooltip content="Grid">
            <button
              type="button"
              aria-label="Grid view"
              aria-pressed={view === 'grid'}
              onClick={() => setView('grid')}
              className={buttonClass({ variant: view === 'grid' ? 'secondary' : 'ghost', size: 'sm', className: 'px-2!' })}
            >
              <LayoutGrid />
            </button>
          </Tooltip>
          <Tooltip content="List">
            <button
              type="button"
              aria-label="List view"
              aria-pressed={view === 'list'}
              onClick={() => setView('list')}
              className={buttonClass({ variant: view === 'list' ? 'secondary' : 'ghost', size: 'sm', className: 'px-2!' })}
            >
              <List />
            </button>
          </Tooltip>
        </div>
      </div>

      {list.error ? <ProblemNotice error={list.error} onRetry={() => void list.refetch()} /> : null}

      {!list.error && !list.isPending && products.length === 0 ? (
        <Card>
          {filtered ? (
            <EmptyState
              title="No product matches"
              description={q ? `Nothing in the catalog matches "${q}" with these filters. Try the live code (A12), the SKU or the Bangla name.` : 'No product matches these filters.'}
              action={
                <Button
                  onClick={() => {
                    setText('')
                    setParams(new URLSearchParams(), { replace: true })
                  }}
                >
                  Clear filters
                </Button>
              }
            />
          ) : (
            <EmptyState
              title="No products yet"
              description="Add your first product with its sizes, live code and Bangla name. Shoppers and owlKEEPER quote prices from here."
              action={
                <Gate allowed={canCreate} loading={perms.loading || pricing.loading} reason={perms.can(PERM.product) ? NEW_PRODUCT_PRICES : undefined}>
                  <Button variant="primary" icon={<PackagePlus />} onClick={() => navigate('/stock/products/new')}>
                    New product
                  </Button>
                </Gate>
              }
            />
          )}
        </Card>
      ) : view === 'grid' ? (
        <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-4 xl:grid-cols-5 2xl:grid-cols-6">
          {list.isPending
            ? Array.from({ length: 10 }, (_, i) => (
                <Card key={i} className="overflow-hidden">
                  <Skeleton className="aspect-[4/5] w-full rounded-none" />
                  <div className="flex flex-col gap-2 p-3.5">
                    <Skeleton className="h-4 w-3/4" />
                    <Skeleton className="h-3.5 w-1/2" />
                    <Skeleton className="h-5 w-20" />
                  </div>
                </Card>
              ))
            : products.map((p) => <ProductCard key={p.id} p={p} t={totals.get(p.id)} stockLoading={stockPending} nowMonth={nowMonth} />)}
        </div>
      ) : (
        <DataTable
          columns={columns}
          rows={list.isPending ? undefined : products}
          loading={list.isPending}
          getRowId={(p) => p.id}
          onRowClick={(p) => navigate(`/stock/products/${p.id}`)}
          caption="Products"
          density="compact"
        />
      )}

      {list.hasNextPage ? (
        <div className="flex justify-center">
          <Button variant="secondary" onClick={() => void list.fetchNextPage()} loading={list.isFetchingNextPage}>
            Load more products
          </Button>
        </div>
      ) : null}
      {!list.isPending && products.length > 0 ? (
        <p className="text-center text-xs text-fg-subtle">
          {products.length} {products.length === 1 ? 'product' : 'products'}
          {list.hasNextPage ? ' shown' : ''}. Variants are inside each product. Low means under {LOW_STOCK_DEFAULT} available in total.
        </p>
      ) : null}
    </StockPage>
  )
}
