import { useState } from 'react'
import { ChevronDown, Plus, Sparkles, Trash2, Upload } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { ProblemError } from '@owletly/sdk'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { connect, connectKeys, type Connection } from '@owletly/sdk/modules/connect'
import { developer } from '@owletly/sdk/modules/developer'
import type { Product } from '@owletly/sdk/modules/stock'
import { Button, Dialog, Field, IconButton, Input, SkeletonText, SuccessBurst, cn } from '@owletly/ui'
import { infoOf } from '../lib/platforms'
import { problemMessage, ProblemNotice } from '../lib/problem'
import { ProductMultiPicker } from './ProductPicker'
import { ListingWriter } from '../../stock/components/channels/ListingWriter'
import { listingProblem } from '../../stock/components/channels/problem'
import { approvedDrafts, writable } from '../../stock/lib/channels'
import { useConnectionDrafts, useRefreshDrafts } from '../../stock/lib/channelQueries'

/** What one publish did: published counts every product that went out, with the approved AI copy or not. */
interface PublishOutcome {
  published: number
  asked: number
  /** Published with the AI draft the owner approved for this channel. */
  withCopy: number
  /** Products whose approved draft the channel refused (name and reason). */
  failed: { name: string; reason: string }[]
}

/** Platforms that need a category (and its attributes) before they create a product (Daraz: D-784). */
export const NEEDS_CATEGORY: ReadonlySet<string> = new Set(['daraz'])

/** Where the category and attribute names come from, per platform (keys are the channel's own names). */
const CATEGORY_HELP: Record<string, string> = {
  daraz: 'The Daraz category id from Seller Center (for example 10000527). Attributes use Daraz’s own names, such as brand.',
  google_merchant: 'Optional: a Google product category (for example “Apparel & Accessories > Clothing”).',
  meta_catalog: 'Optional: a Facebook product category.',
  amazon: 'Amazon lists offers on existing products: add an “asin” attribute when the barcode does not find it.',
}

/**
 * Publish owletly products to one channel, with the channel's category and attributes where it needs them, and
 * (optionally) listing copy from the AI listing writer: products with a draft approved for this channel are published
 * through that draft (POST /listing-drafts/{id}/publish), the rest with their own title and description.
 */
