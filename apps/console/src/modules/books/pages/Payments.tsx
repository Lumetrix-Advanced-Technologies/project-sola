import { useState } from 'react'
import { Link } from 'react-router'
import { ArrowDownLeft, ArrowUpRight, Ban, Link2, Plus, Search, Undo2, X } from 'lucide-react'
import { ProblemError, newIdempotencyKey } from '@owletly/sdk'
import { books, booksKeys, type Invoice, type Payment, type PaymentDirection, type PaymentListParams, type PaymentMethod } from '@owletly/sdk/modules/books'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import {
  Button,
  DataTable,
  DateTime,
  Drawer,
  EmptyState,
  Field,
  FormDialog,
  Input,
  KeyValue,
  Money,
  Select,
  SelectField,
  Skeleton,
  TextField,
  TextareaField,
  cn,
  productOf,
  useToast,
  type Column,
} from '@owletly/ui'
import { pagingProps } from '@owletly/ui/query'
import { DateRange, FilterCell } from '../components/controls'
import { BooksPage, DocNumber, GatedButton, Note, SectionTitle } from '../components/ui'
import { amountToMinor, minorToInput } from '../lib/amounts'
import { formatBizDate, isDateString, todayDhaka } from '../lib/dates'
import { useDebounced, useFilterParams, useSearchBox } from '../../../lib/hooks'
import { DIRECTION, PAYMENT_METHOD, PAYMENT_METHODS } from '../lib/labels'
import { PERM, usePermissions } from '../lib/permissions'
import { ProblemNotice, fieldError } from '../lib/problem'
import { useAccountIndex, useBooksWritten, useCursorList } from '../lib/queries'

/** Where a payment came from, in the names merchants see (owletly product + feature, never a module id). */
const SOURCE_LABEL: Record<string, string> = {
  sales: 'Sales (owlKEEPER)',
  checkout: 'Checkout links (owlKEEPER)',
  live: 'owlLIVE',
  payments: 'Payments',
  shield: 'Order risk (owlERP)',
  billing: 'Plan & billing',
}

function sourceLabel(module: string): string {
  return SOURCE_LABEL[module] ?? productOf(module).name
}

