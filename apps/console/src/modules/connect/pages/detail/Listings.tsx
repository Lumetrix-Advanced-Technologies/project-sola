import { useMemo, useState, type ReactNode } from 'react'
import { Check, CircleAlert, Link2, PackageOpen, PauseCircle, Search, Sparkles, Upload, Warehouse, X } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { can, connect, connectKeys, type Link, type LinkPatch, type LinkStatus } from '@owletly/sdk/modules/connect'
import type { Product } from '@owletly/sdk/modules/stock'
import { Badge, Button, DataTable, DateTime, Drawer, Field, IconButton, Input, Switch, cn, useToast, type Column } from '@owletly/ui'
import { NO_PERMISSION } from '../../lib/access'
import { infoOf } from '../../lib/platforms'
import { fieldError, problemMessage, ProblemNotice } from '../../lib/problem'
import { productLabel, useCatalog, useLinks } from '../../lib/queries'
import { ProductPicker } from '../../components/ProductPicker'
import { PublishDialog } from '../../components/PublishDialog'
import { Notice } from '../../components/bits'
import { AiListingDrawer } from '../../components/AiListingDrawer'
import { draftSummary, draftsByProduct, writable, type DraftSummary } from '../../../stock/lib/channels'
import { useConnectionDrafts } from '../../../stock/lib/channelQueries'
import type { DetailProps } from './types'

type Filter = 'all' | LinkStatus | 'attention'

const STATUS_LABEL: Record<LinkStatus, string> = { linked: 'Linked', proposed: 'Needs your OK', unmatched: 'Not linked', ignored: 'Ignored' }
const METHOD_LABEL: Record<string, string> = { sku: 'Matched by SKU', barcode: 'Matched by barcode', title: 'Suggested by title', manual: 'Linked by you', published: 'Published from Owletly', created: 'Created in Owletly' }

/** Listings that need the owner: a suggestion to confirm, a paused or failing listing, or channel findings. */
export function needsAttention(l: Link): boolean {
  return l.status === 'proposed' || (l.status === 'linked' && (l.paused || l.push_failures > 0 || Boolean(l.last_push_error) || l.issues.some((i) => i.severity === 'disapproved')))
}

/** "available − buffer, capped by max" in words for one listing. */
export function stockRule(l: Pick<Link, 'buffer_qty' | 'max_qty' | 'paused' | 'channel_held'>, defaultBuffer: number): string {
  if (l.channel_held) return 'Stock held by the channel; Owletly never pushes it'
  if (l.paused) return 'Paused: shows 0'
  const buf = Number(l.buffer_qty ?? defaultBuffer) || 0
  const base = buf > 0 ? `Available minus ${buf} held back` : 'All available stock'
  return l.max_qty ? `${base}, at most ${l.max_qty}` : base
}

