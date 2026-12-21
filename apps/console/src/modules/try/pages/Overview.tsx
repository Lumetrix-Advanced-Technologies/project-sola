import { useMemo, useState } from 'react'
import { Link, useNavigate } from 'react-router'
import { ChevronRight, CircleAlert, Link2, Plus, TriangleAlert } from 'lucide-react'
import type { ProductFunnel, TryAsset } from '@owletly/sdk/modules/try'
import { Button, Dialog, EmptyState, Skeleton, cn } from '@owletly/ui'
import { TryPage } from '../components/TryPage'
import { Section } from '../../pulse/components/AreaFrame'
import { AssetStatusBadge, Gate, ProductPicker, ProductThumb } from '../components/bits'
import { IssueLinkDialog } from '../components/Links'
import { bpPct, count } from '../../pulse/lib/labels'
import { PERM, usePermissions } from '../../pulse/lib/permissions'
import { ProblemNotice } from '../../pulse/lib/problem'
import { presetRange, useWorkspaceToday } from '../../pulse/lib/range'
import { KIND, KIND_ORDER, statusReason } from '../lib/labels'
import { useAnalytics, useAssets, useCatalog, useTryMeta } from '../lib/queries'

export function Component() {
  const perms = usePermissions()
  const meta = useTryMeta()
  const assets = useAssets()
  const { catalog, isPending: catalogPending } = useCatalog()
  const today = useWorkspaceToday() // the workspace's days, as the server counts them (BUG-1043)
  const last30 = useMemo(() => presetRange(30, today), [today])
  const analytics = useAnalytics(last30)
  const navigate = useNavigate()
  const [picking, setPicking] = useState(false)
  const [issuing, setIssuing] = useState(false)
  const canAssets = perms.can(PERM.tryAssets)
  const canLinks = perms.can(PERM.tryLinks)

  const byProduct = useMemo(() => {
    const m = new Map<string, TryAsset[]>()
    for (const a of assets.data?.data ?? []) m.set(a.product_id, [...(m.get(a.product_id) ?? []), a])
    for (const list of m.values()) list.sort((a, b) => a.position - b.position)
    return m
  }, [assets.data])
  const funnelOf = useMemo(() => new Map((analytics.data?.products ?? []).map((p) => [p.product_id, p])), [analytics.data])
  const productIds = useMemo(() => {
    const ids = [...byProduct.keys()]
    // most visited first, then by name
    return ids.sort((a, b) => (funnelOf.get(b)?.views ?? 0) - (funnelOf.get(a)?.views ?? 0) || (catalog.byId.get(a)?.name ?? '').localeCompare(catalog.byId.get(b)?.name ?? ''))
  }, [byProduct, funnelOf, catalog.byId])
  const failed = (assets.data?.data ?? []).filter((a) => a.status === 'failed')
  const checking = (assets.data?.data ?? []).filter((a) => a.status === 'processing').length
  const live = (assets.data?.data ?? []).filter((a) => a.status === 'ready').length
  const flags = meta.data?.flags ?? {}

  return (
    <TryPage
      title="Try-on"
      description="3D, 360° and AR views customers open from a private chat link, then order from the same page."
      actions={
        <>
          <Gate allowed={canLinks} loading={perms.loading}>
            <Button variant="secondary" icon={<Link2 />} disabled={!canLinks} onClick={() => setIssuing(true)}>
              Issue a link
            </Button>
          </Gate>
          <Gate allowed={canAssets} loading={perms.loading}>
            <Button icon={<Plus />} disabled={!canAssets} onClick={() => setPicking(true)}>
              Add try-on to a product
            </Button>
          </Gate>
        </>
      }
    >
      {meta.data && flags['try.viewer_3d'] === false ? (
        <Notice tone="degraded">
          The 3D viewer is switched off for this workspace by the Owletly operations team, so customers see only photos and the order button. Your assets are kept.
        </Notice>
      ) : null}

      {assets.isPending ? (
        <OverviewSkeleton />
      ) : assets.isError ? (
        <ProblemNotice error={assets.error} title="Try-on assets did not load" onRetry={() => assets.refetch()} />
      ) : productIds.length === 0 ? (
        <div className="rounded-lg border border-line bg-surface">
          <EmptyState
            title="No product has try-on yet"
            description="Add a 3D model (.glb), an iPhone AR file (.usdz) or a 360° photo to a product. Customers can then turn it around or place it in their room before they order."
            action={
              canAssets ? (
                <Button icon={<Plus />} onClick={() => setPicking(true)}>
                  Add try-on to a product
                </Button>
              ) : undefined
            }
          />
        </div>
      ) : (
        <>
          <dl className="grid grid-cols-2 gap-px overflow-hidden rounded-lg border border-line bg-line sm:grid-cols-4">
            <Fact label="Products with try-on" value={count(productIds.length)} />
            <Fact label="Assets live" value={count(live)} note={checking ? `${checking} being checked` : undefined} />
            <Fact label="Visits, last 30 days" value={analytics.data ? count(analytics.data.totals.views) : '—'} note={analytics.data ? `${bpPct(analytics.data.totals.ar_rate_bp, 0)} opened AR` : undefined} />
            <Fact label="Orders from try-on" value={analytics.data ? count(analytics.data.totals.conversions) : '—'} note={analytics.data ? `${bpPct(analytics.data.totals.conversion_rate_bp, 1)} of visits` : undefined} />
          </dl>

          {failed.length ? (
            <section aria-labelledby="failed-h" className="overflow-hidden rounded-lg border border-down/25 bg-down/5">
              <h2 id="failed-h" className="flex items-center gap-2 px-4 pt-3 text-sm font-medium text-fg">
                <CircleAlert className="size-4 text-down" aria-hidden="true" />
                {failed.length === 1 ? 'One asset failed its check' : `${failed.length} assets failed their check`}; customers do not see {failed.length === 1 ? 'it' : 'them'}
              </h2>
              <ul className="flex flex-col divide-y divide-down/15 px-4 pb-1">
                {failed.map((a) => (
                  <li key={a.id} className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-0.5 py-2 text-sm">
                    <span className="min-w-0">
                      <span className="font-medium text-fg">{catalog.byId.get(a.product_id)?.name ?? 'Product'}</span>
                      <span className="text-fg-muted">, {a.name || KIND[a.kind].short}: </span>
                      <span className="text-fg-muted">{statusReason(a.status_reason)}</span>
                    </span>
                    <Link to={`/try/products/${encodeURIComponent(a.product_id)}`} className="shrink-0 font-medium text-[var(--area-ink)] underline-offset-4 hover:underline">
                      Fix the address
                    </Link>
                  </li>
                ))}
              </ul>
            </section>
          ) : null}

          <Section id="products-h" title="Products" description="Most visited in the last 30 days first. Select a product to manage its files, links and numbers.">
            <ul className="-mx-4 flex flex-col divide-y divide-line border-t border-line sm:-mx-5">
              {productIds.map((id) => (
                <ProductRow key={id} id={id} name={catalog.byId.get(id)?.name} sku={catalog.byId.get(id)?.sku} product={catalog.byId.get(id)} assets={byProduct.get(id)!} funnel={funnelOf.get(id)} />
              ))}
            </ul>
          </Section>
        </>
      )}

      {picking ? (
        <Dialog open onClose={() => setPicking(false)} title="Add try-on to a product" description="Pick the product the file shows. Products that already have try-on are marked." size="md">
          <ProductPicker
            products={catalog.list}
            loading={catalogPending}
            exclude={new Set(byProduct.keys())}
            onPick={(p) => navigate(`/try/products/${encodeURIComponent(p.id)}?add=1`)}
          />
        </Dialog>
      ) : null}
      {issuing ? <IssueLinkDialog open onClose={() => setIssuing(false)} meta={meta.data} products={catalog.list.filter((p) => byProduct.has(p.id))} productsLoading={catalogPending} /> : null}
    </TryPage>
  )
}