/** Money in and out: customer payments, COD collections, advances, refunds and supplier payments. */
export function Component() {
  const perms = usePermissions()
  const [params, setParams] = useFilterParams()
  const search = useSearchBox('q')
  const method = (PAYMENT_METHODS as string[]).includes(params.get('method') ?? '') ? (params.get('method') as PaymentMethod) : ''
  const direction = (['inbound', 'outbound'].includes(params.get('direction') ?? '') ? params.get('direction') : '') as PaymentDirection | ''
  const from = params.get('from') ?? ''
  const to = params.get('to') ?? ''
  const openId = params.get('id')
  const [recording, setRecording] = useState(false)

  const query: PaymentListParams = {
    limit: 50,
    ...(method ? { method } : {}),
    ...(direction ? { direction } : {}),
    ...(isDateString(from) ? { from } : {}),
    ...(isDateString(to) ? { to } : {}),
    ...(search.committed ? { q: search.committed } : {}),
  }
  const list = useCursorList(booksKeys.payments(query), (c, cursor, signal) => books.listPayments(c, { ...query, cursor }, { signal }))
  const filtered = Boolean(method || direction || from || to || search.committed)

  const columns: Column<Payment>[] = [
    {
      id: 'date',
      header: 'Date',
      cell: (p) => <span className="whitespace-nowrap">{formatBizDate(p.date)}</span>,
      width: 116,
    },
    {
      id: 'number',
      header: 'Number',
      cell: (p) => <DocNumber value={p.number} />,
      width: 168,
    },
    {
      id: 'partner',
      header: 'From or to',
      cell: (p) => (
        <span className="block min-w-0">
          <span className="line-clamp-1 text-fg">{p.partner_name || <span className="text-fg-subtle">No name</span>}</span>
          <span className="block truncate font-mono text-xs text-fg-subtle">{p.ref || p.memo}</span>
        </span>
      ),
    },
    {
      id: 'method',
      header: 'Method',
      hideOnMobile: true,
      width: 150,
      cell: (p) => (
        <span className="inline-flex items-center gap-1.5 whitespace-nowrap text-fg-muted">
          {p.direction === 'inbound' ? (
            <ArrowDownLeft className="size-3.5 text-ok" aria-label="Money in" />
          ) : (
            <ArrowUpRight className="size-3.5 text-fg-subtle" aria-label="Money out" />
          )}
          {PAYMENT_METHOD[p.method] ?? p.method}
        </span>
      ),
    },
    {
      id: 'amount',
      header: 'Amount',
      align: 'right',
      width: 140,
      cell: (p) => (
        <span className={cn('block', p.state === 'cancelled' && 'text-fg-subtle line-through')}>
          <Money minor={p.direction === 'outbound' ? -p.amount_minor : p.amount_minor} currency={p.currency} signDisplay="always" />
        </span>
      ),
    },
    {
      id: 'unapplied',
      header: 'Not applied',
      align: 'right',
      width: 130,
      hideOnMobile: true,
      cell: (p) =>
        p.amount_unapplied_minor > 0 && p.state === 'posted' ? (
          <Money minor={p.amount_unapplied_minor} currency={p.currency} />
        ) : (
          <span className="text-fg-faint">—</span>
        ),
    },
  ]

  return (
    <BooksPage
      title="Payments"
      description="Every taka in and out: bKash and Nagad receipts, courier COD collections, bank transfers, advances and supplier payments. A payment without an invoice is held as a customer advance until it is applied."
      actions={
        perms.can(PERM.payment) ? (
          <Button variant="primary" icon={<Plus />} onClick={() => setRecording(true)}>
            Record payment
          </Button>
        ) : null
      }
    >
      <div className="mb-4 flex flex-wrap items-end gap-2">
        <FilterCell id="pay-q" label="Search" className="min-w-[16rem] flex-1 basis-60">
          <Input
            id="pay-q"
            type="search"
            value={search.value}
            onChange={(e) => search.setValue(e.target.value)}
            placeholder="Number, name, TrxID or tracking reference"
            leading={<Search />}
            autoComplete="off"
            spellCheck={false}
          />
        </FilterCell>
        <FilterCell id="pay-method" label="Method" className="w-full min-[480px]:w-auto">
          <Select
            id="pay-method"
            value={method}
            onChange={(e) => setParams({ method: e.target.value })}
            className="min-[480px]:w-40"
            options={[
              { value: '', label: 'Any method' },
              ...PAYMENT_METHODS.map((m) => ({
                value: m,
                label: PAYMENT_METHOD[m],
              })),
            ]}
          />
        </FilterCell>
        <FilterCell id="pay-dir" label="Direction" className="w-full min-[480px]:w-auto">
          <Select
            id="pay-dir"
            value={direction}
            onChange={(e) => setParams({ direction: e.target.value })}
            className="min-[480px]:w-36"
            options={[
              { value: '', label: 'In and out' },
              { value: 'inbound', label: DIRECTION.inbound },
              { value: 'outbound', label: DIRECTION.outbound },
            ]}
          />
        </FilterCell>
        <DateRange idPrefix="pay" allowEmpty from={from} to={to} onChange={(f, t) => setParams({ from: f, to: t })} />
        {filtered ? (
          <Button
            variant="ghost"
            icon={<X />}
            onClick={() => {
              search.setValue('')
              setParams({ method: '', direction: '', from: '', to: '', q: '' })
            }}
          >
            Clear filters
          </Button>
        ) : null}
      </div>

      {list.isError ? (
        <ProblemNotice error={list.error} title="Payments could not be loaded" onRetry={list.refetch} />
      ) : (
        <DataTable
          columns={columns}
          rows={list.rows}
          loading={list.isPending}
          getRowId={(p) => p.id}
          selectedId={openId ?? undefined}
          onRowClick={(p) => setParams({ id: p.id })}
          {...pagingProps(list)}
          caption="Payments"
          empty={
            filtered ? (
              <EmptyState size="sm" title="No payments match these filters" />
            ) : (
              <EmptyState size="sm" title="No payments yet" description="bKash, Nagad and COD collections appear here as orders are paid and delivered." />
            )
          }
        />
      )}

      {openId ? <PaymentDrawer id={openId} onClose={() => setParams({ id: '' })} /> : null}
      {recording ? <RecordPaymentDialog onClose={() => setRecording(false)} onRecorded={(p) => setParams({ id: p.id })} /> : null}
    </BooksPage>
  )
}

