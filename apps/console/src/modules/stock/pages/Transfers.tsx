import { useMemo, useRef, useState } from 'react'
import { useSearchParams } from 'react-router'
import { useInfiniteQuery } from '@tanstack/react-query'
import { ArrowRight, Minus, PackageCheck, Plus, ScanBarcode, Send, Trash2, Truck, X } from 'lucide-react'
import type { ProblemError } from '@owletly/sdk'
import { useOwletlyClient, useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { stock, stockKeys, type Transfer, type TransferCount, type TransferInput, type TransferLine, type TransferListParams, type TransferState } from '@owletly/sdk/modules/stock'
import {
  Badge,
  Button,
  ConfirmDialog,
  DataTable,
  DateTime,
  Dialog,
  EmptyState,
  Field,
  IconButton,
  Input,
  Select,
  Textarea,
  cn,
  useToast,
  type Column,
} from '@owletly/ui'
import { StockPage } from '../components/StockPage'
import { Gate, Segmented, StateBadge } from '../components/bits'
import { BranchSelect, branchLabel } from '../components/BranchSelect'
import { ProductPicker } from '../components/ProductPicker'
import { ProblemNotice, fieldError } from '../lib/problem'
import { PERM, usePermissions } from '../lib/permissions'
import { useBranches, useInvalidateStock } from '../lib/queries'
import { TRANSFER_STATE } from '../lib/labels'
import { formatQty, parseQtyInput, qtyNumber, sumQty } from '../lib/qty'
import { applyScan, countSummary, countsAsSent, difference, differenceText, receiveBody, type Counts } from '../lib/transfers'
import { useBranchFilter, useBranchScope } from '../../../shell/branch'

/**
 * Branch transfers (stock B6, flag `stock.branch_transfers`): goods asked for from one branch into another, through
 * transit. The destination requests and counts the goods in, the source sends them; a short count is written off and a
 * surplus adjusted in at the destination. The receive dialog counts by barcode: a keyboard-wedge scanner types the
 * code and Enter into the scan field and every scan adds one of that product.
 */

type StateFilter = TransferState | 'open' | 'all'

/** The branches this session can act for: every one when unscoped. */
function useAllows() {
  const scope = useBranchScope()
  return (id: string) => !scope.scoped || (scope.ids ?? []).includes(id)
}

function useBranchName() {
  const branches = useBranches({ includeArchived: true })
  return (id: string) => {
    const b = branches.byId.get(id)
    return b ? branchLabel(b) : 'Branch'
  }
}

interface LineDraft {
  key: number
  product_id: string | null
  qty: string
}

function RequestDialog({ onClose, onDone }: { onClose: () => void; onDone: (t: Transfer) => void }) {
  const toast = useToast()
  const branches = useBranches()
  const allows = useAllows()
  const mine = branches.live.filter((b) => allows(b.id))
  const [to, setTo] = useState(() => mine.find((b) => !b.is_default)?.id ?? mine[0]?.id ?? '')
  const [from, setFrom] = useState('')
  const [note, setNote] = useState('')
  const [lines, setLines] = useState<LineDraft[]>([{ key: 1, product_id: null, qty: '1' }])
  const [local, setLocal] = useState<Record<string, string>>({})
  const destination = to || mine[0]?.id || ''
  const source = from || branches.live.find((b) => b.id !== destination)?.id || ''

  const save = useOwletlyMutation<Transfer, TransferInput>((c, body) => stock.createTransfer(c, body), {
    onSuccess: (t) => {
      toast.toast({ title: `Transfer ${t.number} requested`, description: 'The sending branch dispatches it.', tone: 'ok' })
      onDone(t)
    },
  })
  const err = (f: string) => local[f] ?? fieldError(save.error, f)

  function submit() {
    const errs: Record<string, string> = {}
    if (!destination) errs.destination_branch_id = 'Pick the branch the goods go to.'
    if (!source) errs.source_branch_id = 'Pick the branch that sends them.'
    if (source && source === destination) errs.source_branch_id = 'Pick another branch than the destination.'
    const out: TransferInput['lines'] = []
    lines.forEach((l, i) => {
      const q = parseQtyInput(l.qty)
      if (!l.product_id) errs[`lines.${i}.product_id`] = 'Pick a product.'
      else if (lines.findIndex((x) => x.product_id === l.product_id) !== i) errs[`lines.${i}.product_id`] = 'This product is already on the transfer.'
      if (q === null) errs[`lines.${i}.qty`] = 'Enter a quantity above 0.'
      if (l.product_id && q !== null) out.push({ product_id: l.product_id, qty: q })
    })
    setLocal(errs)
    if (Object.keys(errs).length) return
    save.mutate({ source_branch_id: source, destination_branch_id: destination, note: note.trim() || undefined, lines: out })
  }

  return (
    <Dialog
      open
      onClose={onClose}
      size="lg"
      title="Request goods"
      description="Ask another branch for stock. It travels through transit and your branch counts it in on arrival."
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" loading={save.isPending} onClick={submit}>
            Request transfer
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
        {save.error ? <ProblemNotice error={save.error} compact handledFields={['lines', 'source_branch_id', 'destination_branch_id']} /> : null}
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="From" required error={err('source_branch_id')} help="The branch that sends the goods.">
            <Select
              value={source}
              onChange={(e) => setFrom(e.target.value)}
              options={branches.live.filter((b) => b.id !== destination).map((b) => ({ value: b.id, label: branchLabel(b) }))}
            />
          </Field>
          <Field label="To" required error={err('destination_branch_id')} help="Your branch: it counts the goods in.">
            <Select value={destination} onChange={(e) => setTo(e.target.value)} options={mine.map((b) => ({ value: b.id, label: branchLabel(b) }))} />
          </Field>
        </div>
        <ul className="flex flex-col gap-3">
          {lines.map((l, i) => (
            <li key={l.key} className="flex flex-wrap items-end gap-2">
              <Field label={`Product${lines.length > 1 ? ` ${i + 1}` : ''}`} error={err(`lines.${i}.product_id`)} className="min-w-0 flex-1">
                <ProductPicker value={l.product_id} onChange={(id) => setLines((ls) => ls.map((x) => (x.key === l.key ? { ...x, product_id: id } : x)))} />
              </Field>
              <Field label="Quantity" error={err(`lines.${i}.qty`)} className="w-28">
                <Input inputMode="decimal" value={l.qty} onChange={(e) => setLines((ls) => ls.map((x) => (x.key === l.key ? { ...x, qty: e.target.value } : x)))} />
              </Field>
              {lines.length > 1 ? (
                <IconButton aria-label={`Remove line ${i + 1}`} variant="ghost" onClick={() => setLines((ls) => ls.filter((x) => x.key !== l.key))}>
                  <X />
                </IconButton>
              ) : null}
            </li>
          ))}
        </ul>
        <Button
          variant="ghost"
          icon={<Plus />}
          className="self-start"
          onClick={() => setLines((ls) => [...ls, { key: Math.max(...ls.map((x) => x.key)) + 1, product_id: null, qty: '1' }])}
        >
          Add a product
        </Button>
        <Field label="Note" error={err('note')}>
          <Textarea value={note} onChange={(e) => setNote(e.target.value)} rows={2} placeholder="Weekend restock for the Eid rush" />
        </Field>
      </form>
    </Dialog>
  )
}

function LinesTable({ lines, send, onSend }: { lines: TransferLine[]; send?: Record<string, string>; onSend?: (id: string, v: string) => void }) {
  return (
    <div className="relative overflow-x-auto">
      <table className="w-full text-sm">
        <caption className="sr-only">Lines</caption>
        <thead>
          <tr className="border-b border-line text-left text-2xs uppercase tracking-wide text-fg-subtle">
            <th className="py-2 pr-3 font-medium">Product</th>
            <th className="px-3 py-2 text-right font-medium">Asked</th>
            <th className="px-3 py-2 text-right font-medium">Sent</th>
            <th className="px-3 py-2 text-right font-medium">Counted</th>
            <th className="py-2 pl-3 text-right font-medium">Difference</th>
          </tr>
        </thead>
        <tbody>
          {lines.map((l) => {
            const d = l.discrepancy_qty === null ? 0 : qtyNumber(l.discrepancy_qty)
            return (
              <tr key={l.id} className="border-b border-line/60 last:border-0">
                <td className="py-2 pr-3">
                  <span className="block font-medium text-fg">{l.name}</span>
                  <span className="font-mono text-2xs text-fg-subtle">{l.sku}</span>
                </td>
                <td className="px-3 py-2 text-right tabular-nums">{formatQty(l.requested_qty)}</td>
                <td className="px-3 py-2 text-right tabular-nums">
                  {send && onSend ? (
                    <Input
                      aria-label={`Send ${l.name}`}
                      inputMode="decimal"
                      value={send[l.id] ?? ''}
                      onChange={(e) => onSend(l.id, e.target.value)}
                      className="ml-auto w-20 text-right"
                    />
                  ) : l.dispatched_qty === null ? (
                    <span className="text-fg-faint">—</span>
                  ) : (
                    formatQty(l.dispatched_qty)
                  )}
                </td>
                <td className="px-3 py-2 text-right tabular-nums">{l.received_qty === null ? <span className="text-fg-faint">—</span> : formatQty(l.received_qty)}</td>
                <td className={cn('py-2 pl-3 text-right tabular-nums', d < 0 && 'font-medium text-down', d > 0 && 'font-medium text-degraded')}>
                  {l.discrepancy_qty === null ? <span className="text-fg-faint">—</span> : differenceText(d) || 'None'}
                </td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}

/** The destination's count: scan or type, then receive. Exported for its test. */
export function ReceiveDialog({ transfer, onClose, onDone }: { transfer: Transfer; onClose: () => void; onDone: (t: Transfer) => void }) {
  const toast = useToast()
  const sent = transfer.lines.filter((l) => qtyNumber(l.dispatched_qty) > 0)
  const [counts, setCounts] = useState<Counts>({})
  const [scan, setScan] = useState('')
  const [last, setLast] = useState<{ ok: boolean; text: string } | null>(null)
  const scanRef = useRef<HTMLInputElement>(null)
  const summary = countSummary(sent, counts)

  const save = useOwletlyMutation<Transfer, TransferCount[]>((c, lines) => stock.receiveTransfer(c, transfer.id, lines), {
    onSuccess: (t) => {
      const s = summary
      toast.toast({
        title: `Transfer ${t.number} received`,
        description: s.short ? `${formatQty(s.short)} short: written off at this branch.` : s.surplus ? `${formatQty(s.surplus)} extra: added to this branch.` : 'Everything arrived.',
        tone: s.short ? 'degraded' : 'ok',
      })
      onDone(t)
    },
  })

  function onScan() {
    const code = scan.trim()
    if (!code) return
    const r = applyScan(sent, counts, code)
    setCounts(r.counts)
    setLast(r.line ? { ok: true, text: `${r.line.name}: ${formatQty(r.counts[r.line.id])}` } : { ok: false, text: `${code} is not on this transfer.` })
    setScan('')
    scanRef.current?.focus()
  }

  function setCount(id: string, n: number) {
    setCounts((c) => ({ ...c, [id]: Math.max(0, n) }))
  }

  return (
    <Dialog
      open
      onClose={onClose}
      size="lg"
      title={`Receive ${transfer.number}`}
      description="Count what arrived. Scan each item, or type the counts. Anything short is written off at your branch; anything extra is added."
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" icon={<PackageCheck />} loading={save.isPending} onClick={() => save.mutate(receiveBody(sent, counts))}>
            Receive
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-4 pb-2">
        {save.error ? <ProblemNotice error={save.error} compact /> : null}
        <form
          noValidate
          className="flex items-end gap-2"
          onSubmit={(e) => {
            e.preventDefault()
            onScan()
          }}
        >
          <Field label="Scan" help="A barcode or SKU, then Enter. Each scan counts one." className="flex-1">
            <Input ref={scanRef} autoFocus value={scan} onChange={(e) => setScan(e.target.value)} leading={<ScanBarcode aria-hidden="true" />} placeholder="2026000000017" />
          </Field>
          <Button type="submit" variant="secondary">
            Count
          </Button>
        </form>
        <p role="status" aria-live="polite" className={cn('min-h-5 text-sm', last?.ok === false ? 'text-down' : 'text-fg-muted')}>
          {last?.text ?? ''}
        </p>
        <ul className="flex flex-col divide-y divide-line/60 rounded-md border border-line">
          {sent.map((l) => {
            const n = counts[l.id] ?? 0
            const d = difference(l, n)
            return (
              <li key={l.id} className="flex flex-wrap items-center gap-3 px-3 py-2.5">
                <div className="min-w-0 flex-1">
                  <span className="block font-medium text-fg">{l.name}</span>
                  <span className="font-mono text-2xs text-fg-subtle">
                    {l.sku}
                    {l.barcode ? ` · ${l.barcode}` : ''} · sent {formatQty(l.dispatched_qty)}
                  </span>
                </div>
                <div className="flex items-center gap-1">
                  <IconButton aria-label={`One less ${l.name}`} size="sm" variant="ghost" onClick={() => setCount(l.id, n - 1)} disabled={n <= 0}>
                    <Minus />
                  </IconButton>
                  <Input
                    aria-label={`Counted ${l.name}`}
                    inputMode="decimal"
                    value={String(n)}
                    onChange={(e) => {
                      const v = parseQtyInput(e.target.value || '0', { allowZero: true })
                      if (v !== null) setCount(l.id, Number(v))
                    }}
                    className="w-20 text-right"
                  />
                  <IconButton aria-label={`One more ${l.name}`} size="sm" variant="ghost" onClick={() => setCount(l.id, n + 1)}>
                    <Plus />
                  </IconButton>
                </div>
                <span className={cn('w-20 text-right text-sm tabular-nums', d < 0 ? 'font-medium text-down' : d > 0 ? 'font-medium text-degraded' : 'text-ok')}>
                  {differenceText(d) || 'Matches'}
                </span>
              </li>
            )
          })}
        </ul>
        <div className="flex flex-wrap items-center justify-between gap-2 text-sm">
          <Button variant="ghost" size="sm" onClick={() => setCounts(countsAsSent(sent))}>
            Everything arrived
          </Button>
          <span className="text-fg-muted">
            {summary.short ? `${formatQty(summary.short)} short` : 'Nothing short'}
            {summary.surplus ? `, ${formatQty(summary.surplus)} extra` : ''}
          </span>
        </div>
      </div>
    </Dialog>
  )
}

function TransferDialog({ id, initial, onClose }: { id: string; initial?: Transfer; onClose: () => void }) {
  const toast = useToast()
  const perms = usePermissions()
  const allows = useAllows()
  const branchName = useBranchName()
  const invalidate = useInvalidateStock()
  const q = useOwletlyQuery(stockKeys.transfer(id), (c, { signal }) => stock.getTransfer(c, id, { signal }), { initialData: initial, staleTime: 5_000 })
  const t = q.data
  const [send, setSend] = useState<Record<string, string> | null>(null)
  const [receiving, setReceiving] = useState(false)
  const [cancelling, setCancelling] = useState(false)
  const [reason, setReason] = useState('')
  const canMove = perms.can(PERM.move)
  const done = (msg?: string) => {
    void invalidate()
    if (msg) toast.toast({ title: msg, tone: 'ok' })
  }
  const dispatch = useOwletlyMutation<Transfer, TransferCount[] | undefined>((c, lines) => stock.dispatchTransfer(c, id, lines), {
    onSuccess: (x) => {
      setSend(null)
      done(`Transfer ${x.number} is on its way`)
    },
  })
  const cancel = useOwletlyMutation<Transfer, string>((c, r) => stock.cancelTransfer(c, id, r), {
    onSuccess: (x) => done(x.return_operation_id ? `Transfer ${x.number} cancelled: the goods are back` : `Transfer ${x.number} cancelled`),
  })
  if (!t) return null
  const meta = TRANSFER_STATE[t.state]
  const sendDraft = send ?? Object.fromEntries(t.lines.map((l) => [l.id, String(qtyNumber(l.requested_qty))]))
  const canDispatch = canMove && t.state === 'requested' && allows(t.source_branch_id)
  const canReceive = canMove && t.state === 'dispatched' && allows(t.destination_branch_id)
  const canCancel = canMove && (t.state === 'requested' ? allows(t.source_branch_id) || allows(t.destination_branch_id) : t.state === 'dispatched' && allows(t.source_branch_id))

  function dispatchNow() {
    const lines: TransferCount[] = []
    for (const l of t!.lines) {
      const v = parseQtyInput(sendDraft[l.id] ?? '', { allowZero: true })
      if (v === null) return
      lines.push({ line_id: l.id, qty: v })
    }
    dispatch.mutate(lines)
  }

  return (
    <>
      <Dialog
        open={!receiving}
        onClose={onClose}
        size="lg"
        title={`Transfer ${t.number}`}
        description={
          <span className="flex flex-wrap items-center gap-1.5">
            {branchName(t.source_branch_id)} <ArrowRight className="size-3.5" aria-label="to" /> {branchName(t.destination_branch_id)}
          </span>
        }
        footer={
          <>
            {canCancel ? (
              <Button variant="ghost" icon={<Trash2 />} onClick={() => setCancelling(true)} className="mr-auto">
                {t.state === 'dispatched' ? 'Take back' : 'Cancel transfer'}
              </Button>
            ) : null}
            <Button variant="ghost" onClick={onClose}>
              Close
            </Button>
            {canDispatch ? (
              <Button variant="primary" icon={<Send />} loading={dispatch.isPending} onClick={dispatchNow}>
                Dispatch
              </Button>
            ) : null}
            {canReceive ? (
              <Button variant="primary" icon={<PackageCheck />} onClick={() => setReceiving(true)}>
                Receive
              </Button>
            ) : null}
          </>
        }
      >
        <div className="flex flex-col gap-4 pb-2">
          <div className="flex flex-wrap items-center gap-2 text-sm text-fg-muted">
            <StateBadge meta={meta} />
            <span>
              Requested <DateTime value={t.created_at} format="relative" />
            </span>
            {t.dispatched_at ? (
              <span>
                · sent <DateTime value={t.dispatched_at} format="relative" />
              </span>
            ) : null}
            {t.received_at ? (
              <span>
                · received <DateTime value={t.received_at} format="relative" />
              </span>
            ) : null}
          </div>
          {t.note ? <p className="rounded-md bg-surface-2 px-3 py-2 text-sm text-fg-muted">{t.note}</p> : null}
          {t.cancel_reason ? <p className="text-sm text-fg-muted">Cancelled: {t.cancel_reason}</p> : null}
          {dispatch.error ? <ProblemNotice error={dispatch.error} compact /> : null}
          {cancel.error ? <ProblemNotice error={cancel.error} compact /> : null}
          {canDispatch ? <p className="text-sm text-fg-muted">Check what you send: 0 leaves a product behind. The goods wait in transit until the other branch counts them in.</p> : null}
          <LinesTable lines={t.lines} send={canDispatch ? sendDraft : undefined} onSend={(lid, v) => setSend({ ...sendDraft, [lid]: v })} />
        </div>
      </Dialog>
      {receiving ? (
        <ReceiveDialog
          transfer={t}
          onClose={() => setReceiving(false)}
          onDone={() => {
            setReceiving(false)
            done()
          }}
        />
      ) : null}
      <ConfirmDialog
        open={cancelling}
        onClose={() => setCancelling(false)}
        title={t.state === 'dispatched' ? `Take back ${t.number}?` : `Cancel ${t.number}?`}
        description={
          <span className="flex flex-col gap-3">
            <span>{t.state === 'dispatched' ? 'The goods in transit go back into the sending branch.' : 'Nothing has been sent yet, so no stock moves.'}</span>
            <Input aria-label="Reason" value={reason} onChange={(e) => setReason(e.target.value)} placeholder="Reason (optional)" />
          </span>
        }
        confirmLabel={t.state === 'dispatched' ? 'Take back' : 'Cancel transfer'}
        tone="danger"
        onConfirm={async () => {
          await cancel.mutateAsync(reason.trim())
        }}
      />
    </>
  )
}

export function Component() {
  const client = useOwletlyClient()
  const perms = usePermissions()
  const canMove = perms.can(PERM.move)
  const [params, setParams] = useSearchParams()
  const state = (params.get('state') as StateFilter | null) ?? 'open'
  const [branch, setBranch] = useBranchFilter()
  const branchName = useBranchName()
  const branches = useBranches()
  const invalidate = useInvalidateStock()
  const [requesting, setRequesting] = useState(false)
  const [open, setOpen] = useState<Transfer | null>(null)

  const listParams: TransferListParams = { limit: 50, state: state === 'all' || state === 'open' ? undefined : state, branch_id: branch || undefined }
  const list = useInfiniteQuery<Awaited<ReturnType<typeof stock.listTransfers>>, ProblemError>({
    queryKey: stockKeys.transfers(listParams),
    initialPageParam: null as string | null,
    queryFn: ({ pageParam, signal }) => stock.listTransfers(client, { ...listParams, cursor: pageParam as string | null }, { signal }),
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    staleTime: 15_000,
    retry: (n, e) => e.code !== 'feature_disabled' && n < 2,
  })
  const rows = useMemo(() => {
    const all = list.data?.pages.flatMap((p) => p.data) ?? []
    return state === 'open' ? all.filter((t) => t.state === 'requested' || t.state === 'dispatched') : all
  }, [list.data, state])
  const off = list.error?.code === 'feature_disabled'

  const columns: Column<Transfer>[] = [
    { id: 'number', header: 'Number', accessor: (t) => t.number, sortable: true, cell: (t) => <span className="whitespace-nowrap font-mono text-sm font-medium text-fg">{t.number}</span> },
    {
      id: 'route',
      header: 'From → to',
      cell: (t) => (
        <span className="flex min-w-[200px] items-center gap-1.5 text-sm">
          {branchName(t.source_branch_id)} <ArrowRight className="size-3.5 shrink-0 text-fg-subtle" aria-label="to" /> {branchName(t.destination_branch_id)}
        </span>
      ),
    },
    {
      id: 'items',
      header: 'Items',
      align: 'right',
      cell: (t) => {
        const short = t.lines.some((l) => l.discrepancy_qty !== null && qtyNumber(l.discrepancy_qty) < 0)
        return (
          <span className="flex flex-col items-end gap-0.5 whitespace-nowrap">
            <span className="tabular-nums">{formatQty(sumQty(t.lines.map((l) => l.dispatched_qty ?? l.requested_qty)))}</span>
            <span className="text-2xs text-fg-subtle">
              {t.lines.length} {t.lines.length === 1 ? 'product' : 'products'}
              {short ? ', short' : ''}
            </span>
          </span>
        )
      },
    },
    { id: 'state', header: 'State', accessor: (t) => t.state, sortable: true, cell: (t) => <StateBadge meta={TRANSFER_STATE[t.state]} /> },
    { id: 'updated', header: 'Updated', hideOnMobile: true, accessor: (t) => t.updated_at, sortable: true, cell: (t) => <DateTime value={t.updated_at} format="relative" className="whitespace-nowrap text-sm text-fg-muted" /> },
  ]

  return (
    <StockPage
      title="Transfers"
      description="Move stock between branches through transit: a branch asks, the other sends, and the receiving branch counts it in. A short count is written off there."
      actions={
        off ? undefined : (
          <Gate allowed={canMove && branches.multi} loading={perms.loading} reason={branches.multi ? undefined : 'Transfers need a second branch.'}>
            <Button variant="primary" icon={<Truck />} onClick={() => setRequesting(true)}>
              Request goods
            </Button>
          </Gate>
        )
      }
    >
      {off ? (
        <EmptyState
          title="Transfers are turned off"
          description="Branch transfers are in the public beta and open per workspace (flag stock.branch_transfers). Ask Owletly support to switch them on. Until then, move stock with a transfer on Moves."
        />
      ) : (
        <>
          <div className="flex flex-wrap items-center gap-3">
            <Segmented<StateFilter>
              label="State"
              value={state}
              onChange={(v) => {
                const next = new URLSearchParams(params)
                if (v === 'open') next.delete('state')
                else next.set('state', v)
                setParams(next, { replace: true })
              }}
              options={[
                { value: 'open', label: 'Open' },
                { value: 'requested', label: 'Requested' },
                { value: 'dispatched', label: 'In transit' },
                { value: 'received', label: 'Received' },
                { value: 'cancelled', label: 'Cancelled' },
                { value: 'all', label: 'All' },
              ]}
            />
            <BranchSelect value={branch} onChange={setBranch} className="w-56" />
          </div>
          {list.error ? <ProblemNotice error={list.error} onRetry={() => void list.refetch()} /> : null}
          <DataTable
            columns={columns}
            rows={list.isPending ? undefined : rows}
            loading={list.isPending}
            getRowId={(t) => t.id}
            onRowClick={(t) => setOpen(t)}
            density="compact"
            caption="Transfers"
            hasMore={list.hasNextPage}
            onLoadMore={() => void list.fetchNextPage()}
            loadingMore={list.isFetchingNextPage}
            empty={
              <EmptyState
                size="sm"
                title={state === 'open' ? 'Nothing on the way' : 'No transfers here'}
                description="Request goods from another branch when yours runs low. They show here until they are counted in."
              />
            }
          />
          <p className="text-sm text-fg-muted">
            <Badge tone="info" icon={<Truck aria-hidden="true" />}>
              In transit
            </Badge>{' '}
            goods belong to no branch: they are not sellable until counted in.
          </p>
        </>
      )}
      {requesting ? (
        <RequestDialog
          onClose={() => setRequesting(false)}
          onDone={(t) => {
            setRequesting(false)
            void invalidate()
            setOpen(t)
          }}
        />
      ) : null}
      {open ? <TransferDialog key={open.id} id={open.id} initial={open} onClose={() => setOpen(null)} /> : null}
    </StockPage>
  )
}
