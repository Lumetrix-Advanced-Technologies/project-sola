import { useMemo, useState } from 'react'
import { Link as RouterLink } from 'react-router'
import { CircleAlert, ExternalLink, PauseCircle, PlayCircle, SlidersHorizontal, Store, Upload, Warehouse } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { connect, connectKeys, type Connection, type Link } from '@owletly/sdk/modules/connect'
import type { Product, ProductDetail } from '@owletly/sdk/modules/stock'
import { Badge, Button, Card, CardBody, CardHeader, EmptyState, Skeleton, buttonClass, cn, useToast } from '@owletly/ui'
import { NO_PERMISSION, useConnectAccess } from '../../../connect/lib/access'
import { connectionName, infoOf } from '../../../connect/lib/platforms'
import { problemMessage, ProblemNotice } from '../../../connect/lib/problem'
import { ModeBadge, PlatformTile } from '../../../connect/components/bits'
import { LINK_STATUS, publishBlock, stockLine } from '../../lib/channels'
import { useConnectionsForProduct, useProductLinks } from '../../lib/channelQueries'
import { ChannelDetailsDialog } from './ChannelDetailsDialog'
import { ListingWriter } from './ListingWriter'

/** Platforms that need a category (and its attributes) before they create a product (Daraz). */
const NEEDS_CATEGORY = new Set(['daraz'])

/**
 * The product page's Channels tab: where this product is listed (per connection: link status, external id, stock
 * rule, paused, the channel's findings), publish it to more channels, and the AI listing writer.
 */
export function ProductChannels({ product }: { product: ProductDetail }) {
  const access = useConnectAccess()
  const conns = useConnectionsForProduct()
  const templateId = product.parent_id ?? product.id
  const ids = useMemo(() => new Set([product.id, ...product.variants.map((v) => v.id)]), [product])
  const variants = useMemo(() => new Map<string, Product>([[product.id, product], ...product.variants.map((v) => [v.id, v] as const)]), [product])
  const all = conns.data?.data ?? []
  const catalog = all.filter((c) => c.capabilities.includes('catalog.read') || c.capabilities.includes('catalog.write'))
  const links = useProductLinks(catalog, ids)
  const [details, setDetails] = useState<Connection | null>(null)

  if (conns.isError) return <ProblemNotice error={conns.error} title="Your channels could not be loaded" onRetry={() => void conns.refetch()} />
  if (conns.isPending)
    return (
      <div className="flex flex-col gap-3" aria-busy="true" aria-label="Loading channels">
        <Skeleton className="h-28" />
        <Skeleton className="h-64" />
      </div>
    )
  if (catalog.length === 0)
    return (
      <EmptyState
        title="No sales channels connected yet"
        description="Connect your Shopify or WooCommerce shop, Daraz, Amazon, Google or the Meta catalog, and Owletly lists this product there and keeps its stock right."
        action={
          <RouterLink to="/apps" className={buttonClass({ variant: 'primary' })}>
            <Store aria-hidden="true" />
            Open Apps & channels
          </RouterLink>
        }
      />
    )

  const listed = catalog.filter((c) => (links.byConnection.get(c.id)?.links.length ?? 0) > 0)
  return (
    <div className="flex flex-col gap-6">
      <Card>
        <CardHeader
          title="Where it is listed"
          description={`${listed.length} of ${catalog.length} ${catalog.length === 1 ? 'channel' : 'channels'}. Owletly pushes one stock pool to every listing: available stock minus the buffer, never below 0.`}
          actions={
            <RouterLink to="/apps" className="inline-flex items-center gap-1 text-xs text-fg-muted underline decoration-line-strong underline-offset-4 hover:text-fg">
              Apps & channels
              <ExternalLink className="size-3" aria-hidden="true" />
            </RouterLink>
          }
        />
        <CardBody className="pt-0">
          <ul className="flex flex-col divide-y divide-line">
            {catalog.map((c) => {
              const entry = links.byConnection.get(c.id)
              return (
                <ChannelRow
                  key={c.id}
                  connection={c}
                  links={entry?.links ?? []}
                  pending={entry?.pending ?? true}
                  error={entry?.error}
                  templateId={templateId}
                  variants={variants}
                  canManage={access.canManage}
                  onDetails={() => setDetails(c)}
                />
              )
            })}
          </ul>
        </CardBody>
      </Card>

      <ListingWriter productIds={[templateId]} connections={all} canManage={access.canManage} onDetails={setDetails} />

      {details ? <ChannelDetailsDialog connection={details} productId={templateId} onClose={() => setDetails(null)} /> : null}
    </div>
  )
}