function PaymentDrawer({ id, onClose }: { id: string; onClose: () => void }) {
  const perms = usePermissions()
  const index = useAccountIndex()
  const q = useOwletlyQuery(booksKeys.payment(id), (c, { signal }) => books.getPayment(c, id, { signal }))
  const [modal, setModal] = useState<'apply' | 'refund' | 'cancel' | null>(null)
  const p = q.data
  const acct = (aid: string | undefined) => {
    const a = aid ? index.byId.get(aid) : undefined
    return a ? `${a.code} ${a.name}` : null
  }
  const can = perms.can(PERM.payment)
  const live = p?.state === 'posted'
  return (
    <Drawer
      open
      onClose={onClose}
      width={520}
      title={p ? <span className="font-mono text-base">{p.number}</span> : 'Payment'}
      description={p ? `${DIRECTION[p.direction]} by ${PAYMENT_METHOD[p.method] ?? p.method}${p.partner_name ? `, ${p.partner_name}` : ''}` : undefined}
      footer={
        p && live ? (
          <div className="flex w-full flex-wrap justify-end gap-2">
            {p.direction === 'inbound' && p.amount_unapplied_minor > 0 ? (
              <GatedButton allowed={can} variant="ghost" icon={<Undo2 />} onClick={() => setModal('refund')}>
                Refund
              </GatedButton>
            ) : null}
            {p.amount_refunded_minor === 0 ? (
              <GatedButton allowed={can} variant="ghost" icon={<Ban />} onClick={() => setModal('cancel')}>
                Cancel payment
              </GatedButton>
            ) : null}
            {p.amount_unapplied_minor > 0 ? (
              <GatedButton allowed={can} variant="primary" icon={<Link2 />} onClick={() => setModal('apply')}>
                Apply to an invoice
              </GatedButton>
            ) : null}
          </div>
        ) : undefined
      }
    >
      <div className="px-5 py-5">
        {q.isError ? (
          <ProblemNotice error={q.error} onRetry={() => void q.refetch()} />
        ) : !p ? (
          <div className="flex flex-col gap-3">
            <Skeleton className="h-8 w-40" />
            <Skeleton className="h-4 w-full" />
            <Skeleton className="h-4 w-3/4" />
          </div>
        ) : (
          <div className="flex flex-col gap-6">
            <div>
              <Money
                minor={p.amount_minor}
                currency={p.currency}
                className={cn('font-display text-2xl font-semibold', p.state === 'cancelled' && 'line-through')}
              />
              {p.state === 'cancelled' ? <p className="text-sm font-medium text-fg-muted">Cancelled: its entry was reversed.</p> : null}
            </div>
            <dl className="grid grid-cols-2 gap-3 rounded-md bg-surface-2 px-4 py-3 text-sm sm:grid-cols-4">
              {[
                ['Applied', p.amount_allocated_minor],
                ['Not applied', p.amount_unapplied_minor],
                ['Refunded', p.amount_refunded_minor],
                ['Kept', p.amount_forfeited_minor],
              ].map(([label, v]) => (
                <div key={label as string}>
                  <dt className="text-xs text-fg-subtle">{label}</dt>
                  <dd>
                    <Money minor={v as number} currency={p.currency} className={cn((v as number) === 0 && 'text-fg-faint')} />
                  </dd>
                </div>
              ))}
            </dl>
            {p.amount_unapplied_minor > 0 && p.direction === 'inbound' && live ? (
              <Note>The unapplied part sits in customer advances (2310) until it is applied to an invoice or refunded.</Note>
            ) : null}
            <KeyValue
              items={[
                { label: 'Date', value: formatBizDate(p.date) },
                {
                  label: 'Reference',
                  value: p.ref ? <span className="break-all font-mono text-xs">{p.ref}</span> : null,
                },
                { label: 'Money account', value: acct(p.account_id) },
                { label: 'Against', value: acct(p.counterpart_account_id) },
                {
                  label: 'Journal entry',
                  value: <DocNumber value={p.number} to={`/books/entries/${p.entry_id}`} />,
                },
                {
                  label: 'Order',
                  value: p.order_id ? (
                    <Link to={`/sales/orders/${p.order_id}`} className="underline decoration-line-strong underline-offset-4">
                      Open the order
                    </Link>
                  ) : null,
                },
                { label: 'Note', value: p.memo || null },
                {
                  label: 'Source',
                  value:
                    p.source_module === 'books'
                      ? p.source_ref?.startsWith('order:')
                        ? 'Order flow (automatic)'
                        : 'Recorded in Books'
                      : sourceLabel(p.source_module),
                },
                {
                  label: 'Recorded at',
                  value: <DateTime value={p.created_at} />,
                },
              ]}
            />
            <section aria-labelledby="alloc-title">
              <SectionTitle id="alloc-title" className="mb-2">
                Applied to
              </SectionTitle>
              {(p.allocations ?? []).length === 0 ? (
                <p className="text-sm text-fg-muted">Not applied to any document.</p>
              ) : (
                <ul className="flex flex-col divide-y divide-line">
                  {(p.allocations ?? []).map((a) => (
                    <li key={a.id} className={cn('flex items-baseline justify-between gap-3 py-2 text-sm', a.reversed_at && 'text-fg-subtle line-through')}>
                      <span>
                        <DocNumber value={a.invoice_number ?? 'Invoice'} to={`/books/invoices/${a.invoice_id}`} />
                        <span className="block text-xs text-fg-subtle">
                          <DateTime value={a.allocated_at} format="date" />
                        </span>
                      </span>
                      <Money minor={a.amount_minor} currency={p.currency} />
                    </li>
                  ))}
                </ul>
              )}
            </section>
          </div>
        )}
      </div>
      {p && modal === 'apply' ? <ApplyDialog payment={p} onClose={() => setModal(null)} /> : null}
      {p && modal === 'refund' ? <RefundDialog payment={p} onClose={() => setModal(null)} /> : null}
      {p && modal === 'cancel' ? <CancelPaymentDialog payment={p} onClose={() => setModal(null)} /> : null}
    </Drawer>
  )
}