function Notice({ tone, children }: { tone: 'degraded'; children: React.ReactNode }) {
  return (
    <p className={cn('flex gap-2 rounded-lg border px-4 py-3 text-sm text-fg', tone === 'degraded' && 'border-degraded/30 bg-degraded/6')}>
      <TriangleAlert className="mt-0.5 size-4 shrink-0 text-degraded" aria-hidden="true" />
      <span>{children}</span>
    </p>
  )
}

function Fact({ label, value, note }: { label: string; value: string; note?: string }) {
  return (
    <div className="bg-surface px-4 py-3">
      <dt className="text-xs text-fg-subtle">{label}</dt>
      <dd className="mt-0.5 text-xl font-semibold tabular-nums text-fg">{value}</dd>
      {note ? <dd className="text-xs text-fg-muted">{note}</dd> : null}
    </div>
  )
}

function ProductRow({
  id,
  name,
  sku,
  product,
  assets,
  funnel,
}: {
  id: string
  name?: string
  sku?: string
  product?: { name: string; images: string[] }
  assets: TryAsset[]
  funnel?: ProductFunnel
}) {
  const kinds = KIND_ORDER.filter((k) => assets.some((a) => a.kind === k))
  return (
    <li>
      <Link
        to={`/try/products/${encodeURIComponent(id)}`}
        className="group grid grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-x-4 gap-y-2 px-4 py-3 outline-none transition-colors hover:bg-surface-2/60 focus-visible:bg-surface-2 focus-visible:shadow-[inset_2px_0_0_var(--area-ink)] sm:px-5 md:grid-cols-[auto_minmax(0,1.2fr)_minmax(0,1fr)_14rem_auto]"
      >
        <ProductThumb product={product ?? { name: name ?? '?', images: [] }} size={44} className="col-start-1 row-start-1" />
        <span className="col-start-2 row-start-1 min-w-0">
          <span className="block truncate font-medium text-fg">{name ?? 'Product not in the catalogue'}</span>
          <span className="block truncate text-xs text-fg-subtle">{sku ?? id}</span>
        </span>
        <span className="col-span-3 col-start-1 row-start-2 flex flex-wrap gap-1.5 md:col-span-1 md:col-start-3 md:row-start-1">
          {kinds.map((k) => {
            const list = assets.filter((a) => a.kind === k)
            const worst = list.some((a) => a.status === 'failed') ? 'failed' : list.some((a) => a.status === 'processing') ? 'processing' : 'ready'
            return (
              <span key={k} className="inline-flex items-center gap-1.5 rounded-md border border-line bg-surface px-2 py-0.5 text-xs text-fg-muted">
                {KIND[k].short}
                {list.length > 1 ? <span className="tabular-nums text-fg-subtle">×{list.length}</span> : null}
                {worst !== 'ready' ? <AssetStatusBadge status={worst} /> : null}
              </span>
            )
          })}
        </span>
        <span className="col-span-3 col-start-1 row-start-3 text-xs text-fg-muted md:col-span-1 md:col-start-4 md:row-start-1 md:text-right">
          {funnel && funnel.views > 0 ? (
            <>
              <span className="font-medium tabular-nums text-fg">{count(funnel.views)}</span> visits, {bpPct(funnel.ar_rate_bp, 0)} AR, <span className="font-medium tabular-nums text-fg">{count(funnel.conversions)}</span>{' '}
              {funnel.conversions === 1 ? 'order' : 'orders'}
            </>
          ) : (
            <span className="text-fg-subtle">No visits in 30 days</span>
          )}
        </span>
        <ChevronRight className="col-start-3 row-start-1 size-4 text-fg-faint group-hover:text-fg-muted md:col-start-5" aria-hidden="true" />
      </Link>
    </li>
  )
}

function OverviewSkeleton() {
  return (
    <div className="flex flex-col gap-6" aria-busy="true" aria-label="Loading try-on products">
      <Skeleton className="h-20" />
      <div className="flex flex-col gap-2 rounded-lg border border-line bg-surface p-5">
        {Array.from({ length: 4 }, (_, i) => (
          <Skeleton key={i} className="h-12" />
        ))}
      </div>
    </div>
  )
}
