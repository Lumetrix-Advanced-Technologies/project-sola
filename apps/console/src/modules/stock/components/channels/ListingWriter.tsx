import { useId, useState, type FormEvent, type ReactNode } from 'react'
import { ShieldCheck, Sparkles } from 'lucide-react'
import { useOwletlyMutation } from '@owletly/sdk/react'
import type { Connection } from '@owletly/sdk/modules/connect'
import { developer, listingJobFinished, type GenerateDrafts, type ListingDraft, type ListingJob } from '@owletly/sdk/modules/developer'
import { Button, Card, CardBody, CardHeader, Checkbox, EmptyState, OwlLoader, Select, Skeleton, cn, useToast } from '@owletly/ui'
import { NO_PERMISSION } from '../../../connect/lib/access'
import { connectionName } from '../../../connect/lib/platforms'
import { PlatformTile } from '../../../connect/components/bits'
import { MAX_WRITER_PRODUCTS, currentDrafts, writable } from '../../lib/channels'
import { useConnectionDrafts, useDrafts, useListingJob, useRefreshDrafts } from '../../lib/channelQueries'
import { DraftCard } from './DraftCard'
import { listingCodeText, listingProblem } from './problem'

const TONES: { value: NonNullable<GenerateDrafts['tone']>; label: string }[] = [
  { value: 'neutral', label: 'Neutral' },
  { value: 'friendly', label: 'Friendly' },
  { value: 'premium', label: 'Premium' },
]

/** The facts-only promise, shown wherever drafts are written. */
export function FactsOnlyNote() {
  return (
    <p className="flex items-start gap-2 rounded-lg border border-line bg-surface-2 px-3 py-2.5 text-sm text-fg-muted">
      <ShieldCheck className="mt-0.5 size-4 shrink-0 text-ok" aria-hidden="true" />
      <span>
        <span className="font-medium text-fg">Facts only.</span> The writer uses your product’s name, description, brand and attributes. It never invents prices, specs or
        claims, and never sees your stock or costs. Any AI draft that mentions something not in your facts is replaced by a plain one.
      </span>
    </p>
  )
}

export interface ListingWriterProps {
  /** Templates (or standalone products): drafts are written per product, not per variant. One on the product page. */
  productIds: readonly string[]
  /** The workspace's connections; the writer offers those it can write for. */
  connections: readonly Connection[]
  canManage: boolean
  /** Opens a channel's category and attributes for the product (the product page's Channel details). */
  onDetails?: (c: Connection) => void
  /** Write for this channel only (Apps & channels): no channel picker, only its drafts. */
  lockConnection?: Connection
  /** Product names, to head each product's drafts when there are several. */
  productNames?: ReadonlyMap<string, string>
  /** false: no card around it (inside a drawer or dialog that already has a title). */
  framed?: boolean
  /** false: drafts are approved here and published by the caller (the publish dialog). */
  draftPublish?: boolean
}

/**
 * The AI listing writer (open-platform.md §5): pick channels and languages, generate drafts (a listing job with
 * progress when the API makes it one), then review, edit, approve and publish each draft. Used on the product page's
 * Channels tab (one product, every channel) and in Apps & channels (one channel, one or several products).
 */