function ApplyDialog({ payment: p, onClose }: { payment: Payment; onClose: () => void }) {
  const toast = useToast()
  const written = useBooksWritten()
  const kind = p.direction === 'inbound' ? 'out_invoice' : 'in_invoice'
  const [q, setQ] = useState(p.partner_name)
  const [picked, setPicked] = useState<Invoice | null>(null)
  const [amount, setAmount] = useState('')
  const dq = useDebounced(q.trim(), 250)
  const open = useOwletlyQuery(
    booksKeys.invoices({ kind, open: true, q: dq, limit: 20 }),
    (c, { signal }) => books.listInvoices(c, { kind, open: true, q: dq || undefined, limit: 20 }, { signal }),
    {
      staleTime: 10_000,
    },
  )
  const max = picked ? Math.min(picked.amount_due_minor, p.amount_unapplied_minor) : 0
  const minor = amount.trim() ? amountToMinor(amount) : max
  const apply = useOwletlyMutation(
    (c) =>
      books.allocatePayment(c, p.id, {
        invoice_id: picked!.id,
        amount_minor: minor ?? undefined,
      }),
    {
      onSuccess: () => {
        written()
        toast.toast({ tone: 'ok', title: `Applied to ${picked?.number}` })
        onClose()
      },
    },
  )
  const tooMuch = minor !== null && minor > max
  return (
    <FormDialog
      onClose={() => !apply.isPending && onClose()}
      size="lg"
      title="Apply to an invoice"
      description={
        <>
          <Money minor={p.amount_unapplied_minor} currency={p.currency} className="font-medium text-fg" /> of {p.number} is not applied yet.
        </>
      }
      onCancel={onClose}
      form={false}
      submitLabel="Apply payment"
      pending={apply.isPending}
      submitDisabled={!picked || !minor || tooMuch}
      onSubmit={() => apply.mutate()}
    >
      {apply.error ? <ProblemNotice error={apply.error} compact /> : null}
      <TextField label="Find the invoice" type="search" value={q} onChange={(e) => setQ(e.target.value)} leading={<Search />} placeholder="Customer or invoice number" />
      {open.isError ? (
        <ProblemNotice error={open.error} compact />
      ) : (
        <ul className="max-h-72 overflow-y-auto rounded-md border border-line" role="listbox" aria-label="Open invoices">
          {open.isPending ? (
            <li className="p-3">
              <Skeleton className="h-4 w-2/3" />
            </li>
          ) : open.data?.data.length ? (
            open.data.data.map((inv) => (
              <li key={inv.id} role="option" aria-selected={picked?.id === inv.id}>
                <button
                  type="button"
                  onClick={() => {
                    setPicked(inv)
                    setAmount('')
                  }}
                  className={cn(
                    'flex w-full items-baseline justify-between gap-3 border-b border-line px-3 py-2 text-left text-sm outline-none last:border-0 hover:bg-surface-2 focus-visible:bg-surface-2',
                    picked?.id === inv.id && 'bg-product-soft',
                  )}
                >
                  <span className="min-w-0">
                    <DocNumber value={inv.number} />
                    <span className="block truncate text-xs text-fg-subtle">
                      {inv.partner_name}, due {formatBizDate(inv.due_date)}
                    </span>
                  </span>
                  <Money minor={inv.amount_due_minor} currency={inv.currency} />
                </button>
              </li>
            ))
          ) : (
            <li className="p-3 text-sm text-fg-muted">No open invoices match.</li>
          )}
        </ul>
      )}
      {picked ? (
        <TextField
          label="Amount to apply"
          help={`Up to ${minorToInput(max)}`}
          error={tooMuch ? 'More than the invoice or the payment allows.' : fieldError(apply.error, 'amount_minor')}
          inputMode="decimal"
          value={amount}
          placeholder={minorToInput(max)}
          onChange={(e) => setAmount(e.target.value)}
          className="text-right tabular-nums"
        />
      ) : null}
    </FormDialog>
  )
}