export default function ListingsTab({ connection: c, platform, canManage }: DetailProps) {
  const links = useLinks(c.id)
  const catalog = useCatalog()
  const qc = useQueryClient()
  const { toast } = useToast()
  const [filter, setFilter] = useState<Filter>('all')
  const [q, setQ] = useState('')
  const [open, setOpen] = useState<Link | null>(null)
  const [publishing, setPublishing] = useState(false)
  // "Write with AI": the listing's product (a variant or a standalone product; the drawer finds its template)
  const [writing, setWriting] = useState<string | null>(null)
  const name = infoOf(c.platform).short
  const canWrite = writable(c)
  const drafts = useConnectionDrafts(c.id, canWrite)
  const aiOn = canWrite && drafts.data?.enabled !== false
  const draftState = useMemo(() => {
    const m = new Map<string, DraftSummary>()
    for (const [pid, ds] of draftsByProduct(drafts.data?.data ?? [])) {
      const sum = draftSummary(ds)
      if (sum) m.set(pid, sum)
    }
    return m
  }, [drafts.data])
  /** The product a listing's copy is written for: the template of a variant, else the product itself. */
  const templateOf = (l: Link) => (l.product_id ? (catalog.byId.get(l.product_id)?.parent_id ?? l.product_id) : null)
  const aiBadge = (l: Link) => {
    const t = l.status === 'linked' ? templateOf(l) : null
    const sum = t ? draftState.get(t) : undefined
    return sum ? (
      <Badge tone={sum.tone} icon={<Sparkles />}>
        {sum.label}
      </Badge>
    ) : null
  }
  const all = useMemo(() => links.data?.data ?? [], [links.data])
  const counts = useMemo(() => {
    const m: Record<Filter, number> = { all: all.length, linked: 0, proposed: 0, unmatched: 0, ignored: 0, attention: 0 }
    for (const l of all) {
      m[l.status]++
      if (needsAttention(l)) m.attention++
    }
    return m
  }, [all])
  const rows = useMemo(() => {
    const needle = q.trim().toLowerCase()
    return all.filter(
      (l) =>
        (filter === 'all' || (filter === 'attention' ? needsAttention(l) : l.status === filter)) &&
        (!needle || [l.external_title, l.external_sku, l.external_variant_id, l.product_id && catalog.byId.get(l.product_id)?.sku].some((v) => v?.toLowerCase().includes(needle))),
    )
  }, [all, filter, q, catalog.byId])

  const onChanged = (l: Link) => {
    qc.setQueryData(connectKeys.links(c.id, undefined), (old: { data: Link[] } | undefined) => (old ? { data: old.data.map((x) => (x.id === l.id ? l : x)) } : old))
    void qc.invalidateQueries({ queryKey: connectKeys.all })
    setOpen((o) => (o && o.id === l.id ? l : o))
  }
  const confirm = useOwletlyMutation((cl, l: Link) => connect.confirmLink(cl, l.id), {
    onSuccess: (l) => {
      onChanged(l)
      toast({ tone: 'ok', title: 'Linked', description: `${l.external_title} now follows Owletly’s stock.` })
    },
    onError: (e) => toast({ tone: 'down', title: 'Not linked', description: problemMessage(e) }),
  })
  const reject = useOwletlyMutation((cl, l: Link) => connect.rejectLink(cl, l.id), {
    onSuccess: (l) => {
      onChanged(l)
      toast({ tone: 'neutral', title: 'Suggestion rejected', description: 'Link the listing to the right product whenever you are ready.' })
    },
    onError: (e) => toast({ tone: 'down', title: 'That did not work', description: problemMessage(e) }),
  })

  const canPublish = can(c, 'catalog.write')
  const publishBlocked = !canManage ? NO_PERMISSION : c.settings.catalog_source === 'channel' ? `${name} leads the catalog (Settings). Switch it to Owletly to publish from here.` : !c.settings.sync.catalog ? 'Catalog sync is off (Settings).' : c.status !== 'active' ? 'Resume the channel first.' : null

  const columns: Column<Link>[] = [
    {
      id: 'listing',
      header: `On ${name}`,
      cell: (l) => (
        // bounded so long channel titles truncate instead of pushing the row actions out of view
        <div className="min-w-0 max-w-[12rem] xl:max-w-[18rem] 2xl:max-w-[26rem]">
          <p className="truncate font-medium text-fg" title={l.external_title}>
            {l.external_title}
          </p>
          <p className="truncate font-mono text-xs text-fg-subtle">{l.external_sku || l.external_variant_id}</p>
          {l.channel_status && l.channel_status !== 'active' ? <p className="text-xs text-fg-subtle">{l.channel_status} on {name}</p> : null}
          {aiOn && aiBadge(l) ? <div className="mt-1 flex">{aiBadge(l)}</div> : null}
          <div className="mt-1 flex flex-col gap-1 md:hidden">
            <p className="truncate text-xs text-fg-muted">
              {l.status === 'linked' || l.status === 'proposed' ? `→ ${l.product_id ? (catalog.byId.get(l.product_id)?.name ?? 'a product') : '—'}` : STATUS_LABEL[l.status]}
              {l.status === 'linked' ? ` · ${l.channel_held ? 'channel’s count' : l.last_pushed_qty !== undefined ? `${l.last_pushed_qty} shown` : 'not pushed yet'}` : ''}
            </p>
            {l.status === 'proposed' ? <Badge tone="info">Needs your OK</Badge> : l.status === 'linked' ? <ListingBadges l={l} /> : null}
          </div>
        </div>
      ),
    },
    {
      id: 'product',
      header: 'Owletly product',
      hideOnMobile: true,
      cell: (l) => {
        const p = l.product_id ? catalog.byId.get(l.product_id) : undefined
        if (l.status === 'unmatched' || l.status === 'ignored') return <span className="text-fg-subtle">{STATUS_LABEL[l.status]}</span>
        return (
          <div className="min-w-0 max-w-[10rem] xl:max-w-[12rem] 2xl:max-w-[18rem]">
            <p className={cn('truncate', l.status === 'proposed' ? 'text-fg-muted italic' : 'text-fg')} title={p?.name}>
              {p ? p.name : l.product_id ? 'A product' : '—'}
            </p>
            <p className="truncate text-xs text-fg-subtle">{l.status === 'proposed' ? 'Suggested by title: confirm it' : METHOD_LABEL[l.match_method ?? ''] ?? ''}</p>
          </div>
        )
      },
    },
    {
      id: 'stock',
      header: `Stock on ${name}`,
      hideOnMobile: true,
      cell: (l) =>
        l.status === 'proposed' ? (
          <Badge tone="info">Needs your OK</Badge>
        ) : l.status !== 'linked' ? (
          <span className="text-fg-subtle">—</span>
        ) : (
          <div className="flex min-w-0 flex-col gap-1 text-sm">
            <p className="tabular-nums text-fg">{l.channel_held ? 'Channel’s own count' : l.last_pushed_qty !== undefined ? `${l.last_pushed_qty} shown` : 'Not pushed yet'}</p>
            <p className="truncate text-xs text-fg-subtle">{stockRule(l, c.settings.default_buffer)}</p>
            <ListingBadges l={l} />
          </div>
        ),
    },
    {
      id: 'act',
      header: <span className="sr-only">Actions</span>,
      align: 'right',
      cell: (l) =>
        l.status === 'proposed' ? (
          <div className="flex justify-end gap-1">
            <Button size="sm" variant="primary" icon={<Check />} disabled={!canManage || confirm.isPending} title={!canManage ? NO_PERMISSION : undefined} onClick={(e) => {
                e.stopPropagation()
                confirm.mutate(l)
              }} aria-label={`Confirm ${l.external_title}`}>
              Confirm
            </Button>
            <IconButton
              size="sm"
              variant="ghost"
              disabled={!canManage || reject.isPending}
              title={!canManage ? NO_PERMISSION : 'Reject the suggestion'}
              onClick={(e) => {
                e.stopPropagation()
                reject.mutate(l)
              }}
              aria-label={`Reject the suggestion for ${l.external_title}`}
            >
              <X />
            </IconButton>
          </div>
        ) : l.status === 'unmatched' ? (
          <Button size="sm" variant="secondary" icon={<Link2 />} disabled={!canManage} title={!canManage ? NO_PERMISSION : undefined} onClick={(e) => {
              e.stopPropagation()
              setOpen(l)
            }} aria-label={`Link ${l.external_title}`}>
            Link
          </Button>
        ) : l.status === 'linked' && aiOn && l.product_id && (canManage || aiBadge(l)) ? (
          <Button
            size="sm"
            variant="ghost"
            icon={<Sparkles />}
            onClick={(e) => {
              e.stopPropagation()
              setWriting(l.product_id ?? null)
            }}
            aria-label={canManage ? `Write listing copy with AI for ${l.external_title}` : `See the AI listing copy for ${l.external_title}`}
            title={`Titles, bullet points and descriptions for ${name}, from your product’s facts`}
          >
            <span className="hidden sm:inline">{canManage ? 'Write with AI' : 'See AI copy'}</span>
          </Button>
        ) : null,
    },
  ]

  const FILTERS: { id: Filter; label: string }[] = [
    { id: 'all', label: 'All' },
    { id: 'attention', label: 'Needs attention' },
    { id: 'linked', label: 'Linked' },
    { id: 'proposed', label: 'Suggestions' },
    { id: 'unmatched', label: 'Not linked' },
    { id: 'ignored', label: 'Ignored' },
  ]

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <p className="max-w-prose text-sm text-fg-muted">
          Each {name} listing linked to one of your products shows Owletly’s stock. Owletly matches by SKU, then barcode, and suggests title matches for you to confirm.
        </p>
        {canPublish ? (
          <Button variant="primary" icon={<Upload />} disabled={Boolean(publishBlocked)} title={publishBlocked ?? undefined} onClick={() => setPublishing(true)}>
            Publish products
          </Button>
        ) : null}
      </div>

      {counts.proposed > 0 && filter !== 'proposed' ? (
        <Notice
          icon={<Link2 />}
          title={`${counts.proposed} ${counts.proposed === 1 ? 'suggestion needs' : 'suggestions need'} your OK`}
          action={
            <Button size="sm" variant="secondary" onClick={() => setFilter('proposed')}>
              Review
            </Button>
          }
        >
          Owletly found listings whose titles look like your products. Stock is pushed only after you confirm.
        </Notice>
      ) : null}

      <div className="flex flex-wrap items-center gap-2">
        <div role="group" aria-label="Show listings" className="flex flex-wrap gap-1">
          {FILTERS.map((f) => (
            <button
              key={f.id}
              type="button"
              aria-pressed={filter === f.id}
              onClick={() => setFilter(f.id)}
              className={cn(
                'owl-press inline-flex h-8 items-center gap-1.5 rounded-full border px-3 text-sm outline-none focus-visible:ring-2 focus-visible:ring-focus',
                filter === f.id ? 'border-accent bg-accent-soft font-medium text-fg' : 'border-line text-fg-muted hover:border-line-strong hover:text-fg',
              )}
            >
              {f.label}
              <span className="tabular-nums text-xs text-fg-subtle">{counts[f.id]}</span>
            </button>
          ))}
        </div>
        <div className="ml-auto w-full sm:w-64">
          <Input value={q} onChange={(e) => setQ(e.target.value)} leading={<Search />} placeholder="Search listings" aria-label="Search listings" />
        </div>
      </div>

      {links.isError ? (
        <ProblemNotice error={links.error} title="Listings could not be loaded" onRetry={() => void links.refetch()} />
      ) : (
        <DataTable
          columns={columns}
          rows={rows}
          getRowId={(l) => l.id}
          loading={links.isPending}
          onRowClick={setOpen}
          selectedId={open?.id}
          caption={`Listings on ${name}`}
          empty={
            <div className="flex flex-col items-center gap-2 py-10 text-center text-sm text-fg-muted">
              <PackageOpen className="size-6 text-fg-subtle" aria-hidden="true" />
              {all.length === 0 ? `No ${name} listings yet. Owletly reads them on the first catalog sync; or publish your products.` : 'Nothing matches this filter.'}
            </div>
          }
        />
      )}
      <LinkDrawer
        link={open}
        connectionId={c.id}
        defaultBuffer={c.settings.default_buffer}
        platformName={name}
        canManage={canManage}
        catalog={catalog.byId}
        channelFulfils={Boolean(platform?.channel_fulfils)}
        onClose={() => setOpen(null)}
        onChanged={onChanged}
        copy={open && aiOn && open.status === 'linked' ? aiBadge(open) : null}
        onWrite={
          aiOn
            ? (l) => {
                setOpen(null)
                setWriting(l.product_id ?? null)
              }
            : undefined
        }
      />
      <AiListingDrawer connection={c} productId={writing} canManage={canManage} onClose={() => setWriting(null)} />
      {publishing ? <PublishDialog connection={c} onClose={() => setPublishing(false)} /> : null}
    </div>
  )
}

