import { useState, type FormEvent } from 'react'
import { ShieldHalf } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { connect, connectKeys } from '@owletly/sdk/modules/connect'
import type { Product } from '@owletly/sdk/modules/stock'
import { Button, DateTime, Dialog, Field, Input, SkeletonText, useToast } from '@owletly/ui'
import { fieldError, ProblemNotice } from '../lib/problem'
import { ProductPicker } from './ProductPicker'

/** The API keeps 0 to 100 000 units (connect lastunit.go). */
export const SAFETY_MAX = 100_000

/** A typed safety buffer as the API takes it (a whole number, 0 removes it), or what is wrong with it. Exported for tests. */
export function parseSafetyQty(raw: string): { qty: number } | { error: string } {
  const t = raw.trim()
  if (!/^\d+$/.test(t)) return { error: 'A whole number of units, 0 or more.' }
  const n = Number(t)
  if (n > SAFETY_MAX) return { error: `At most ${SAFETY_MAX.toLocaleString('en')} units.` }
  return { qty: n }
}

/** What a buffer does, in the owner's words. Exported for tests. */
export function safetyText(qty: number): string {
  if (qty === 0) return 'No buffer: every channel shows all the stock.'
  return `Daraz and Amazon (and any channel you set to withhold it) see ${qty} ${qty === 1 ? 'unit' : 'units'} less than you have, so your last ${qty === 1 ? 'unit sells' : `${qty} units sell`} where Owletly hears of the order first.`
}

/**
 * NEW-10 (P2g): a product's safety buffer, the last units withheld from slower channels (each connection's "Withhold
 * safety buffers" setting; marketplaces by default). Saving pushes the product to every channel at once.
 */
export function SafetyBufferDialog({ open, onClose, canManage }: { open: boolean; onClose: () => void; canManage: boolean }) {
  const [product, setProduct] = useState<Product | null>(null)
  return (
    <Dialog
      open={open}
      onClose={onClose}
      size="md"
      title="Safety buffers"
      description="Keep the last units of a fast seller off slower channels, so two channels rarely sell the same last unit."
      footer={
        <Button variant="ghost" onClick={onClose}>
          Close
        </Button>
      }
    >
      <div className="flex flex-col gap-4 pb-2">
        <ProductPicker mode="link" label="Product" value={product?.id} onChange={setProduct} />
        {product ? <BufferForm key={product.id} product={product} canManage={canManage} /> : <p className="text-sm text-fg-muted">Pick a product to see or change its buffer.</p>}
      </div>
    </Dialog>
  )
}

function BufferForm({ product, canManage }: { product: Product; canManage: boolean }) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const q = useOwletlyQuery(connectKeys.safetyBuffer(product.id), (c, { signal }) => connect.getSafetyBuffer(c, product.id, { signal }), { staleTime: 10_000 })
  const [draft, setDraft] = useState<string | null>(null)
  const [touched, setTouched] = useState(false)
  const value = draft ?? String(q.data?.safety_qty ?? 0)
  const parsed = parseSafetyQty(value)
  const save = useOwletlyMutation((c, n: number) => connect.setSafetyBuffer(c, product.id, n), {
    onSuccess: (b) => {
      qc.setQueryData(connectKeys.safetyBuffer(product.id), b)
      setDraft(null)
      setTouched(false)
      toast({ tone: 'ok', title: b.safety_qty ? `Buffer of ${b.safety_qty} saved` : 'Buffer removed', description: 'Every channel gets the new stock now.' })
    },
  })
  if (q.isPending) return <SkeletonText lines={2} label="Loading the buffer" />
  if (q.isError) return <ProblemNotice error={q.error} title="The buffer could not be loaded" compact onRetry={() => void q.refetch()} />
  const unchanged = 'qty' in parsed && parsed.qty === q.data.safety_qty

  function submit(e: FormEvent) {
    e.preventDefault()
    setTouched(true)
    if ('error' in parsed || unchanged || save.isPending) return
    save.mutate(parsed.qty)
  }

  return (
    <form onSubmit={submit} noValidate className="flex flex-col gap-3 rounded-lg border border-line bg-surface-2/50 p-3">
      <p className="text-sm font-medium text-fg">
        {product.name} <span className="font-mono text-xs font-normal text-fg-subtle">{product.sku}</span>
      </p>
      <div className="flex flex-wrap items-end gap-2">
        <Field
          label="Units withheld"
          help="0 removes the buffer."
          error={touched && 'error' in parsed ? parsed.error : fieldError(save.error, 'safety_qty')}
          className="w-40"
        >
          <Input inputMode="numeric" value={value} onChange={(e) => setDraft(e.target.value)} onBlur={() => setTouched(true)} disabled={!canManage} />
        </Field>
        <Button type="submit" variant="primary" icon={<ShieldHalf />} loading={save.isPending} disabled={!canManage || unchanged}>
          Save
        </Button>
      </div>
      <p className="text-sm text-fg-muted">{safetyText('qty' in parsed ? parsed.qty : q.data.safety_qty)}</p>
      {q.data.updated_at ? (
        <p className="text-xs text-fg-subtle">
          Last changed <DateTime value={q.data.updated_at} format="relative" />
        </p>
      ) : null}
      {save.error && !fieldError(save.error, 'safety_qty') ? <ProblemNotice error={save.error} title="Not saved" compact /> : null}
    </form>
  )
}
