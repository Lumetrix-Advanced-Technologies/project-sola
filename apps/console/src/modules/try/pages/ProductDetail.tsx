import { useMemo, useState } from 'react'
import { Link, useParams, useSearchParams } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { ChevronLeft, Eye, EyeOff, Link2, Pencil, Plus, RefreshCw, Smartphone, Trash2 } from 'lucide-react'
import { ProblemError, describeError } from '@owletly/sdk'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { tryOn, tryKeys, type ShareLink, type TryAsset, type TryMeta } from '@owletly/sdk/modules/try'
import { Badge, Button, ConfirmDialog, CopyButton, DateTime, EmptyState, Money, Skeleton, cn, useToast } from '@owletly/ui'
import { TryPage } from '../components/TryPage'
import { Section } from '../../pulse/components/AreaFrame'
import { AssetForm } from '../components/AssetForm'
import { AssetPreview } from '../components/ModelPreview'
import { AssetStatusBadge, Gate, ProductThumb } from '../components/bits'
import { IssueLinkDialog, LinksTable, RevokeLinkDialog } from '../components/Links'
import { bpPct, count } from '../../pulse/lib/labels'
import { PERM, usePermissions } from '../../pulse/lib/permissions'
import { ProblemNotice } from '../../pulse/lib/problem'
import { presetRange, useWorkspaceToday } from '../../pulse/lib/range'
import { DEVICE, KIND, OS, anchorLabel, bytes, duration, isOverlay, statusReason } from '../lib/labels'
import { useAnalytics, useAssets, useInvalidateTry, useProduct, useShareLinks, useTryMeta, useVisits } from '../lib/queries'

export function Component() {
  const { productId = '' } = useParams()
  const [params, setParams] = useSearchParams()
  const perms = usePermissions()
  const meta = useTryMeta()
  const product = useProduct(productId)
  const assets = useAssets({ product_id: productId })
  const [editing, setEditing] = useState<TryAsset | 'new' | null>(params.get('add') === '1' ? 'new' : null)
  const [issuing, setIssuing] = useState(false)
  const canAssets = perms.can(PERM.tryAssets)
  const canLinks = perms.can(PERM.tryLinks)
  const p = product.data
  const name = p?.name ?? (product.isPending ? 'Product' : 'Product not in the catalogue')
  const list = useMemo(() => [...(assets.data?.data ?? [])].sort((a, b) => a.position - b.position), [assets.data])
  const max = meta.data?.settings.max_assets_per_product ?? 12

  const closeForm = () => {
    setEditing(null)
    if (params.get('add')) {
      setParams(
        (prev) => {
          const n = new URLSearchParams(prev)
          n.delete('add')
          return n
        },
        { replace: true },
      )
    }
  }

  return (
    <TryPage
      crumbs={
        <Link to="/try" className="inline-flex items-center gap-1 rounded-sm text-fg-subtle underline-offset-4 hover:text-fg hover:underline">
          <ChevronLeft className="size-4" aria-hidden="true" />
          Try-on products
        </Link>
      }
      title={
        <span className="flex items-center gap-3">
          <ProductThumb product={p ?? { name, images: [] }} size={40} />
          <span className="min-w-0">{name}</span>
        </span>
      }
      description={
        p ? (
          <span className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
            <span>{p.sku}</span>
            {p.name_bn ? (
              <span className="font-bengali" lang="bn">
                {p.name_bn}
              </span>
            ) : null}
            {p.quote?.price ? <Money minor={p.quote.price.minor} currency={p.quote.price.currency} fraction="auto" /> : null}
            {p.archived_at ? <Badge tone="down">Archived: links stopped</Badge> : null}
          </span>
        ) : undefined
      }
      actions={
        <>
          <Gate allowed={canLinks} loading={perms.loading}>
            <Button variant="secondary" icon={<Link2 />} disabled={!canLinks || !p || Boolean(p.archived_at)} onClick={() => setIssuing(true)}>
              Issue a link
            </Button>
          </Gate>
          <Gate allowed={canAssets} loading={perms.loading}>
            <Button icon={<Plus />} disabled={!canAssets || list.length >= max} onClick={() => setEditing('new')} title={list.length >= max ? `At most ${max} assets per product` : undefined}>
              Add asset
            </Button>
          </Gate>
        </>
      }
    >
      {product.isError && !(product.error instanceof ProblemError && product.error.status === 404) ? <ProblemNotice error={product.error} title="The product did not load" onRetry={() => product.refetch()} compact /> : null}

      <div className="grid gap-6 xl:grid-cols-[minmax(0,1.5fr)_minmax(0,1fr)]">
        <Section
          id="files-h"
          title="Files"
          description={`What customers can open. Only files that passed the check reach them. ${list.length} of ${max} used.`}
        >
          {assets.isPending ? (
            <div className="flex flex-col gap-3">
              <Skeleton className="h-28" />
              <Skeleton className="h-28" />
            </div>
          ) : assets.isError ? (
            <ProblemNotice error={assets.error} onRetry={() => assets.refetch()} compact />
          ) : list.length === 0 ? (
            <EmptyState
              size="sm"
              title="No try-on files yet"
              description="Start with a .glb 3D model: it works in every browser and opens in AR on Android. Add a .usdz for iPhone AR."
              action={
                canAssets ? (
                  <Button icon={<Plus />} onClick={() => setEditing('new')}>
                    Add asset
                  </Button>
                ) : undefined
              }
            />
          ) : (
            <ul className="flex flex-col gap-3">
              {list.map((a) => (
                <AssetCard key={a.id} asset={a} meta={meta.data} productName={name} canManage={canAssets} permsLoading={perms.loading} onEdit={() => setEditing(a)} />
              ))}
            </ul>
          )}
        </Section>

        <div className="flex min-w-0 flex-col gap-6">
          <ProductNumbers productId={productId} />
          <CustomerView assets={list} meta={meta.data} />
        </div>
      </div>

      <ProductLinks productId={productId} productName={name} canManage={canLinks} permsLoading={perms.loading} />
      <RecentVisits productId={productId} />

      {editing ? (
        <AssetForm open onClose={closeForm} productId={productId} productName={name} asset={editing === 'new' ? null : editing} meta={meta.data} key={editing === 'new' ? 'new' : editing.id} />
      ) : null}
      {issuing && p ? <IssueLinkDialog open onClose={() => setIssuing(false)} meta={meta.data} product={p} /> : null}
    </TryPage>
  )
}