/** One listing: link it, set its buffer and cap, pause it, mark it channel-held, see the channel's findings. */
function LinkDrawer({
  link: l,
  connectionId,
  defaultBuffer,
  platformName,
  canManage,
  catalog,
  channelFulfils,
  onClose,
  onChanged,
  copy,
  onWrite,
}: {
  link: Link | null
  channelFulfils: boolean
  connectionId: string
  defaultBuffer: number
  platformName: string
  canManage: boolean
  catalog: Map<string, Product>
  onClose: () => void
  onChanged: (l: Link) => void
  /** Where the product's AI listing copy stands on this channel (a badge), if any. */
  copy?: ReactNode
  /** "Write with AI" for the listing's product (absent: the writer does not serve this channel). */
  onWrite?: (l: Link) => void
}) {
  return (
    <Drawer open={Boolean(l)} onClose={onClose} title={l?.external_title ?? ''} description={l ? `${platformName} listing ${l.external_sku || l.external_variant_id}` : undefined} width={520}>
      {l ? (
        <LinkEditor
          key={l.id + l.updated_at}
          link={l}
          connectionId={connectionId}
          defaultBuffer={defaultBuffer}
          platformName={platformName}
          canManage={canManage}
          catalog={catalog}
          channelFulfils={channelFulfils}
          onChanged={onChanged}
          copy={copy}
          onWrite={onWrite}
        />
      ) : null}
    </Drawer>
  )
}