function variantLabel(p: Product | undefined): string {
  if (!p) return 'A product'
  const attrs = Object.values(p.attributes ?? {}).filter(Boolean)
  return attrs.length ? attrs.join(' / ') : p.sku
}

function ChannelRow({
  connection: c,
  links,
  pending,
  error,
  templateId,
  variants,
  canManage,
  onDetails,
}: {
  connection: Connection
  links: Link[]
  pending: boolean
  error: unknown
  templateId: string
  variants: Map<string, Product>
  canManage: boolean
  onDetails: () => void
}) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const name = infoOf(c.platform).short
  const block = publishBlock(c)
  const publish = useOwletlyMutation((cl) => connect.publish(cl, c.id, [templateId]), {
    onSuccess: (r) => {
      if (r.published > 0) toast({ tone: 'ok', title: `Published to ${name}`, description: `The listing is linked and shows Owletly’s stock. ${name} may take a few minutes to review it.` })
      else toast({ tone: 'down', title: `${name} did not take it`, description: 'The “Products published” run under the channel’s Sync runs says why.' })
      void qc.invalidateQueries({ queryKey: connectKeys.links(c.id) })
    },
  })
  const pause = useOwletlyMutation((cl, l: Link) => connect.updateLink(cl, l.id, { paused: !l.paused }), {
    onSuccess: (l) => {
      toast(l.paused ? { tone: 'neutral', title: `Paused on ${name}`, description: `${name} shows 0 until you resume it.` } : { tone: 'ok', title: `Resumed on ${name}`, description: 'Owletly pushes its stock again.' })
      void qc.invalidateQueries({ queryKey: connectKeys.links(c.id) })
    },
    onError: (e) => toast({ tone: 'down', title: 'Not changed', description: problemMessage(e) }),
  })
  const detailUrl = `/apps/connections/${encodeURIComponent(c.id)}?tab=listings`
  return (
    <li className="flex flex-col gap-3 py-4 first:pt-1 last:pb-1">
      <div className="flex flex-wrap items-center gap-3">
        <PlatformTile platform={c.platform} size={32} />
        <div className="min-w-0 flex-1 basis-48">
          <p className="flex flex-wrap items-center gap-2 text-sm font-medium text-fg">
            <RouterLink to={detailUrl} className="min-w-0 break-words underline-offset-4 outline-none hover:underline focus-visible:underline">
              {connectionName(c)}
            </RouterLink>
            {c.mode === 'simulator' ? <ModeBadge mode="simulator" /> : null}
            {c.status !== 'active' ? <Badge tone={c.status === 'error' ? 'down' : 'neutral'}>{c.status === 'paused' ? 'Paused' : c.status === 'error' ? 'Needs attention' : c.status}</Badge> : null}
          </p>
          <p className="text-xs text-fg-subtle">{pending ? 'Checking listings…' : links.length ? `${links.length} ${links.length === 1 ? 'listing' : 'listings'} of this product` : 'Not listed here'}</p>
        </div>
        {!pending && links.length === 0 ? (
          <div className="flex flex-wrap items-center gap-2">
            {NEEDS_CATEGORY.has(c.platform) && canManage ? (
              <Button size="sm" variant="ghost" icon={<SlidersHorizontal />} onClick={onDetails}>
                Category
              </Button>
            ) : null}
            <Button
              size="sm"
              variant="secondary"
              icon={<Upload />}
              loading={publish.isPending}
              disabled={!canManage || Boolean(block)}
              title={!canManage ? NO_PERMISSION : (block ?? undefined)}
              onClick={() => publish.mutate()}
            >
              Publish to {name}
            </Button>
          </div>
        ) : null}
      </div>
      {!pending && links.length === 0 && block && canManage ? <p className="text-xs text-fg-subtle sm:pl-11">{block}</p> : null}
      {!pending && links.length === 0 && !block && NEEDS_CATEGORY.has(c.platform) ? (
        <p className="text-xs text-fg-subtle sm:pl-11">Daraz creates a product only with its category: add it under Category first.</p>
      ) : null}
      {publish.error ? <ProblemNotice error={publish.error} title={`${name} did not take it`} className="sm:ml-11" /> : null}
      {error ? <ProblemNotice error={error} title="Listings could not be loaded" className="sm:ml-11" /> : null}
      {links.length ? (
        <ul className="flex flex-col gap-2 sm:pl-11">
          {links.map((l) => {
            const st = LINK_STATUS[l.status]
            return (
              <li key={l.id} className="rounded-lg border border-line px-3 py-2.5">
                <div className="flex flex-wrap items-start gap-x-3 gap-y-1.5">
                  <div className="min-w-0 flex-1 basis-56">
                    <p className="flex flex-wrap items-center gap-1.5 text-sm text-fg">
                      <span className="font-medium">{variantLabel(variants.get(l.product_id ?? ''))}</span>
                      <Badge tone={st.tone}>{st.label}</Badge>
                      {l.paused ? (
                        <Badge tone={l.paused_reason === 'oversell' || l.paused_reason === 'push_failed' ? 'down' : 'neutral'} icon={<PauseCircle />}>
                          {l.paused_reason === 'oversell' ? 'Paused: oversold' : l.paused_reason === 'push_failed' ? 'Paused: push refused' : 'Paused'}
                        </Badge>
                      ) : null}
                      {l.channel_held ? <Badge icon={<Warehouse />}>Channel holds stock</Badge> : null}
                    </p>
                    <p className="mt-0.5 truncate font-mono text-xs text-fg-subtle" title={`Listing ${l.external_listing_id}, variant ${l.external_variant_id}`}>
                      {name} id {l.external_variant_id || l.external_listing_id}
                      {l.external_sku ? ` · SKU ${l.external_sku}` : ''}
                    </p>
                    <p className="mt-0.5 text-xs text-fg-muted">{stockLine(l, c.settings.default_buffer)}</p>
                    {l.last_push_error ? <p className="mt-0.5 text-xs text-down">Last stock push failed: {l.last_push_error}</p> : null}
                  </div>
                  {l.status === 'linked' && canManage ? (
                    <Button
                      size="sm"
                      variant="ghost"
                      icon={l.paused ? <PlayCircle /> : <PauseCircle />}
                      disabled={pause.isPending}
                      aria-label={`${l.paused ? 'Resume' : 'Pause'} ${variantLabel(variants.get(l.product_id ?? ''))} on ${name}`}
                      onClick={() => pause.mutate(l)}
                    >
                      {l.paused ? 'Resume' : 'Pause'}
                    </Button>
                  ) : l.status === 'proposed' ? (
                    <RouterLink to={detailUrl} className={buttonClass({ variant: 'secondary', size: 'sm' })}>
                      Review match
                    </RouterLink>
                  ) : null}
                </div>
                {l.issues.length ? (
                  <ul className="mt-2 flex flex-col gap-1 border-t border-line pt-2">
                    {l.issues.map((i, n) => (
                      <li key={`${i.code}-${n}`} className="flex gap-1.5 text-xs">
                        <CircleAlert className={cn('mt-0.5 size-3.5 shrink-0', i.severity === 'disapproved' ? 'text-down' : 'text-degraded')} aria-hidden="true" />
                        <span className="text-fg-muted">
                          <span className={cn('font-medium', i.severity === 'disapproved' ? 'text-down' : 'text-degraded')}>
                            {i.severity === 'disapproved' ? 'Disapproved' : i.severity === 'demoted' ? 'Shown less' : 'Warning'}:
                          </span>{' '}
                          {i.message}
                          {i.resolution ? ` ${i.resolution}` : ''}
                        </span>
                      </li>
                    ))}
                  </ul>
                ) : null}
              </li>
            )
          })}
        </ul>
      ) : null}
    </li>
  )
}