function RefundDialog({ payment: p, onClose }: { payment: Payment; onClose: () => void }) {
  const toast = useToast()
  const written = useBooksWritten()
  const [amount, setAmount] = useState(minorToInput(p.amount_unapplied_minor))
  const [reason, setReason] = useState('')
  const [ref, setRef] = useState('')
  const [idemKey] = useState(newIdempotencyKey)
  const minor = amountToMinor(amount)
  const refund = useOwletlyMutation(
    (c) =>
      books.refundPayment(
        c,
        p.id,
        {
          amount_minor: minor ?? undefined,
          reason: reason.trim() || undefined,
          ref: ref.trim() || undefined,
        },
        { idempotencyKey: idemKey },
      ),
    {
      onSuccess: () => {
        written()
        toast.toast({ tone: 'ok', title: 'Refund recorded' })
        onClose()
      },
    },
  )
  const tooMuch = minor !== null && minor > p.amount_unapplied_minor
  return (
    <FormDialog
      onClose={() => !refund.isPending && onClose()}
      title="Refund the unapplied amount"
      description="Records money going back to the customer from the same account. Send the money itself from your bKash, Nagad or bank app."
      onCancel={onClose}
      form={false}
      submitLabel="Record refund"
      pending={refund.isPending}
      submitDisabled={!minor || tooMuch}
      onSubmit={() => refund.mutate()}
    >
      {refund.error ? <ProblemNotice error={refund.error} compact /> : null}
      <TextField label="Amount" error={tooMuch ? 'More than is unapplied.' : fieldError(refund.error, 'amount_minor')} inputMode="decimal" value={amount} onChange={(e) => setAmount(e.target.value)} className="text-right tabular-nums" />
      <TextField label="Reference" help="The TrxID of the money you sent back" value={ref} onChange={(e) => setRef(e.target.value)} className="font-mono text-xs" />
      <TextField label="Reason" value={reason} onChange={(e) => setReason(e.target.value)} placeholder="Order cancelled before dispatch" />
    </FormDialog>
  )
}

function CancelPaymentDialog({ payment: p, onClose }: { payment: Payment; onClose: () => void }) {
  const toast = useToast()
  const written = useBooksWritten()
  const [reason, setReason] = useState('')
  const cancel = useOwletlyMutation((c) => books.cancelPayment(c, p.id, reason.trim()), {
    onSuccess: () => {
      written()
      toast.toast({ tone: 'ok', title: `${p.number} cancelled` })
      onClose()
    },
  })
  return (
    <FormDialog
      onClose={() => !cancel.isPending && onClose()}
      title={`Cancel ${p.number}?`}
      description="Its journal entry is reversed and any invoices it paid become due again. Use this for a payment recorded by mistake, not for a refund. This cannot be undone."
      tone="danger"
      cancelLabel="Keep it"
      onCancel={onClose}
      form={false}
      submitLabel="Cancel payment"
      pending={cancel.isPending}
      submitDisabled={!reason.trim()}
      onSubmit={() => cancel.mutate()}
    >
      {cancel.error ? <ProblemNotice error={cancel.error} compact /> : null}
      <TextareaField label="Reason" required rows={2} value={reason} onChange={(e) => setReason(e.target.value)} placeholder="Recorded twice" />
    </FormDialog>
  )
}