function AssetCard({
  asset: a,
  meta,
  productName,
  canManage,
  permsLoading,
  onEdit,
}: {
  asset: TryAsset
  meta: TryMeta | undefined
  productName: string
  canManage: boolean
  permsLoading: boolean
  onEdit: () => void
}) {
  const [preview, setPreview] = useState(false)
  const [deleting, setDeleting] = useState(false)
  const { toast } = useToast()
  const invalidate = useInvalidateTry()
  const qc = useQueryClient()
  const check = useOwletlyMutation((c) => tryOn.validateAsset(c, a.id), {
    onSuccess: (r) => {
      void qc.invalidateQueries({ queryKey: tryKeys.all })
      toast(
        r.probe.ok
          ? { tone: 'ok', title: 'The file checks out', description: `${r.asset.name || KIND[a.kind].short} is live${r.probe.size_bytes ? `, ${bytes(r.probe.size_bytes)}` : ''}.` }
          : { tone: 'down', title: 'The file failed the check', description: statusReason(`${r.probe.reason ?? ''}${r.probe.detail ? `: ${r.probe.detail}` : ''}`) },
      )
    },
    onError: (e) => toast({ tone: 'down', title: 'The check did not run', description: describeError(e) }),
  })
  const remove = useOwletlyMutation((c) => tryOn.deleteAsset(c, a.id), {
    onSuccess: () => {
      void invalidate()
      toast({ tone: 'ok', title: 'Asset deleted', description: 'Customers no longer see it. The audit log keeps a record.' })
    },
  })
  const m = a.metadata
  const facts = [
    m.anchor ? anchorLabel(m.anchor) : null,
    m.scale !== undefined && m.scale !== 1 ? `scale ${m.scale}` : null,
    m.ar_scale === 'fixed' ? 'true size in AR' : m.ar_scale === 'auto' ? 'resizable in AR' : null,
    m.frames ? `${m.frames} frames` : null,
    a.size_bytes ? bytes(a.size_bytes) : null,
    a.content_type || null,
  ].filter(Boolean) as string[]
  const hidden = isOverlay(a.kind) && meta && !meta.flags['try.face_ar']

  return (
    <li className="overflow-hidden rounded-lg border border-line bg-surface">
      <div className="flex flex-col gap-2 px-4 py-3">
        <div className="flex flex-wrap items-start justify-between gap-x-3 gap-y-1.5">
          <div className="min-w-0">
            <p className="text-xs text-fg-subtle">{KIND[a.kind].label}</p>
            <p className="truncate font-medium text-fg" title={a.name}>
              {a.name || 'Untitled'}
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-1.5">
            {hidden ? <Badge tone="neutral">Waiting for camera try-on</Badge> : null}
            <AssetStatusBadge status={a.status} reason={a.status_reason} />
          </div>
        </div>
        <div className="flex min-w-0 items-center gap-1.5 text-xs text-fg-muted">
          <a href={a.url} target="_blank" rel="noopener noreferrer" className="min-w-0 truncate font-mono underline decoration-line-strong underline-offset-4 hover:text-fg" title={a.url}>
            {a.url}
          </a>
          <CopyButton text={a.url} size="xs" label="Copy the file address" />
        </div>
        {a.status === 'failed' ? <p className="rounded-md bg-down/6 px-2.5 py-1.5 text-sm text-fg">{statusReason(a.status_reason)}</p> : null}
        {a.status === 'processing' ? <p className="text-sm text-fg-muted">Checking the address. This page updates on its own.</p> : null}
        <p className="text-xs text-fg-subtle">
          {facts.join(', ')}
          {facts.length ? '. ' : ''}
          {a.checked_at ? (
            <>
              Checked <DateTime value={a.checked_at} format="relative" />.
            </>
          ) : null}
          {m.note ? <span className="block text-fg-muted">Note: {m.note}</span> : null}
          {m.credit || m.license ? <span className="block">{[m.credit, m.license].filter(Boolean).join(', ')}</span> : null}
        </p>
        <div className="-ml-2 flex flex-wrap items-center gap-1">
          <Button size="sm" variant="ghost" icon={preview ? <EyeOff /> : <Eye />} aria-expanded={preview} onClick={() => setPreview((v) => !v)}>
            {preview ? 'Hide preview' : 'Preview'}
          </Button>
          <Gate allowed={canManage} loading={permsLoading}>
            <Button size="sm" variant="ghost" icon={<Pencil />} disabled={!canManage} onClick={onEdit}>
              Edit
            </Button>
          </Gate>
          <Gate allowed={canManage} loading={permsLoading}>
            <Button size="sm" variant="ghost" icon={<RefreshCw />} disabled={!canManage || meta?.settings.probe_assets === false} loading={check.isPending} onClick={() => check.mutate()}>
              Check again
            </Button>
          </Gate>
          <Gate allowed={canManage} loading={permsLoading}>
            <Button size="sm" variant="ghost" icon={<Trash2 />} disabled={!canManage} onClick={() => setDeleting(true)} className="text-down hover:text-down">
              Delete
            </Button>
          </Gate>
        </div>
      </div>
      {preview ? (
        <div className="border-t border-line p-3">
          <AssetPreview kind={a.kind} url={a.url} posterUrl={a.poster_url} metadata={a.metadata} name={a.name || productName} className="aspect-[16/10] w-full" />
        </div>
      ) : null}
      <ConfirmDialog
        open={deleting}
        onClose={() => setDeleting(false)}
        tone="danger"
        title={`Delete ${a.name || KIND[a.kind].short}?`}
        description="Customers stop seeing it at once, including on links already sent. The file on your CDN is not touched."
        confirmLabel="Delete asset"
        onConfirm={async () => {
          await remove.mutateAsync()
        }}
      />
    </li>
  )
}