export function PublishDialog({ connection: c, onClose }: { connection: Connection; onClose: () => void }) {
  const qc = useQueryClient()
  const refreshDrafts = useRefreshDrafts()
  const name = infoOf(c.platform).short
  const [selected, setSelected] = useState(() => new Map<string, Product>())
  const [step, setStep] = useState<'pick' | 'ai' | 'details' | 'done'>('pick')
  const [result, setResult] = useState<PublishOutcome | null>(null)
  const needsCategory = NEEDS_CATEGORY.has(c.platform)
  const canWrite = writable(c)
  const drafts = useConnectionDrafts(c.id, canWrite)
  const aiOn = canWrite && drafts.data?.enabled !== false
  const approved = approvedDrafts(drafts.data?.data ?? [], c.id, [...selected.keys()])

  const publish = useOwletlyMutation(
    async (cl, ids: string[]): Promise<PublishOutcome> => {
      const viaDraft = ids.filter((id) => approved.has(id))
      const plain = ids.filter((id) => !approved.has(id))
      let published = 0
      if (plain.length) published += (await connect.publish(cl, c.id, plain)).published
      const failed: PublishOutcome['failed'] = []
      let first: unknown = null
      for (const id of viaDraft) {
        try {
          await developer.publishDraft(cl, approved.get(id)!.id)
          published++
        } catch (e) {
          first ??= e
          failed.push({ name: selected.get(id)?.name ?? 'A product', reason: listingProblem(e) })
        }
      }
      // nothing went out: keep the dialog open on the channel's own answer (e.g. daraz_category_required)
      if (published === 0 && first) throw first
      return { published, asked: ids.length, withCopy: viaDraft.length - failed.length, failed }
    },
    {
      onSuccess: (r) => {
        setResult(r)
        setStep('done')
        void qc.invalidateQueries({ queryKey: connectKeys.all })
        if (r.withCopy || r.failed.length) void refreshDrafts()
      },
    },
  )

  const toggle = (p: Product) =>
    setSelected((m) => {
      const n = new Map(m)
      if (n.has(p.id)) n.delete(p.id)
      else n.set(p.id, p)
      return n
    })

  if (step === 'done' && result) {
    const all = result.published === result.asked
    return (
      <Dialog open onClose={onClose} title={all ? 'Published' : 'Partly published'} size="sm" footer={<Button onClick={onClose}>Done</Button>}>
        <div className="flex flex-col items-center gap-3 py-3 text-center" aria-live="polite">
          {all ? <SuccessBurst size={64} label={`${result.published} published to ${name}.`} /> : null}
          <p className="text-sm text-fg">
            {result.published} of {result.asked} {result.asked === 1 ? 'product' : 'products'} published to {name}.
          </p>
          {result.withCopy ? (
            <p className="text-sm text-fg-muted">
              {result.withCopy === result.published ? (result.withCopy === 1 ? 'It went out' : 'They went out') : `${result.withCopy} went out`} with the AI listing copy you approved.
            </p>
          ) : null}
          <p className="text-sm text-fg-muted">
            {all
              ? `Their listings are linked and show owletly’s stock. ${name} may take a few minutes to review them.`
              : result.failed.length
                ? `${name} refused the rest. Fix what it says and publish them again.`
                : `The rest were refused by ${name}. The “Products published” run under Sync runs says why; fix it and publish them again.`}
          </p>
          {result.failed.length ? (
            <ul className="w-full text-left text-sm">
              {result.failed.map((f) => (
                <li key={f.name} className="border-t border-line py-1.5">
                  <span className="font-medium text-fg">{f.name}</span>: <span className="text-down">{f.reason}</span>
                </li>
              ))}
            </ul>
          ) : null}
        </div>
      </Dialog>
    )
  }

  const err = publish.error
  const code = err instanceof ProblemError ? err.code : ''
  return (
    <Dialog
      open
      onClose={() => !publish.isPending && onClose()}
      size="lg"
      title={`Publish products to ${name}`}
      description={
        c.mode === 'simulator'
          ? `Test mode: the products go to the simulated ${name} account. Prices come from owletly (with any running price event); stock is available minus the buffer.`
          : `Prices come from owletly (with any running price event); stock is available minus the buffer. Variants go along.`
      }
      footer={
        step === 'pick' ? (
          <>
            <Button variant="ghost" onClick={onClose}>
              Cancel
            </Button>
            <Button variant="secondary" disabled={selected.size === 0} onClick={() => setStep('details')}>
              Next: {name} details
            </Button>
            <Button variant="primary" icon={<Upload />} disabled={selected.size === 0} loading={publish.isPending} onClick={() => publish.mutate([...selected.keys()])}>
              Publish {selected.size || ''}
            </Button>
          </>
        ) : step === 'ai' ? (
          <>
            <Button variant="ghost" onClick={() => setStep('pick')} disabled={publish.isPending}>
              Back
            </Button>
            {needsCategory ? (
              <Button variant="secondary" onClick={() => setStep('details')} disabled={publish.isPending}>
                Next: {name} details
              </Button>
            ) : null}
            <Button variant="primary" icon={<Upload />} loading={publish.isPending} onClick={() => publish.mutate([...selected.keys()])}>
              Publish {selected.size} {selected.size === 1 ? 'product' : 'products'}
            </Button>
          </>
        ) : (
          <>
            <Button variant="ghost" onClick={() => setStep('pick')} disabled={publish.isPending}>
              Back
            </Button>
            <Button variant="primary" icon={<Upload />} loading={publish.isPending} onClick={() => publish.mutate([...selected.keys()])}>
              Publish {selected.size} {selected.size === 1 ? 'product' : 'products'}
            </Button>
          </>
        )
      }
    >
      <div className="flex flex-col gap-4 pb-2">
        {step === 'pick' ? (
          <>
            <ProductMultiPicker mode="publish" label="Products" selected={selected} onToggle={toggle} />
            {aiOn ? (
              <div className="flex flex-wrap items-center gap-3 rounded-lg border border-line bg-surface-2 px-3 py-2.5">
                <Sparkles className="size-4 shrink-0 text-[var(--product-ink)]" aria-hidden="true" />
                <p className="min-w-0 flex-1 basis-56 text-sm text-fg-muted">
                  <span className="font-medium text-fg">Want better listing copy?</span> Write titles, bullet points and descriptions that fit {name}, from your products’ facts. You approve each draft first.
                </p>
                <Button size="sm" variant="secondary" icon={<Sparkles />} disabled={selected.size === 0} onClick={() => setStep('ai')}>
                  Write with AI
                </Button>
              </div>
            ) : null}
          </>
        ) : step === 'ai' ? (
          <>
            <p className="text-sm text-fg-muted">
              Products with a draft you approved here go out with that copy; the others with their own title and description.
              {approved.size ? ` Approved so far: ${approved.size} of ${selected.size}.` : ''}
            </p>
            <ListingWriter
              productIds={[...selected.keys()]}
              productNames={new Map([...selected.values()].map((p) => [p.id, p.name]))}
              connections={[c]}
              lockConnection={c}
              canManage
              framed={false}
              draftPublish={false}
            />
          </>
        ) : (
          <>
            <p className="text-sm text-fg-muted">{CATEGORY_HELP[c.platform] ?? `Optional: ${name}’s own category and attributes for each product.`} They are saved for this channel and used on every later publish.</p>
            <ul className="flex flex-col gap-2">
              {[...selected.values()].map((p) => (
                <ListingDetails key={p.id} connectionId={c.id} product={p} required={needsCategory} highlight={code === 'daraz_category_required'} />
              ))}
            </ul>
          </>
        )}
        {err ? <ProblemNotice error={err} title="Nothing was published" /> : null}
        {code === 'daraz_category_required' && step !== 'details' ? (
          <Button size="sm" variant="secondary" onClick={() => setStep('details')}>
            Add the Daraz category
          </Button>
        ) : null}
      </div>
    </Dialog>
  )
}

