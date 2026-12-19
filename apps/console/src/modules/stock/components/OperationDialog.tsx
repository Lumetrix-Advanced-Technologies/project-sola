import { useMemo, useState } from 'react'
import { ArrowRight, Plus, Trash2 } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { stock, stockKeys, type Location, type Operation, type OperationInput, type OperationLineInput } from '@owletly/sdk/modules/stock'
import { Button, Dialog, Field, IconButton, Input, Select, Textarea, cn, useToast } from '@owletly/ui'
import { ProductPicker } from './ProductPicker'
import { Segmented } from './bits'
import { ProblemNotice, fieldError } from '../lib/problem'
import { useCatalogIndex, useLocations, useWarehouses } from '../lib/queries'
import { formatQty, parseQtyInput, qtyNumber, sumQty } from '../lib/qty'
import { MoneyInput } from '../../../lib/MoneyInput'
import { amountExample, parseAmount } from '../../../lib/money'
import { useMoneyCurrency } from '../../../lib/useCurrency'

export type OpKind = OperationInput['kind']

const KIND_COPY: Record<OpKind, { label: string; title: string; description: string; done: string }> = {
  adjustment: {
    label: 'Count',
    title: 'Adjust stock',
    description: 'Set what is really on the shelf after a count, or change it by an amount. The difference is recorded as a gain or a loss.',
    done: 'Stock adjusted',
  },
  transfer: { label: 'Transfer', title: 'Transfer stock', description: 'Move units between warehouses or shelves. Nothing is sold or lost.', done: 'Transfer done' },
  write_off: { label: 'Write off', title: 'Write off stock', description: 'Remove damaged, lost or sample units. Recorded as a loss at average cost.', done: 'Written off' },
  receipt: { label: 'Receipt', title: 'Receive stock', description: 'Book units that arrived without a purchase order. The unit cost updates the average cost.', done: 'Stock received' },
}

interface LineDraft {
  key: number
  product_id: string | null
  location_id: string
  to_location_id: string
  mode: 'counted' | 'delta'
  qty: string
  unit_cost: string
}

let seq = 1
function newLine(locationId = '', productId: string | null = null): LineDraft {
  return { key: seq++, product_id: productId, location_id: locationId, to_location_id: '', mode: 'counted', qty: '', unit_cost: '' }
}

/** Stock-holding locations grouped by warehouse, for <select>. */
function LocationSelect({ value, onChange, locations, warehouses, placeholder, id, ...rest }: {
  value: string
  onChange: (v: string) => void
  locations: Location[]
  warehouses: Map<string, { name: string; code: string }>
  placeholder: string
  id?: string
  'aria-label'?: string
  'aria-invalid'?: boolean
}) {
  const groups = new Map<string, Location[]>()
  for (const l of locations) {
    if (l.archived_at || (l.kind !== 'internal' && l.kind !== 'transit')) continue
    const k = l.warehouse_id ?? ''
    groups.set(k, [...(groups.get(k) ?? []), l])
  }
  return (
    <Select id={id} value={value} onChange={(e) => onChange(e.target.value)} placeholder={placeholder} aria-label={rest['aria-label']} aria-invalid={rest['aria-invalid']}>
      {[...groups].map(([wid, locs]) => (
        <optgroup key={wid} label={warehouses.get(wid)?.name ?? 'Other'}>
          {locs
            .sort((a, b) => Number(b.is_primary) - Number(a.is_primary) || a.code.localeCompare(b.code))
            .map((l) => (
              <option key={l.id} value={l.id}>
                {l.code}
                {l.is_primary ? ' (main shelf)' : ''}
              </option>
            ))}
        </optgroup>
      ))}
    </Select>
  )
}

/** On hand / available of one product at one location, for the line preview. */
function useLevel(productId: string | null, locationId: string) {
  const q = useOwletlyQuery(
    stockKeys.quants({ product_id: productId ?? '', location_id: locationId, nonzero: false }),
    (c, { signal }) => stock.listQuants(c, { product_id: productId!, location_id: locationId, nonzero: false }, { signal }),
    { enabled: Boolean(productId && locationId), staleTime: 10_000 },
  )
  const rows = q.data?.data ?? []
  return {
    loading: q.isPending && Boolean(productId && locationId),
    onHand: sumQty(rows.map((r) => r.qty)),
    available: sumQty(rows.map((r) => r.available_qty)),
  }
}

function LinePreview({ kind, line }: { kind: OpKind; line: LineDraft }) {
  const lvl = useLevel(line.product_id, line.location_id)
  if (!line.product_id || !line.location_id) return null
  if (lvl.loading) return <span className="text-xs text-fg-subtle">Checking stock…</span>
  const q = qtyNumber(parseQtyInput(line.qty, { allowNegative: kind === 'adjustment' && line.mode === 'delta', allowZero: kind === 'adjustment' }) ?? 0)
  const after = kind === 'adjustment' ? (line.mode === 'counted' ? q : lvl.onHand + q) : kind === 'receipt' ? lvl.onHand + q : lvl.onHand - q
  const delta = after - lvl.onHand
  const short = (kind === 'transfer' || kind === 'write_off') && q > lvl.available
  return (
    <span className={cn('text-xs', short ? 'font-medium text-down' : 'text-fg-muted')}>
      On hand {formatQty(lvl.onHand)} ({formatQty(lvl.available)} free)
      {line.qty ? (
        <>
          {' '}
          <ArrowRight className="inline size-3" aria-label="becomes" /> {formatQty(after)}
          {delta ? ` (${delta > 0 ? '+' : ''}${formatQty(delta)})` : ''}
        </>
      ) : null}
      {short ? '. More than is free here.' : ''}
    </span>
  )
}