/** The product's last 30 days on try-on pages. */
function ProductNumbers({ productId }: { productId: string }) {
  const today = useWorkspaceToday() // the workspace's days (BUG-1043)
  const r = useMemo(() => presetRange(30, today), [today])
  const q = useAnalytics(r, productId, 1)
  const t = q.data?.totals
  return (
    <Section id="numbers-h" title="Last 30 days" actions={<Link to={`/try/analytics`} className="text-sm font-medium text-[var(--area-ink)] underline-offset-4 hover:underline">All analytics</Link>}>
      {q.isPending ? (
        <Skeleton className="h-32" />
      ) : q.isError ? (
        <ProblemNotice error={q.error} compact onRetry={() => q.refetch()} />
      ) : !t || t.views === 0 ? (
        <p className="text-sm text-fg-muted">No visits yet. Issue a link and send it in a chat; visits, AR launches and orders show here.</p>
      ) : (
        <dl className="grid grid-cols-2 gap-x-4 gap-y-3 text-sm">
          <Stat label="Visits" value={count(t.views)} note={`from ${count(t.links)} ${t.links === 1 ? 'link' : 'links'}`} />
          <Stat label="Opened AR" value={bpPct(t.ar_rate_bp, 0)} note={`${count(t.ar_launches)} launches`} />
          <Stat label="Tapped order" value={bpPct(t.cta_rate_bp, 0)} note={`${count(t.cta_clicks)} taps`} />
          <Stat label="Ordered" value={count(t.conversions)} note={`${bpPct(t.conversion_rate_bp, 1)} of visits`} />
          <Stat label="Time on page" value={duration(t.avg_duration_ms)} note="average visit" />
        </dl>
      )}
    </Section>
  )
}

