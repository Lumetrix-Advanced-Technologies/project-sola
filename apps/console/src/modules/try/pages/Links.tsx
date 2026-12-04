import { useMemo, useState } from 'react'
import { useSearchParams } from 'react-router'
import { Link2 } from 'lucide-react'
import type { LinkState, ShareLink } from '@owletly/sdk/modules/try'
import { Button, EmptyState, Select, Skeleton } from '@owletly/ui'
import { TryPage } from '../components/TryPage'
import { Gate } from '../components/bits'
import { IssueLinkDialog, LinksTable, RevokeLinkDialog } from '../components/Links'
import { PERM, usePermissions } from '../../pulse/lib/permissions'
import { ProblemNotice } from '../../pulse/lib/problem'
import { useAssets, useCatalog, useShareLinks, useTryMeta } from '../lib/queries'

const STATES: { value: '' | LinkState; label: string }[] = [
  { value: '', label: 'Every state' },
  { value: 'active', label: 'Active' },
  { value: 'expired', label: 'Expired' },
  { value: 'revoked', label: 'Stopped' },
]

export function Component() {
  const [params, setParams] = useSearchParams()
  const perms = usePermissions()
  const meta = useTryMeta()
  const { catalog, isPending: catalogPending } = useCatalog()
  const assets = useAssets()
  const state = (STATES.some((s) => s.value === params.get('state')) ? params.get('state') : '') as '' | LinkState
  const productId = params.get('product') ?? ''
  const q = useShareLinks({ ...(state ? { state } : {}), ...(productId ? { product_id: productId } : {}) })
  const links = useMemo(() => q.data?.pages.flatMap((p) => p.data) ?? [], [q.data])
  const [issuing, setIssuing] = useState(false)
  const [revoking, setRevoking] = useState<ShareLink | null>(null)
  const canLinks = perms.can(PERM.tryLinks)

  const tryProducts = useMemo(() => {
    const ids = new Set((assets.data?.data ?? []).map((a) => a.product_id))
    return catalog.list.filter((p) => ids.has(p.id))
  }, [assets.data, catalog.list])
  const productName = (id: string) => catalog.byId.get(id)?.name ?? 'Product'

  const set = (key: string, value: string) =>
    setParams(
      (prev) => {
        const p = new URLSearchParams(prev)
        if (value) p.set(key, value)
        else p.delete(key)
        return p
      },
      { replace: true },
    )

  return (
    <TryPage
      title="Share links"
      description="Private try-on links sent to customers. Each one shows the product, today’s price and an order button until it expires."
      actions={
        <Gate allowed={canLinks} loading={perms.loading}>
          <Button icon={<Link2 />} disabled={!canLinks} onClick={() => setIssuing(true)}>
            Issue a link
          </Button>
        </Gate>
      }
      filters={
        <>
          <label className="sr-only" htmlFor="links-state">
            State
          </label>
          <Select id="links-state" size="sm" value={state} onChange={(e) => set('state', e.target.value)} options={STATES.map((s) => ({ value: s.value, label: s.label }))} className="w-40" />
          <label className="sr-only" htmlFor="links-product">
            Product
          </label>
          <Select
            id="links-product"
            size="sm"
            value={productId}
            onChange={(e) => set('product', e.target.value)}
            options={[{ value: '', label: 'Every product' }, ...tryProducts.map((p) => ({ value: p.id, label: p.name }))]}
            className="w-56"
          />
        </>
      }
    >
      {!canLinks && !perms.loading ? (
        <p className="text-sm text-fg-muted">Your role can see the links but not their addresses. A marketer, an admin or the owner can copy, send and stop them.</p>
      ) : null}
      {q.isPending ? (
        <div className="flex flex-col gap-2 rounded-lg border border-line bg-surface p-4" aria-busy="true" aria-label="Loading share links">
          {Array.from({ length: 6 }, (_, i) => (
            <Skeleton key={i} className="h-11" />
          ))}
        </div>
      ) : q.isError && !q.isFetchNextPageError ? (
        <ProblemNotice error={q.error} title="Share links did not load" onRetry={() => q.refetch()} />
      ) : links.length === 0 ? (
        <div className="rounded-lg border border-line bg-surface">
          <EmptyState
            title={state || productId ? 'No link matches these filters' : 'No link has been sent yet'}
            description={state || productId ? 'Clear a filter to see every link.' : 'Issue a link for a product with try-on files and paste it in the customer’s chat.'}
            action={
              canLinks && !state && !productId ? (
                <Button icon={<Link2 />} onClick={() => setIssuing(true)}>
                  Issue a link
                </Button>
              ) : undefined
            }
          />
        </div>
      ) : (
        <div className="flex flex-col gap-3">
          <div className="overflow-hidden rounded-lg border border-line bg-surface">
            <LinksTable links={links} productName={productName} canManage={canLinks} permsLoading={perms.loading} onRevoke={setRevoking} />
          </div>
          {q.hasNextPage ? (
            <div className="flex justify-center">
              <Button variant="secondary" loading={q.isFetchingNextPage} onClick={() => q.fetchNextPage()}>
                Show more links
              </Button>
            </div>
          ) : null}
          {q.isFetchNextPageError ? <ProblemNotice error={q.error} compact onRetry={() => q.fetchNextPage()} /> : null}
        </div>
      )}
      {issuing ? <IssueLinkDialog open onClose={() => setIssuing(false)} meta={meta.data} products={tryProducts} productsLoading={catalogPending || assets.isPending} /> : null}
      <RevokeLinkDialog link={revoking} onClose={() => setRevoking(null)} key={revoking?.id ?? 'none'} />
    </TryPage>
  )
}