function LinkEditor({
  link: l,
  defaultBuffer,
  platformName,
  canManage,
  catalog,
  channelFulfils,
  onChanged,
  copy,
  onWrite,
}: {
  link: Link
  channelFulfils: boolean
  connectionId: string
  defaultBuffer: number
  platformName: string
  canManage: boolean
  catalog: Map<string, Product>
  onChanged: (l: Link) => void
  copy?: ReactNode
  onWrite?: (l: Link) => void
}) {
  const { toast } = useToast()
  const [buffer, setBuffer] = useState(l.buffer_qty ?? '')
  const [max, setMax] = useState(l.max_qty ?? '')
  const [product, setProduct] = useState<Product | undefined>(l.product_id ? catalog.get(l.product_id) : undefined)
  const [relinking, setRelinking] = useState(l.status === 'unmatched' || l.status === 'ignored')
  const patch = useOwletlyMutation((cl, p: LinkPatch) => connect.updateLink(cl, l.id, p), {
    onSuccess: (nl) => {
      onChanged(nl)
      toast({ tone: 'ok', title: 'Listing updated' })
    },
  })
  const qtyErr = (v: string) => (v.trim() && !/^\d+$/.test(v.trim()) ? 'A whole number, 0 or more.' : null)
  const current = l.product_id ? catalog.get(l.product_id) : undefined
  const ro = !canManage
  const busy = patch.isPending

  function saveQty() {
    if (qtyErr(buffer) || qtyErr(max)) return
    const p: LinkPatch = {}
    if (buffer.trim() !== (l.buffer_qty ?? '')) Object.assign(p, buffer.trim() ? { buffer_qty: buffer.trim() } : { clear_buffer: true })
    if (max.trim() !== (l.max_qty ?? '')) Object.assign(p, max.trim() ? { max_qty: max.trim() } : { clear_max: true })
    if (Object.keys(p).length) patch.mutate(p)
  }

  return (
    <div className="flex flex-col gap-5 px-5 py-4">
      {patch.isError ? <ProblemNotice error={patch.error} compact /> : null}

      <section className="flex flex-col gap-2">
        <h3 className="text-sm font-semibold text-fg">Owletly product</h3>
        {current && !relinking ? (
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-line px-3 py-2">
            <div className="min-w-0">
              <p className="truncate text-sm text-fg">{productLabel(current)}</p>
              <p className="text-xs text-fg-subtle">{l.status === 'proposed' ? 'Suggested by title' : METHOD_LABEL[l.match_method ?? ''] ?? 'Linked'}</p>
            </div>
            <Button size="sm" variant="ghost" disabled={ro} onClick={() => setRelinking(true)}>
              Change
            </Button>
          </div>
        ) : (
          <>
            <ProductPicker mode="link" label={`Which of your products is this ${platformName} listing?`} initialQuery={l.external_title.replace(/\s*\([^)]*\)\s*$/, '')} value={product?.id} onChange={setProduct} />
            <div className="flex gap-2">
              <Button
                size="sm"
                variant="primary"
                icon={<Link2 />}
                disabled={ro || !product || product.id === l.product_id}
                loading={busy}
                onClick={() => product && patch.mutate({ product_id: product.id })}
              >
                Link to this product
              </Button>
              {current ? (
                <Button size="sm" variant="ghost" onClick={() => setRelinking(false)}>
                  Cancel
                </Button>
              ) : null}
            </div>
          </>
        )}
        {l.status === 'proposed' ? <p className="text-xs text-fg-subtle">Confirm the suggestion from the table, or pick another product here.</p> : null}
      </section>

      {l.status === 'linked' ? (
        <section className="flex flex-col gap-3">
          <h3 className="text-sm font-semibold text-fg">Stock on {platformName}</h3>
          <p className="text-sm text-fg-muted">
            {stockRule(l, defaultBuffer)}. Last pushed: {l.last_pushed_qty ?? 'nothing yet'}
            {l.last_pushed_at ? (
              <>
                {' '}(<DateTime value={l.last_pushed_at} format="relative" />)
              </>
            ) : null}
            .
          </p>
          <div className="grid grid-cols-2 gap-3">
            <Field label="Hold back (buffer)" help={`Empty = the channel’s ${defaultBuffer}`} error={qtyErr(buffer) ?? fieldError(patch.error, 'buffer_qty')}>
              <Input value={buffer} onChange={(e) => setBuffer(e.target.value)} inputMode="numeric" disabled={ro} />
            </Field>
            <Field label="Show at most" help="Empty = no cap" error={qtyErr(max) ?? fieldError(patch.error, 'max_qty')}>
              <Input value={max} onChange={(e) => setMax(e.target.value)} inputMode="numeric" disabled={ro} />
            </Field>
          </div>
          <div>
            <Button size="sm" disabled={ro || busy || (buffer.trim() === (l.buffer_qty ?? '') && max.trim() === (l.max_qty ?? ''))} onClick={saveQty}>
              Save stock rule
            </Button>
          </div>
          <ToggleRow
            label="Paused"
            help={l.paused ? (l.paused_reason === 'oversell' ? 'Owletly paused it after an oversell. Resuming also clears its failure count.' : l.paused_reason === 'push_failed' ? `${platformName} refused the stock push. Fix the listing there, then resume.` : 'Shows 0 until you resume it.') : 'Show 0 on this listing without unlinking it.'}
            checked={l.paused}
            disabled={ro || busy}
            onChange={(v) => patch.mutate({ paused: v })}
          />
          {channelFulfils || l.channel_held ? (
            <ToggleRow
              label={`Stock held by ${platformName}`}
              help={`${platformName} stores and ships this listing’s stock itself (fulfilled by ${platformName}), so Owletly never pushes a quantity to it.`}
              checked={l.channel_held}
              disabled={ro || busy}
              onChange={(v) => patch.mutate({ channel_held: v })}
            />
          ) : null}
          {l.last_push_error ? <p className="text-sm text-down">Last push error: {l.last_push_error}</p> : null}
        </section>
      ) : null}

      {l.status === 'linked' && l.product_id && onWrite && (canManage || copy) ? (
        <section className="flex flex-col gap-2">
          <div className="flex flex-wrap items-center gap-2">
            <h3 className="text-sm font-semibold text-fg">Listing copy</h3>
            {copy}
          </div>
          <p className="text-sm text-fg-muted">Channel-ready title, bullet points and description for {platformName}, written from your product’s facts. You approve each draft before it is published.</p>
          <div>
            <Button size="sm" variant="secondary" icon={<Sparkles />} onClick={() => onWrite(l)}>
              {canManage ? 'Write with AI' : 'See AI copy'}
            </Button>
          </div>
        </section>
      ) : null}

      {l.issues.length ? (
        <section className="flex flex-col gap-2">
          <h3 className="text-sm font-semibold text-fg">{platformName}’s findings</h3>
          <ul className="flex flex-col gap-2">
            {l.issues.map((i, n) => (
              <li key={n} className="rounded-lg border border-line px-3 py-2 text-sm">
                <div className="flex flex-wrap items-center gap-2">
                  <Badge tone={i.severity === 'disapproved' ? 'down' : i.severity === 'demoted' ? 'degraded' : 'neutral'}>{i.severity}</Badge>
                  {i.attribute ? <span className="font-mono text-xs text-fg-subtle">{i.attribute}</span> : null}
                </div>
                <p className="mt-1 text-fg">{i.message}</p>
                {i.resolution ? <p className="text-fg-muted">{i.resolution}</p> : null}
                {i.countries?.length ? <p className="text-xs text-fg-subtle">In {i.countries.join(', ')}</p> : null}
              </li>
            ))}
          </ul>
        </section>
      ) : null}

      {l.status !== 'ignored' && l.status !== 'unmatched' ? (
        <section className="border-t border-line pt-4">
          <Button variant="ghost" size="sm" disabled={ro || busy} onClick={() => patch.mutate({ unlink: true })}>
            Stop syncing this listing
          </Button>
          <p className="mt-1 text-xs text-fg-subtle">The listing stays on {platformName}; Owletly stops updating its stock. Link it again any time.</p>
        </section>
      ) : null}
    </div>
  )
}