/** A payment not tied to an invoice: an advance, an on-account receipt or a supplier payment. */
function RecordPaymentDialog({ onClose, onRecorded }: { onClose: () => void; onRecorded: (p: Payment) => void }) {
  const toast = useToast()
  const written = useBooksWritten()
  const [direction, setDirection] = useState<PaymentDirection>('inbound')
  const [method, setMethod] = useState<PaymentMethod>('bkash')
  const [amount, setAmount] = useState('')
  const [date, setDate] = useState(todayDhaka())
  const [partner, setPartner] = useState('')
  const [ref, setRef] = useState('')
  const [memo, setMemo] = useState('')
  const [idemKey, setIdemKey] = useState(newIdempotencyKey)
  const minor = amountToMinor(amount)
  const rec = useOwletlyMutation(
    (c) =>
      books.recordPayment(
        c,
        {
          direction,
          method,
          amount_minor: minor ?? 0,
          date,
          partner_name: partner.trim() || undefined,
          ref: ref.trim() || undefined,
          memo: memo.trim() || undefined,
        },
        { idempotencyKey: idemKey },
      ),
    {
      onSuccess: (p) => {
        written()
        toast.toast({ tone: 'ok', title: `Recorded ${p.number}` })
        onClose()
        onRecorded(p)
      },
      onError: (err) => {
        if (err instanceof ProblemError && err.status >= 400 && err.status < 500) setIdemKey(newIdempotencyKey())
      },
    },
  )
  const submit = () => {
    if (minor && !rec.isPending) rec.mutate()
  }
  return (
    <FormDialog
      onClose={() => !rec.isPending && onClose()}
      title="Record a payment"
      description="For money not tied to one invoice yet. To pay a specific invoice or bill, open it and use Register payment."
      onCancel={onClose}
      submitLabel="Record payment"
      pending={rec.isPending}
      submitDisabled={!minor}
      onSubmit={submit}
    >
      {rec.error ? <ProblemNotice error={rec.error} compact /> : null}
      <div className="grid gap-4 sm:grid-cols-2">
        <SelectField
          label="Direction"
          value={direction}
          onChange={(e) => setDirection(e.target.value as PaymentDirection)}
          options={[
            { value: 'inbound', label: 'Money in (customer advance)' },
            { value: 'outbound', label: 'Money out (to a supplier)' },
          ]}
        />
        <Field label="Method" error={fieldError(rec.error, 'method')}>
          <Select
            value={method}
            onChange={(e) => setMethod(e.target.value as PaymentMethod)}
            options={PAYMENT_METHODS.map((m) => ({
              value: m,
              label: PAYMENT_METHOD[m],
            }))}
          />
        </Field>
        <Field label="Amount" required error={amount.trim() && !minor ? 'Enter an amount above zero.' : fieldError(rec.error, 'amount_minor')}>
          <Input inputMode="decimal" value={amount} onChange={(e) => setAmount(e.target.value)} className="text-right tabular-nums" placeholder="1,450" />
        </Field>
        <TextField label="Date" error={fieldError(rec.error, 'date')} type="date" value={date} max={todayDhaka()} onChange={(e) => setDate(e.target.value)} />
        <TextField label={direction === 'inbound' ? 'Customer' : 'Supplier'} error={fieldError(rec.error, 'partner_name')} value={partner} onChange={(e) => setPartner(e.target.value)} />
        <TextField label="Reference" help="TrxID or bank reference" error={fieldError(rec.error, 'ref')} value={ref} onChange={(e) => setRef(e.target.value)} className="font-mono text-xs" spellCheck={false} />
      </div>
      <TextField label="Note" value={memo} onChange={(e) => setMemo(e.target.value)} />
    </FormDialog>
  )
}