export function ListingWriter({ productIds, connections, canManage, onDetails, lockConnection, productNames, framed = true, draftPublish = true }: ListingWriterProps) {
  const { toast } = useToast()
  const refreshDrafts = useRefreshDrafts()
  const targets = lockConnection ? [lockConnection].filter(writable) : connections.filter(writable)
  const [chosen, setChosen] = useState<Set<string>>(() => new Set(targets.map((c) => c.id)))
  const [langs, setLangs] = useState<Set<'en' | 'bn'>>(() => new Set(['en']))
  const [tone, setTone] = useState<NonNullable<GenerateDrafts['tone']>>('neutral')
  const [jobId, setJobId] = useState<string | null>(null)
  const [showAll, setShowAll] = useState(false)
  const [tried, setTried] = useState(false)
  const uid = useId()
  const ids = { err: `${uid}-err`, tone: `${uid}-tone`, drafts: `${uid}-drafts` }
  const single = productIds.length === 1 ? productIds[0]! : null
  // the product page reads its product's drafts; a locked channel reads that channel's (shared with its Listings tab)
  const byProduct = useDrafts(single ?? '', Boolean(single) && !lockConnection)
  const byConnection = useConnectionDrafts(lockConnection?.id ?? '', Boolean(lockConnection))
  const drafts = lockConnection ? byConnection : byProduct
  const job = useListingJob(jobId)
  const running = Boolean(jobId && (!job.data || !listingJobFinished(job.data)))
  const tooMany = productIds.length > MAX_WRITER_PRODUCTS
  const picked = lockConnection ? new Set(targets.map((c) => c.id)) : chosen

  const generate = useOwletlyMutation(
    (c) => developer.generateDrafts(c, { product_ids: [...productIds], connection_ids: [...picked], languages: [...langs], tone }),
    {
      onSuccess: (r) => {
        if (r.job) setJobId(r.job.id)
        else {
          setJobId(null)
          toast({ tone: 'ok', title: `${r.data.length} ${r.data.length === 1 ? 'draft' : 'drafts'} written`, description: 'Read each one, edit it if needed, then approve and publish.' })
          void refreshDrafts()
        }
      },
    },
  )
  const pickErr = tried && picked.size === 0 ? 'Choose at least one channel.' : tried && langs.size === 0 ? 'Choose at least one language.' : null
  function submit(e: FormEvent) {
    e.preventDefault()
    setTried(true)
    if (picked.size === 0 || langs.size === 0 || tooMany) return
    generate.mutate()
  }

  const enabled = drafts.data?.enabled !== false
  const wanted = new Set(productIds)
  const list = currentDrafts((drafts.data?.data ?? []).filter((d) => wanted.has(d.product_id)), showAll)
  const byId = new Map(connections.map((c) => [c.id, c]))
  if (lockConnection) byId.set(lockConnection.id, lockConnection)
  const toggle = <T,>(set: Set<T>, v: T) => {
    const n = new Set(set)
    if (n.has(v)) n.delete(v)
    else n.add(v)
    return n
  }
  const busy = running || generate.isPending
  const card = (d: ListingDraft) => {
    const c = byId.get(d.connection_id)
    return <DraftCard key={`${d.id}:${d.version}`} draft={d} connection={c} canManage={canManage} onDetails={c && onDetails ? () => onDetails(c) : undefined} allowPublish={draftPublish} />
  }

  const body = (
    <div className="flex flex-col gap-5">
      <FactsOnlyNote />

      {!enabled ? (
        <p role="status" className="text-sm text-fg-muted">
          The AI listing writer is switched off for this workspace by the Owletly team. Drafts you already have stay readable.
        </p>
      ) : targets.length === 0 ? (
        <p className="text-sm text-fg-muted">
          {lockConnection
            ? 'Owletly does not write listing copy for this channel.'
            : 'Connect a store or marketplace that takes products (Shopify, WooCommerce, Daraz, Amazon, Google, Meta catalog or Whop) to write listings for it.'}
        </p>
      ) : canManage ? (
        <form noValidate onSubmit={submit} className="flex flex-col gap-4" aria-describedby={pickErr ? ids.err : undefined}>
          {lockConnection ? null : (
            <fieldset className="flex flex-col gap-2" disabled={busy}>
              <legend className="mb-1 text-sm font-medium text-fg">Channels</legend>
              <div className="flex flex-wrap gap-2">
                {targets.map((c) => (
                  <label
                    key={c.id}
                    className={cn(
                      'flex cursor-pointer items-center gap-2 rounded-lg border px-2.5 py-1.5 text-sm has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-focus',
                      chosen.has(c.id) ? 'border-product bg-product-soft text-fg' : 'border-line text-fg-muted hover:border-line-strong',
                    )}
                  >
                    <input type="checkbox" className="size-4 accent-[var(--color-product)]" checked={chosen.has(c.id)} onChange={() => setChosen((s) => toggle(s, c.id))} />
                    <PlatformTile platform={c.platform} size={20} />
                    {connectionName(c)}
                  </label>
                ))}
              </div>
            </fieldset>
          )}
          <div className="flex flex-wrap items-end gap-x-6 gap-y-3">
            <fieldset className="flex flex-col gap-1.5" disabled={busy}>
              <legend className="mb-1 text-sm font-medium text-fg">Languages</legend>
              <div className="flex gap-4">
                <Checkbox label="English" checked={langs.has('en')} onChange={() => setLangs((s) => toggle(s, 'en'))} />
                <Checkbox label="Bangla" checked={langs.has('bn')} onChange={() => setLangs((s) => toggle(s, 'bn'))} />
              </div>
            </fieldset>
            <div className="flex flex-col gap-1.5">
              <label htmlFor={ids.tone} className="text-sm font-medium text-fg">
                Tone
              </label>
              <Select id={ids.tone} value={tone} onChange={(e) => setTone(e.target.value as typeof tone)} options={TONES} className="w-36" disabled={busy} />
            </div>
            <Button type="submit" variant="primary" icon={<Sparkles />} loading={generate.isPending} disabled={running || tooMany} className="sm:ml-auto">
              {productIds.length > 1 ? `Write drafts for ${productIds.length} products` : 'Write drafts'}
            </Button>
          </div>
          {tooMany ? (
            <p role="alert" className="text-xs font-medium text-down">
              The writer takes up to {MAX_WRITER_PRODUCTS} products at a time. Pick {MAX_WRITER_PRODUCTS} or fewer.
            </p>
          ) : null}
          {pickErr ? (
            <p id={ids.err} role="alert" className="text-xs font-medium text-down">
              {pickErr}
            </p>
          ) : null}
          {generate.error ? (
            <p role="alert" className="rounded-md bg-down/6 px-3 py-2 text-sm text-down">
              {listingProblem(generate.error)}
            </p>
          ) : null}
        </form>
      ) : (
        <p className="text-sm text-fg-subtle" title={NO_PERMISSION}>
          Only the owner or an admin can write new drafts. You can read the ones below.
        </p>
      )}

      {jobId ? <JobProgress job={job.data} running={running} error={job.isError ? job.error : null} /> : null}

      <section aria-labelledby={ids.drafts} className="flex flex-col gap-3">
        <div className="flex flex-wrap items-baseline justify-between gap-2">
          <h3 id={ids.drafts} className="text-sm font-medium text-fg">
            Drafts
          </h3>
          {(drafts.data?.data.length ?? 0) > 0 ? (
            <Button size="sm" variant="ghost" aria-pressed={showAll} onClick={() => setShowAll((v) => !v)}>
              {showAll ? 'Show current only' : 'Show rejected and replaced too'}
            </Button>
          ) : null}
        </div>
        {drafts.isPending ? (
          <Skeleton className="h-40" />
        ) : drafts.isError ? (
          <p role="alert" className="text-sm text-down">
            {listingProblem(drafts.error)}
          </p>
        ) : list.length === 0 ? (
          <EmptyState
            size="sm"
            title="No drafts yet"
            description={lockConnection ? 'Choose a language above, then write drafts. Nothing is published until you approve it.' : 'Choose channels and a language above, then write drafts. Nothing is published until you approve it.'}
          />
        ) : productIds.length > 1 ? (
          <div className="flex flex-col gap-5">
            {productIds.map((pid) => {
              const mine = list.filter((d) => d.product_id === pid)
              if (!mine.length) return null
              return (
                <section key={pid} aria-label={productNames?.get(pid) ?? 'A product'} className="flex flex-col gap-2">
                  <h4 className="text-sm font-medium text-fg-muted">{productNames?.get(pid) ?? 'A product'}</h4>
                  <div className="grid gap-3">{mine.map(card)}</div>
                </section>
              )
            })}
          </div>
        ) : (
          <div className={cn('grid gap-3', framed && 'xl:grid-cols-2')}>{list.map(card)}</div>
        )}
      </section>
    </div>
  )

  if (!framed) return body
  return (
    <Card>
      <CardHeader
        title={
          <span className="flex items-center gap-2">
            <Sparkles className="size-4 text-[var(--product-ink)]" aria-hidden="true" />
            AI listing writer
          </span>
        }
        description="Channel-ready titles, bullet points and descriptions in English and Bangla, written from this product’s own details. You review every draft before anything goes live."
      />
      <CardBody className="pt-0">{body}</CardBody>
    </Card>
  )
}