export interface OperationDialogProps {
  kind?: OpKind
  productId?: string | null
  /** Pre-select the warehouse's main shelf. */
  warehouseId?: string | null
  onClose: () => void
  onDone?: (op: Operation) => void
}

export function OperationDialog({ kind: initialKind = 'adjustment', productId = null, warehouseId = null, onClose, onDone }: OperationDialogProps) {
  const toast = useToast()
  const qc = useQueryClient()
  const locations = useLocations()
  const warehouses = useWarehouses()
  const { index } = useCatalogIndex()
  // a receipt's unit cost is in its product's currency (the workspace's until a product is picked), never a fixed taka (BUG-1024)
  const workspaceCurrency = useMoneyCurrency()
  const currencyOf = (productId: string | null) => (productId ? index.byId.get(productId)?.currency?.toUpperCase() : undefined) ?? workspaceCurrency
  const whMap = useMemo(() => new Map(warehouses.list.map((w) => [w.id, { name: w.name, code: w.code }])), [warehouses.list])
  const primaryOf = (wid: string | null | undefined) => locations.list.find((l) => l.warehouse_id === wid && l.is_primary)?.id ?? ''
  const defaultLoc = primaryOf(warehouseId ?? warehouses.defaultWarehouse?.id)
  const [kind, setKind] = useState<OpKind>(initialKind)
  const [lines, setLines] = useState<LineDraft[]>(() => [newLine('', productId)])
  const [ref, setRef] = useState('')
  const [note, setNote] = useState('')
  const [local, setLocal] = useState<Record<string, string>>({})
  const copy = KIND_COPY[kind]

  // locations load after the dialog opens: fill the default shelf into lines that have none yet
  const resolved = lines.map((l) => (l.location_id || !defaultLoc ? l : { ...l, location_id: defaultLoc }))

  function update(key: number, patch: Partial<LineDraft>) {
    setLines((ls) => ls.map((l, i) => (l.key === key ? { ...(resolved[i] ?? l), ...patch } : (resolved[i] ?? l))))
  }

  function build(): OperationInput | null {
    const errs: Record<string, string> = {}
    const out: OperationLineInput[] = []
    resolved.forEach((l, i) => {
      if (!l.product_id) errs[`lines.${i}.product_id`] = 'Pick a product.'
      if (!l.location_id) errs[`lines.${i}.location_id`] = 'Pick a location.'
      const allowNegative = kind === 'adjustment' && l.mode === 'delta'
      const q = parseQtyInput(l.qty, { allowNegative, allowZero: kind === 'adjustment' && l.mode === 'counted' })
      if (q === null) errs[`lines.${i}.qty`] = kind === 'adjustment' && l.mode === 'counted' ? 'Enter the counted quantity (0 or more).' : 'Enter a quantity (up to 4 decimals).'
      if (kind === 'transfer' && !l.to_location_id) errs[`lines.${i}.to_location_id`] = 'Pick where it goes.'
      if (kind === 'transfer' && l.to_location_id && l.to_location_id === l.location_id) errs[`lines.${i}.to_location_id`] = 'Pick a different location.'
      let cost: number | undefined
      if (kind === 'receipt' && l.unit_cost.trim()) {
        const v = parseAmount(l.unit_cost, currencyOf(l.product_id))
        if (v === null) errs[`lines.${i}.unit_cost_minor`] = `Enter the unit cost, ${amountExample(currencyOf(l.product_id), 450)}.`
        else cost = v
      }
      if (!l.product_id || q === null) return
      const line: OperationLineInput = { product_id: l.product_id }
      if (kind === 'transfer') Object.assign(line, { from_location_id: l.location_id, to_location_id: l.to_location_id, qty: q })
      else if (kind === 'adjustment') Object.assign(line, { location_id: l.location_id }, l.mode === 'counted' ? { counted_qty: q } : { qty: q })
      else Object.assign(line, { location_id: l.location_id, qty: q, unit_cost_minor: cost })
      out.push(line)
    })
    setLocal(errs)
    if (Object.keys(errs).length) return null
    return { kind, ref: ref.trim() || undefined, note: note.trim() || undefined, lines: out }
  }

  const save = useOwletlyMutation((c, body: OperationInput) => stock.createOperation(c, body), {
    onSuccess: (op) => {
      toast.toast({ title: copy.done, description: `${op.moves.length} ${op.moves.length === 1 ? 'move' : 'moves'}${op.ref ? `, ref ${op.ref}` : ''}`, tone: 'ok' })
      void qc.invalidateQueries({ queryKey: stockKeys.all })
      onDone?.(op)
      onClose()
    },
  })
  const err = (f: string) => local[f] ?? fieldError(save.error, f)

  function submit() {
    const body = build()
    if (body) save.mutate(body)
  }

  return (
    <Dialog
      open
      onClose={onClose}
      size="lg"
      title={copy.title}
      description={copy.description}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" loading={save.isPending} onClick={submit}>
            {copy.title}
          </Button>
        </>
      }
    >
      <form
        noValidate
        className="flex flex-col gap-4 pb-2"
        onSubmit={(e) => {
          e.preventDefault()
          submit()
        }}
      >
        <Segmented<OpKind>
          label="Kind of move"
          value={kind}
          onChange={setKind}
          options={(['adjustment', 'transfer', 'write_off', 'receipt'] as const).map((k) => ({ value: k, label: KIND_COPY[k].label }))}
        />
        {save.error ? <ProblemNotice error={save.error} compact handledFields={['lines']} /> : null}
        <ol className="flex flex-col gap-3">
          {resolved.map((l, i) => (
            <li key={l.key} className="flex flex-col gap-3 rounded-lg border border-line bg-surface-2/40 p-3">
              <div className="flex items-start gap-2">
                <Field label={`Product${resolved.length > 1 ? ` ${i + 1}` : ''}`} error={err(`lines.${i}.product_id`)} className="min-w-0 flex-1">
                  <ProductPicker value={l.product_id} onChange={(id) => update(l.key, { product_id: id })} />
                </Field>
                {resolved.length > 1 ? (
                  <IconButton aria-label={`Remove line ${i + 1}`} size="sm" className="mt-6" onClick={() => setLines((ls) => ls.filter((x) => x.key !== l.key))}>
                    <Trash2 />
                  </IconButton>
                ) : null}
              </div>
              <div className={cn('grid gap-3', kind === 'transfer' ? 'sm:grid-cols-3' : kind === 'receipt' ? 'sm:grid-cols-3' : 'sm:grid-cols-[1fr_auto_8rem]')}>
                <Field label={kind === 'transfer' ? 'From' : 'Location'} error={err(`lines.${i}.location_id`) ?? err(`lines.${i}.from_location_id`)}>
                  <LocationSelect value={l.location_id} onChange={(v) => update(l.key, { location_id: v })} locations={locations.list} warehouses={whMap} placeholder="Pick a location" />
                </Field>
                {kind === 'transfer' ? (
                  <Field label="To" error={err(`lines.${i}.to_location_id`)}>
                    <LocationSelect value={l.to_location_id} onChange={(v) => update(l.key, { to_location_id: v })} locations={locations.list} warehouses={whMap} placeholder="Pick a location" />
                  </Field>
                ) : null}
                {kind === 'adjustment' ? (
                  <Field label="How">
                    <Segmented<'counted' | 'delta'>
                      label="Adjustment type"
                      value={l.mode}
                      onChange={(v) => update(l.key, { mode: v })}
                      options={[
                        { value: 'counted', label: 'Counted' },
                        { value: 'delta', label: 'Change by' },
                      ]}
                      className="h-8.5 items-center"
                    />
                  </Field>
                ) : null}
                <Field
                  label={kind === 'adjustment' ? (l.mode === 'counted' ? 'Counted' : 'Change (+/−)') : 'Quantity'}
                  error={err(`lines.${i}.qty`) ?? err(`lines.${i}.counted_qty`)}
                >
                  <Input inputMode="decimal" value={l.qty} onChange={(e) => update(l.key, { qty: e.target.value })} placeholder={kind === 'adjustment' && l.mode === 'delta' ? '-2' : '10'} className="tabular-nums" />
                </Field>
                {kind === 'receipt' ? (
                  <Field label="Unit cost" error={err(`lines.${i}.unit_cost_minor`)} help="Optional.">
                    <MoneyInput currency={currencyOf(l.product_id)} value={l.unit_cost} onChange={(e) => update(l.key, { unit_cost: e.target.value })} />
                  </Field>
                ) : null}
              </div>
              <LinePreview kind={kind} line={l} />
            </li>
          ))}
        </ol>
        <div>
          <Button size="sm" variant="ghost" icon={<Plus />} onClick={() => setLines((ls) => [...ls, newLine(defaultLoc)])}>
            Add another product
          </Button>
        </div>
        <div className="grid gap-4 sm:grid-cols-[12rem_1fr]">
          <Field label="Reference" help="Optional, e.g. COUNT-NOV." error={err('ref')}>
            <Input value={ref} onChange={(e) => setRef(e.target.value)} className="font-mono" />
          </Field>
          <Field label="Note" error={err('note')}>
            <Textarea rows={2} value={note} onChange={(e) => setNote(e.target.value)} placeholder={kind === 'write_off' ? 'Water damage in the Mirpur godown' : 'Why this change'} />
          </Field>
        </div>
      </form>
    </Dialog>
  )
}