/** One product's channel category and attributes (GET/PUT …/listings/{product}). */
function ListingDetails({ connectionId, product, required, highlight }: { connectionId: string; product: Product; required: boolean; highlight: boolean }) {
  const [open, setOpen] = useState(highlight)
  const q = useOwletlyQuery(connectKeys.channelListing(connectionId, product.id), (cl, { signal }) => connect.getChannelListing(cl, connectionId, product.id, { signal }), {
    enabled: open,
    staleTime: 60_000,
  })
  const saved = q.data
  const missing = highlight && required && saved !== undefined && !saved.category
  return (
    <li className={cn('rounded-lg border px-3 py-2', highlight && missing ? 'border-down/40' : 'border-line')}>
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen((o) => !o)}
        className="flex w-full items-center gap-2 text-left text-sm outline-none focus-visible:rounded-xs focus-visible:ring-2 focus-visible:ring-focus"
      >
        <span className="min-w-0 flex-1 truncate font-medium text-fg">{product.name}</span>
        <span className={cn('text-xs', missing ? 'text-down' : 'text-fg-subtle')}>{saved ? (saved.category ? `Category ${saved.category}` : missing ? 'Category needed' : 'No category') : ''}</span>
        <ChevronDown className={cn('size-4 shrink-0 text-fg-subtle transition-transform duration-150', open && 'rotate-180')} aria-hidden="true" />
      </button>
      {open ? (
        q.isPending ? (
          <div className="py-2">
            <SkeletonText lines={2} label="Loading" />
          </div>
        ) : q.isError ? (
          <ProblemNotice error={q.error} compact className="mt-2" />
        ) : (
          <DetailsForm key={saved?.updated_at ?? 'new'} connectionId={connectionId} productId={product.id} category={saved?.category ?? ''} attributes={saved?.attributes ?? {}} variantAttributes={saved?.variant_attributes} required={required} />
        )
      ) : null}
    </li>
  )
}

function DetailsForm({
  connectionId,
  productId,
  category: c0,
  attributes: a0,
  variantAttributes,
  required,
}: {
  connectionId: string
  productId: string
  category: string
  attributes: Record<string, string>
  variantAttributes?: Record<string, Record<string, string>>
  required: boolean
}) {
  const qc = useQueryClient()
  const [category, setCategory] = useState(c0)
  const [rows, setRows] = useState(() => Object.entries(a0).map(([k, v]) => ({ k, v })))
  const save = useOwletlyMutation(
    (cl) =>
      connect.setChannelListing(cl, connectionId, productId, {
        category: category.trim(),
        attributes: Object.fromEntries(rows.filter((r) => r.k.trim()).map((r) => [r.k.trim(), r.v.trim()])),
        variant_attributes: variantAttributes,
      }),
    { onSuccess: (r) => qc.setQueryData(connectKeys.channelListing(connectionId, productId), r) },
  )
  const catHelp = required ? 'Needed before this channel can create a product it does not have yet. Products already on it update without one.' : undefined
  return (
    <div className="mt-2 flex flex-col gap-3 pb-1">
      <Field label="Category" help={catHelp}>
        <Input value={category} onChange={(e) => setCategory(e.target.value)} spellCheck={false} />
      </Field>
      <div className="flex flex-col gap-2">
        <p className="text-sm font-medium text-fg">Attributes</p>
        {rows.map((r, i) => (
          <div key={i} className="flex items-end gap-2">
            <Field label="Name" className="flex-1">
              <Input value={r.k} onChange={(e) => setRows((rs) => rs.map((x, j) => (j === i ? { ...x, k: e.target.value } : x)))} spellCheck={false} />
            </Field>
            <Field label="Value" className="flex-1">
              <Input value={r.v} onChange={(e) => setRows((rs) => rs.map((x, j) => (j === i ? { ...x, v: e.target.value } : x)))} />
            </Field>
            <IconButton aria-label={`Remove attribute ${r.k || i + 1}`} variant="ghost" onClick={() => setRows((rs) => rs.filter((_, j) => j !== i))}>
              <Trash2 />
            </IconButton>
          </div>
        ))}
        <div>
          <Button size="sm" variant="ghost" icon={<Plus />} onClick={() => setRows((rs) => [...rs, { k: '', v: '' }])}>
            Add an attribute
          </Button>
        </div>
      </div>
      <div className="flex items-center gap-3">
        <Button size="sm" loading={save.isPending} onClick={() => save.mutate()}>
          Save details
        </Button>
        <span aria-live="polite" className="text-xs">
          {save.isSuccess ? <span className="text-ok">Saved</span> : save.isError ? <span className="text-down">{problemMessage(save.error)}</span> : null}
        </span>
      </div>
    </div>
  )
}
