import { useState, type FormEvent } from 'react'
import { Plus, Trash2 } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { connect, connectKeys, type ChannelListing, type Connection } from '@owletly/sdk/modules/connect'
import { Button, Dialog, Field, IconButton, Input, SkeletonText, useToast } from '@owletly/ui'
import { connectionName, infoOf } from '../../../connect/lib/platforms'
import { ProblemNotice } from '../../../connect/lib/problem'

/** Where each platform's category and attribute names come from (keys are the channel's own names). */
const HELP: Record<string, string> = {
  daraz: 'Daraz needs its category id (from Seller Center, for example 10000527) before it creates the product. Attributes use Daraz’s own names, such as brand.',
  google_merchant: 'Optional: a Google product category, for example “Apparel & Accessories > Clothing”.',
  meta_catalog: 'Optional: a Facebook product category.',
  amazon: 'Amazon lists offers on existing products: add an “asin” attribute when the barcode does not find the product.',
}

/**
 * The product's category and attributes on one channel (PUT /v1/connect/connections/{id}/listings/{product}). These are
 * what the channel receives; an approved AI draft never overwrites them.
 */
export function ChannelDetailsDialog({ connection: c, productId, onClose }: { connection: Connection; productId: string; onClose: () => void }) {
  const q = useOwletlyQuery(connectKeys.channelListing(c.id, productId), (cl, { signal }) => connect.getChannelListing(cl, c.id, productId, { signal }), { staleTime: 0 })
  return (
    <Dialog open onClose={onClose} size="md" title={`Details on ${connectionName(c)}`} description={HELP[c.platform] ?? `The category and attributes ${infoOf(c.platform).short} receives with this product.`}>
      {q.isPending ? (
        <SkeletonText lines={4} />
      ) : q.isError ? (
        <ProblemNotice error={q.error} title="The channel details could not be loaded" onRetry={() => void q.refetch()} />
      ) : (
        <DetailsForm connection={c} productId={productId} initial={q.data} onClose={onClose} />
      )}
    </Dialog>
  )
}

function DetailsForm({ connection: c, productId, initial, onClose }: { connection: Connection; productId: string; initial: ChannelListing; onClose: () => void }) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const [category, setCategory] = useState(initial.category)
  const [rows, setRows] = useState<{ k: string; v: string }[]>(() => Object.entries(initial.attributes ?? {}).map(([k, v]) => ({ k, v })))
  const dupes = new Set(rows.map((r) => r.k.trim()).filter((k, i, a) => k && a.indexOf(k) !== i))
  const save = useOwletlyMutation(
    (cl) =>
      connect.setChannelListing(cl, c.id, productId, {
        category: category.trim(),
        attributes: Object.fromEntries(rows.filter((r) => r.k.trim()).map((r) => [r.k.trim(), r.v.trim()])),
        variant_attributes: initial.variant_attributes,
      }),
    {
      onSuccess: (r) => {
        qc.setQueryData(connectKeys.channelListing(c.id, productId), r)
        toast({ tone: 'ok', title: 'Channel details saved', description: `${infoOf(c.platform).short} receives them on the next publish.` })
        onClose()
      },
    },
  )
  function submit(e: FormEvent) {
    e.preventDefault()
    if (dupes.size) return
    save.mutate()
  }
  return (
    <form noValidate onSubmit={submit} className="flex flex-col gap-4">
      {save.error ? <ProblemNotice error={save.error} /> : null}
      <Field label="Category" help={c.platform === 'daraz' ? 'Required on Daraz.' : 'Optional.'}>
        <Input value={category} onChange={(e) => setCategory(e.target.value)} spellCheck={false} />
      </Field>
      <fieldset className="flex flex-col gap-2">
        <legend className="mb-1 text-sm font-medium text-fg">Attributes</legend>
        {rows.length === 0 ? <p className="text-sm text-fg-subtle">None yet.</p> : null}
        {rows.map((r, i) => (
          <div key={i} className="flex items-start gap-2">
            <Input aria-label={`Attribute ${i + 1} name`} value={r.k} placeholder="brand" onChange={(e) => setRows((x) => x.map((y, j) => (j === i ? { ...y, k: e.target.value } : y)))} className="w-36 shrink-0" spellCheck={false} aria-invalid={dupes.has(r.k.trim()) || undefined} />
            <Input aria-label={`Attribute ${i + 1} value`} value={r.v} placeholder="Dhaka Threads" onChange={(e) => setRows((x) => x.map((y, j) => (j === i ? { ...y, v: e.target.value } : y)))} className="min-w-0 flex-1" />
            <IconButton aria-label={`Remove attribute ${r.k || i + 1}`} onClick={() => setRows((x) => x.filter((_, j) => j !== i))}>
              <Trash2 />
            </IconButton>
          </div>
        ))}
        {dupes.size ? (
          <p role="alert" className="text-xs font-medium text-down">
            Each attribute name once: {[...dupes].join(', ')}.
          </p>
        ) : null}
        <Button size="sm" variant="ghost" icon={<Plus />} className="self-start" onClick={() => setRows((x) => [...x, { k: '', v: '' }])}>
          Add attribute
        </Button>
      </fieldset>
      <div className="flex justify-end gap-2 border-t border-line pt-3">
        <Button variant="ghost" onClick={onClose} disabled={save.isPending}>
          Cancel
        </Button>
        <Button variant="primary" type="submit" loading={save.isPending}>
          Save details
        </Button>
      </div>
    </form>
  )
}