function Stat({ label, value, note }: { label: string; value: string; note?: string }) {
  return (
    <div>
      <dt className="text-xs text-fg-subtle">{label}</dt>
      <dd className="text-lg font-semibold tabular-nums text-fg">{value}</dd>
      {note ? <dd className="text-xs text-fg-muted">{note}</dd> : null}
    </div>
  )
}

/** What the customer's page will offer with the files that are live now. */
function CustomerView({ assets, meta }: { assets: TryAsset[]; meta: TryMeta | undefined }) {
  const live = assets.filter((a) => a.status === 'ready')
  const has = (k: TryAsset['kind']) => live.some((a) => a.kind === k)
  const viewer = meta?.flags['try.viewer_3d'] !== false
  const rows = [
    { label: 'Turn it around in 3D', ok: viewer && has('glb'), why: !viewer ? 'The 3D viewer is switched off.' : 'Needs a live .glb model.' },
    { label: 'AR on Android', ok: viewer && has('glb'), why: 'Needs a live .glb model.' },
    { label: 'AR on iPhone', ok: viewer && has('usdz'), why: 'Needs a live .usdz file.' },
    { label: '360° photo', ok: viewer && has('image360'), why: 'Needs a live 360° photo.' },
    { label: 'Camera try-on', ok: Boolean(meta?.flags['try.face_ar']) && live.some((a) => isOverlay(a.kind)), why: meta?.flags['try.face_ar'] ? 'Needs a live face, ear or wrist layer.' : 'Not switched on yet.' },
    { label: 'Order button', ok: meta?.settings.cta_enabled !== false, why: 'The order button is switched off for try-on pages.' },
  ]
  return (
    <Section id="customer-h" title="What the customer gets" description="With the files that are live right now.">
      <ul className="flex flex-col gap-1.5 text-sm">
        {rows.map((r) => (
          <li key={r.label} className="flex items-start gap-2">
            <Smartphone className={cn('mt-0.5 size-4 shrink-0', r.ok ? 'text-[var(--area-ink)]' : 'text-fg-faint')} aria-hidden="true" />
            <span className={cn(r.ok ? 'text-fg' : 'text-fg-subtle')}>
              {r.label}
              <span className="sr-only">{r.ok ? ': available' : ': not available'}</span>
              {!r.ok ? <span className="block text-xs">{r.why}</span> : null}
            </span>
          </li>
        ))}
      </ul>
    </Section>
  )
}