/** Paused, channel-held, failing or reviewed listings; "In sync" otherwise. */
function ListingBadges({ l }: { l: Link }) {
  const badges = []
  if (l.paused)
    badges.push(
      <Badge key="p" tone={l.paused_reason === 'oversell' || l.paused_reason === 'push_failed' ? 'down' : 'neutral'} icon={<PauseCircle />}>
        {l.paused_reason === 'oversell' ? 'Paused: oversold' : l.paused_reason === 'push_failed' ? 'Paused: push refused' : 'Paused'}
      </Badge>,
    )
  if (l.channel_held) badges.push(<Badge key="h" icon={<Warehouse />}>Channel-held</Badge>)
  if (l.push_failures > 0 && !l.paused) badges.push(<Badge key="f" tone="degraded">{l.push_failures} push failures</Badge>)
  if (l.issues.length)
    badges.push(
      <Badge key="i" tone={l.issues.some((i) => i.severity === 'disapproved') ? 'down' : 'degraded'} icon={<CircleAlert />}>
        {l.issues.length} {l.issues.length === 1 ? 'issue' : 'issues'}
      </Badge>,
    )
  if (!badges.length) return null
  return <div className="flex flex-wrap gap-1">{badges}</div>
}

function ToggleRow({ label, help, checked, disabled, onChange }: { label: string; help: string; checked: boolean; disabled: boolean; onChange: (v: boolean) => void }) {
  const id = `t-${label.replace(/\W+/g, '-').toLowerCase()}`
  return (
    <div className="flex items-start justify-between gap-4">
      <div className="min-w-0">
        <p className="text-sm font-medium text-fg">{label}</p>
        <p id={id} className="text-sm text-fg-muted">
          {help}
        </p>
      </div>
      <Switch checked={checked} onCheckedChange={onChange} disabled={disabled} aria-label={label} aria-describedby={id} />
    </div>
  )
}