/** A listing job's progress: the owl thinks while it runs, then the outcome in words, with per-product errors. */
export function JobProgress({ job: j, running, error }: { job: ListingJob | undefined; running: boolean; error: unknown }): ReactNode {
  return (
    <div aria-live="polite" className="flex flex-col gap-2 rounded-lg border border-line px-4 py-3">
      {running ? (
        <div className="flex flex-wrap items-center gap-3">
          <OwlLoader variant="inline" mood="thinking" product="platform" label="Writing drafts" hideLabel delay={0} />
          <div className="min-w-0 flex-1">
            <p className="text-sm font-medium text-fg">Writing drafts…</p>
            <p className="text-xs text-fg-subtle">{j ? (j.status === 'queued' ? 'Waiting for the writer to start.' : `${j.drafts} ${j.drafts === 1 ? 'draft' : 'drafts'} so far.`) : 'Starting.'}</p>
          </div>
        </div>
      ) : j ? (
        <p className={cn('text-sm', j.status === 'failed' ? 'text-down' : 'text-fg')}>
          {j.status === 'succeeded'
            ? `Done: ${j.drafts} ${j.drafts === 1 ? 'draft' : 'drafts'} to review below.`
            : j.status === 'partial'
              ? `Partly done: ${j.drafts} drafts written, ${j.failed} ${j.failed === 1 ? 'product' : 'products'} failed.`
              : 'The writer could not write drafts this time.'}
        </p>
      ) : null}
      {j ? (
        <div
          role="progressbar"
          aria-label="Listing drafts written"
          aria-valuemin={0}
          aria-valuemax={100}
          aria-valuenow={Math.round(j.progress * 100)}
          className="h-1.5 overflow-hidden rounded-full bg-fg/8"
        >
          <div className={cn('h-full rounded-full transition-[width] duration-500 motion-reduce:transition-none', j.status === 'failed' ? 'bg-down' : 'bg-product')} style={{ width: `${Math.max(4, j.progress * 100)}%` }} />
        </div>
      ) : null}
      {j?.errors.length ? (
        <ul className="text-xs text-down">
          {j.errors.map((e, i) => (
            <li key={i}>{listingCodeText(e.code) ?? e.message}</li>
          ))}
        </ul>
      ) : null}
      {error ? <p className="text-xs text-down">{listingProblem(error)}</p> : null}
    </div>
  )
}