function ProductLinks({ productId, productName, canManage, permsLoading }: { productId: string; productName: string; canManage: boolean; permsLoading: boolean }) {
  const q = useShareLinks({ product_id: productId })
  const [revoking, setRevoking] = useState<ShareLink | null>(null)
  const links = q.data?.pages.flatMap((p) => p.data) ?? []
  return (
    <Section id="links-h" title="Links sent for this product" description="Each link is for one customer and stops working when it expires or is stopped.">
      {q.isPending ? (
        <Skeleton className="h-24" />
      ) : q.isError && !q.isFetchNextPageError ? (
        <ProblemNotice error={q.error} compact onRetry={() => q.refetch()} />
      ) : links.length === 0 ? (
        <p className="text-sm text-fg-muted">No link has been sent for this product yet.</p>
      ) : (
        <div className="-mx-4 border-t border-line sm:-mx-5">
          <LinksTable links={links} productName={() => productName} canManage={canManage} permsLoading={permsLoading} showProduct={false} onRevoke={setRevoking} />
          {q.hasNextPage ? (
            <div className="flex justify-center border-t border-line pt-3">
              <Button size="sm" variant="secondary" loading={q.isFetchingNextPage} onClick={() => q.fetchNextPage()}>
                Show more links
              </Button>
            </div>
          ) : null}
        </div>
      )}
      <RevokeLinkDialog link={revoking} onClose={() => setRevoking(null)} key={revoking?.id ?? 'none'} />
    </Section>
  )
}

function RecentVisits({ productId }: { productId: string }) {
  const q = useVisits(productId)
  const rows = q.data?.data ?? []
  if (q.isPending || (!q.isError && rows.length === 0)) return null
  return (
    <Section id="visits-h" title="Recent visits" description="No personal data is kept: only the kind of device and its system.">
      {q.isError ? (
        <ProblemNotice error={q.error} compact onRetry={() => q.refetch()} />
      ) : (
        <div className="owletly-scroll relative -mx-4 overflow-x-auto border-t border-line sm:-mx-5">
          <table className="w-full min-w-[640px] border-collapse text-sm">
            <caption className="sr-only">The 20 most recent visits of this product’s try-on page</caption>
            <thead>
              <tr className="border-b border-line bg-surface-2/60 text-xs text-fg-subtle">
                <th scope="col" className="py-2 pl-4 pr-3 text-left font-medium sm:pl-5">
                  Started
                </th>
                <th scope="col" className="px-3 py-2 text-left font-medium">
                  Device
                </th>
                <th scope="col" className="px-3 py-2 text-right font-medium">
                  Time on page
                </th>
                <th scope="col" className="px-3 py-2 text-right font-medium">
                  AR launches
                </th>
                <th scope="col" className="px-3 py-2 text-right font-medium">
                  Turns
                </th>
                <th scope="col" className="py-2 pl-3 pr-4 text-left font-medium sm:pr-5">
                  Outcome
                </th>
              </tr>
            </thead>
            <tbody>
              {rows.map((v) => (
                <tr key={v.id} className="border-b border-line last:border-0">
                  <td className="py-2 pl-4 pr-3 sm:pl-5">
                    <DateTime value={v.started_at} />
                  </td>
                  <td className="px-3 py-2 text-fg-muted">
                    {DEVICE[v.device] ?? v.device}, {OS[v.os] ?? v.os}
                  </td>
                  <td className="px-3 py-2 text-right tabular-nums">{duration(v.duration_ms)}</td>
                  <td className="px-3 py-2 text-right tabular-nums">{v.ar_launches}</td>
                  <td className="px-3 py-2 text-right tabular-nums">{v.rotations}</td>
                  <td className="py-2 pl-3 pr-4 sm:pr-5">
                    {v.converted ? <Badge tone="ok">Ordered</Badge> : v.cta_clicked ? <Badge tone="info">Tapped order</Badge> : <span className="text-fg-subtle">Looked</span>}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </Section>
  )
}
