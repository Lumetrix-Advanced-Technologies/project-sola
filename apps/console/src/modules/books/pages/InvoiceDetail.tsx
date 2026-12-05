import { useState, type ReactNode } from 'react'
import { Link, useNavigate, useParams } from 'react-router'
import { ArrowLeft, Ban, Banknote, FileCheck2, Pencil, Undo2 } from 'lucide-react'
import { books, booksKeys, type Invoice, type InvoiceLine } from '@owletly/sdk/modules/books'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, ConfirmDialog, DateTime, KeyValue, Money, Skeleton, SkeletonText, buttonClass, cn, useToast } from '@owletly/ui'
import { CancelInvoiceDialog, CreditNoteDialog, RegisterPaymentDialog } from '../components/InvoiceDialogs'
import { TaxDocumentPanel } from '../components/TaxDocumentPanel'
import { BackLink, BooksPage, DocNumber, GatedButton, InvoiceStateBadge, Panel, SectionTitle, TOTAL_ROW } from '../components/ui'
import { daysBetween, formatBizDate, todayDhaka } from '../lib/dates'
import { INVOICE_KIND, createdByLabel, formatRate } from '../lib/labels'
import { PERM, usePermissions } from '../lib/permissions'
import { ProblemNotice, problemMessage } from '../lib/problem'
import { useBooksWritten, useCompany } from '../lib/queries'
import { taxNameFor } from '../lib/tax'

type Modal = 'pay' | 'cancel' | 'credit' | 'post' | null

export function Component() {
  const { id = '' } = useParams()
  const q = useOwletlyQuery(booksKeys.invoice(id), (c, { signal }) => books.getInvoice(c, id, { signal }), { enabled: Boolean(id) })
  const inv = q.data
  const [modal, setModal] = useState<Modal>(null)
  const kind = inv ? INVOICE_KIND[inv.kind] : null
  return (
    <BooksPage
      title={
        inv ? (
          inv.number ? (
            <span className="font-mono text-xl">{inv.number}</span>
          ) : (
            `Draft ${kind!.short.toLowerCase()}`
          )
        ) : q.isError ? (
          'Document'
        ) : (
          <Skeleton className="h-8 w-56" />
        )
      }
      crumbs={
        <BackLink to={inv && inv.kind !== 'out_invoice' ? `/books/invoices?kind=${inv.kind}` : '/books/invoices'}>
          <span className="inline-flex items-center gap-1">
            <ArrowLeft className="size-3.5" aria-hidden="true" />
            {kind?.plural ?? 'Invoices'}
          </span>
        </BackLink>
      }
      description={inv ? `${inv.tax_document?.title && inv.tax_document.title !== kind!.label ? `${inv.tax_document.title}${inv.tax_document.form ? ` (${inv.tax_document.form})` : ''}` : kind!.label} ${inv.partner_name ? `for ${inv.partner_name}` : ''}`.trim() : undefined}
      meta={inv ? <InvoiceStateBadge state={inv.state} kind={inv.kind} /> : null}
      actions={inv ? <Actions invoice={inv} onOpen={setModal} /> : null}
    >
      {q.isError ? (
        <ProblemNotice error={q.error} title="This document could not be loaded" onRetry={() => void q.refetch()} />
      ) : !inv ? (
        <Panel className="p-5">
          <SkeletonText lines={8} />
        </Panel>
      ) : (
        <>
          <InvoiceBody invoice={inv} />
          <Modals invoice={inv} modal={modal} onClose={() => setModal(null)} />
        </>
      )}
    </BooksPage>
  )
}

function Actions({ invoice: inv, onOpen }: { invoice: Invoice; onOpen: (m: Modal) => void }) {
  const perms = usePermissions()
  const canInvoice = perms.can(PERM.invoice)
  const canPay = perms.can(PERM.payment)
  const open = inv.state === 'posted' || inv.state === 'partial'
  const settled = inv.amount_paid_minor > 0 || (inv.allocations ?? []).some((a) => !a.reversed_at)
  const isRefund = inv.kind === 'out_refund' || inv.kind === 'in_refund'
  return (
    <>
      {inv.state === 'draft' ? (
        <>
          {canInvoice ? (
            <Link to={`/books/invoices/${inv.id}/edit`} className={buttonClass({ variant: 'secondary' })}>
              <Pencil aria-hidden="true" />
              Edit draft
            </Link>
          ) : null}
          <GatedButton allowed={canInvoice} variant="primary" icon={<FileCheck2 />} onClick={() => onOpen('post')}>
            Post {INVOICE_KIND[inv.kind].short.toLowerCase()}
          </GatedButton>
        </>
      ) : null}
      {open && inv.amount_due_minor > 0 ? (
        <GatedButton allowed={canPay} variant="primary" icon={<Banknote />} onClick={() => onOpen('pay')}>
          {inv.kind === 'out_refund' ? 'Refund customer' : inv.kind === 'in_invoice' ? 'Pay bill' : 'Register payment'}
        </GatedButton>
      ) : null}
      {!isRefund && ['posted', 'partial', 'paid'].includes(inv.state) ? (
        <GatedButton allowed={canInvoice} variant="secondary" icon={<Undo2 />} onClick={() => onOpen('credit')}>
          {inv.kind === 'in_invoice' ? 'Bill refund' : 'Credit note'}
        </GatedButton>
      ) : null}
      {inv.state === 'draft' || inv.state === 'posted' ? (
        <GatedButton
          allowed={canInvoice && !settled}
          reason={canInvoice && settled ? 'It has payments or credits. Issue a credit note instead.' : undefined}
          variant="ghost"
          icon={<Ban />}
          onClick={() => onOpen('cancel')}
        >
          Cancel
        </GatedButton>
      ) : null}
    </>
  )
}

function Modals({ invoice: inv, modal, onClose }: { invoice: Invoice; modal: Modal; onClose: () => void }) {
  const navigate = useNavigate()
  const toast = useToast()
  const written = useBooksWritten()
  const post = useOwletlyMutation((c) => books.postInvoice(c, inv.id), {
    onSuccess: (p) => {
      written()
      toast.toast({
        tone: 'ok',
        title: `Posted ${p.number}`,
        description: `Journal entry ${p.entry_number ?? ''} is in the ledger.`,
      })
    },
  })
  return (
    <>
      {modal === 'pay' ? <RegisterPaymentDialog invoice={inv} onClose={onClose} /> : null}
      {modal === 'cancel' ? <CancelInvoiceDialog invoice={inv} onClose={onClose} /> : null}
      {modal === 'credit' ? <CreditNoteDialog invoice={inv} onClose={onClose} onCreated={(id) => navigate(`/books/invoices/${id}`)} /> : null}
      <ConfirmDialog
        open={modal === 'post'}
        onClose={onClose}
        title={`Post this ${INVOICE_KIND[inv.kind].short.toLowerCase()}?`}
        description={
          <>
            It gets its number and posts <Money minor={inv.total_minor} currency={inv.currency} className="font-medium text-fg" /> to the ledger, dated{' '}
            {formatBizDate(inv.issue_date)}. Posted documents cannot be edited; corrections are credit notes.
          </>
        }
        confirmLabel={`Post ${INVOICE_KIND[inv.kind].short.toLowerCase()}`}
        onConfirm={async () => {
          try {
            await post.mutateAsync()
          } catch (e) {
            throw new Error(problemMessage(e), { cause: e })
          }
        }}
      />
    </>
  )
}

function InvoiceBody({ invoice: inv }: { invoice: Invoice }) {
  const company = useCompany()
  const lines = inv.lines ?? []
  const today = todayDhaka()
  const late = inv.amount_due_minor > 0 && (inv.state === 'posted' || inv.state === 'partial') && inv.due_date < today
  const taxes = new Map<string, { code: string; rate: number; net: number; tax: number }>()
  for (const l of lines) {
    const k = l.tax_code || 'untaxed'
    const t = taxes.get(k) ?? {
      code: l.tax_code,
      rate: l.tax_rate_bps,
      net: 0,
      tax: 0,
    }
    t.net += l.net_minor
    t.tax += l.tax_minor
    taxes.set(k, t)
  }
  const cur = inv.currency
  const allocations = inv.allocations ?? []
  // VAT in Bangladesh, GST in Australia: the document's own regime names its tax (country-locked).
  const taxName = inv.tax_document?.tax_name || taxNameFor(inv.tax_regime || inv.tax_country)
  const base = company.data?.base_currency ?? 'BDT'
  return (
    <div className="grid gap-8 xl:grid-cols-[minmax(0,1fr)_320px]">
      <div className="flex min-w-0 flex-col gap-6">
        {inv.state === 'cancelled' ? (
          <p className="rounded-md border border-line bg-surface-2 px-4 py-3 text-sm text-fg-muted">
            Cancelled {inv.cancelled_at ? <DateTime value={inv.cancelled_at} format="date" /> : null}
            {inv.cancel_reason ? `: ${inv.cancel_reason}` : ''}. {inv.entry_id ? 'Its journal entry was reversed.' : ''}
          </p>
        ) : null}
        <section aria-labelledby="inv-lines-title">
          <SectionTitle
            id="inv-lines-title"
            className="mb-3"
            aside={<span className="text-xs text-fg-subtle">{inv.tax_inclusive ? `Prices include ${taxName}` : `Prices exclude ${taxName}`}</span>}
          >
            Lines
          </SectionTitle>
          <div className="overflow-hidden rounded-lg border border-line bg-surface">
            <div className="owletly-scroll relative overflow-x-auto">
              <table className="w-full min-w-[560px] border-collapse text-sm">
                <caption className="sr-only">Lines, {taxName} and totals</caption>
                <thead>
                  <tr className="border-b border-line bg-surface-2/60 text-xs text-fg-subtle">
                    <th scope="col" className="h-9 px-4 text-left font-medium">
                      Item
                    </th>
                    <th scope="col" className="h-9 px-3 text-right font-medium">
                      Qty
                    </th>
                    <th scope="col" className="h-9 px-3 text-right font-medium">
                      Unit price
                    </th>
                    <th scope="col" className="h-9 px-3 text-left font-medium">
                      {taxName}
                    </th>
                    <th scope="col" className="h-9 px-3 text-right font-medium">
                      Net
                    </th>
                    <th scope="col" className="h-9 px-4 text-right font-medium">
                      Total
                    </th>
                  </tr>
                </thead>
                <tbody>
                  {lines.map((l) => (
                    <LineRow key={l.id} line={l} currency={cur} />
                  ))}
                </tbody>
                <tfoot className="text-sm">
                  <SumRow label={`Subtotal before ${taxName}`} minor={inv.subtotal_minor} currency={cur} />
                  {inv.discount_minor ? <SumRow label="Discounts given" minor={-inv.discount_minor} currency={cur} muted /> : null}
                  {[...taxes.values()].map((t) => (
                    <SumRow
                      key={t.code || 'untaxed'}
                      label={t.code ? `${taxName} ${formatRate(t.rate)} on ` : `No ${taxName} on `}
                      extra={<Money minor={t.net} currency={cur} />}
                      minor={t.tax}
                      currency={cur}
                      muted
                    />
                  ))}
                  <tr className={TOTAL_ROW}>
                    <th scope="row" colSpan={5} className="px-4 py-2.5 text-right">
                      Total
                    </th>
                    <td className="px-4 py-2.5 text-right">
                      <Money minor={inv.total_minor} currency={cur} />
                    </td>
                  </tr>
                </tfoot>
              </table>
            </div>
          </div>
        </section>
        {inv.notes ? (
          <section>
            <SectionTitle className="mb-1">Notes</SectionTitle>
            <p className="max-w-prose whitespace-pre-line text-sm text-fg-muted">{inv.notes}</p>
          </section>
        ) : null}
      </div>

      <aside className="order-first grid content-start gap-6 md:max-xl:grid-cols-2 xl:order-none">
        <Panel className="px-5 py-4">
          <div className="flex items-baseline justify-between gap-3">
            <p className="text-sm text-fg-muted">{inv.state === 'draft' ? 'Will be due' : 'Still due'}</p>
            {late ? (
              <Badge tone="down" icon={<Ban />}>
                {daysBetween(inv.due_date, today)} days late
              </Badge>
            ) : null}
          </div>
          <Money minor={inv.state === 'draft' ? inv.total_minor : inv.amount_due_minor} currency={cur} className="font-display text-2xl font-semibold" />
          <dl className="mt-3 grid grid-cols-2 gap-3 border-t border-line pt-3 text-sm">
            <div>
              <dt className="text-fg-subtle">Total</dt>
              <dd>
                <Money minor={inv.total_minor} currency={cur} />
              </dd>
            </div>
            <div>
              <dt className="text-fg-subtle">{inv.kind === 'out_refund' || inv.kind === 'in_refund' ? 'Settled' : 'Paid or credited'}</dt>
              <dd>
                <Money minor={inv.amount_paid_minor} currency={cur} />
              </dd>
            </div>
          </dl>
        </Panel>

        <Panel className="px-5 py-4">
          <SectionTitle className="mb-3">Document</SectionTitle>
          <KeyValue
            items={[
              {
                label: INVOICE_KIND[inv.kind].customer ? 'Customer' : 'Supplier',
                value: inv.partner_name || null,
              },
              { label: 'Issued', value: formatBizDate(inv.issue_date) },
              { label: 'Due', value: formatBizDate(inv.due_date) },
              {
                label: 'Order',
                value: inv.order_id ? (
                  <Link
                    to={`/sales/orders/${inv.order_id}`}
                    className="font-mono text-xs underline decoration-line-strong underline-offset-4 hover:decoration-fg"
                  >
                    {inv.order_number || 'Open order'}
                  </Link>
                ) : (
                  inv.order_number || null
                ),
              },
              {
                label: 'Credits',
                value: inv.origin_invoice_id ? (
                  <Link to={`/books/invoices/${inv.origin_invoice_id}`} className="underline decoration-line-strong underline-offset-4 hover:decoration-fg">
                    The original invoice
                  </Link>
                ) : null,
              },
              { label: 'Reference', value: inv.ref || null },
              { label: inv.tax_document?.issuer.registration_label ? `Customer ${inv.tax_document.issuer.registration_label}` : 'Customer tax ID', value: inv.buyer_tax_id || null, mono: true },
              {
                label: 'Journal entry',
                value: inv.entry_id ? <DocNumber value={inv.entry_number ?? 'Open entry'} to={`/books/entries/${inv.entry_id}`} /> : null,
              },
              {
                label: 'Currency',
                value: cur === base ? null : `${cur} at ${inv.fx_rate} ${base}`,
              },
              { label: 'Made by', value: createdByLabel(inv.created_by) },
            ].filter((x) => x.value !== null)}
          />
        </Panel>

        {inv.tax_document ? <TaxDocumentPanel doc={inv.tax_document} currency={cur} partnerName={inv.partner_name} /> : null}

        <Panel className="px-5 py-4" aria-labelledby="settle-title">
          <SectionTitle id="settle-title" className="mb-2">
            Payments and credits
          </SectionTitle>
          {allocations.length === 0 ? (
            <p className="text-sm text-fg-muted">{inv.state === 'draft' ? 'Post the document to take payments.' : 'Nothing settled yet.'}</p>
          ) : (
            <ul className="flex flex-col divide-y divide-line">
              {allocations.map((a) => {
                const isCredit = Boolean(a.credit_note_id) && a.credit_note_id !== inv.id
                const to = a.payment_id
                  ? `/books/payments?id=${a.payment_id}`
                  : isCredit
                    ? `/books/invoices/${a.credit_note_id}`
                    : `/books/invoices/${a.invoice_id}`
                const label = a.payment_id
                  ? (a.payment_number ?? 'Payment')
                  : isCredit
                    ? (a.credit_note_number ?? 'Credit note')
                    : (a.invoice_number ?? 'Invoice')
                return (
                  <li key={a.id} className={cn('flex items-baseline justify-between gap-3 py-2 text-sm', a.reversed_at && 'text-fg-subtle line-through')}>
                    <span className="min-w-0">
                      <DocNumber value={label} to={to} />
                      <span className="block text-xs text-fg-subtle">
                        {a.payment_id ? 'Payment' : isCredit ? 'Credit note' : 'Settles invoice'}, <DateTime value={a.allocated_at} format="date" />
                        {a.reversed_at ? ', undone' : ''}
                      </span>
                    </span>
                    <Money minor={a.amount_minor} currency={cur} />
                  </li>
                )
              })}
            </ul>
          )}
        </Panel>
      </aside>
    </div>
  )
}

function LineRow({ line: l, currency }: { line: InvoiceLine; currency: string }) {
  return (
    <tr className="border-b border-line align-top">
      <td className="px-4 py-2.5">
        <span className="block text-fg">{l.description || l.sku || 'Item'}</span>
        <span className="block text-xs text-fg-subtle">
          {[l.sku && l.description && l.description !== l.sku ? l.sku : '', l.kind === 'delivery' ? 'Delivery' : '', `account ${l.account_code}`].filter(Boolean).join(', ')}
          {l.discount_minor ? (
            <>
              , discount <Money minor={l.discount_minor} currency={currency} />
            </>
          ) : null}
        </span>
      </td>
      <td className="px-3 py-2.5 text-right tabular-nums">{Number(l.qty).toLocaleString('en-IN', { maximumFractionDigits: 4 })}</td>
      <td className="px-3 py-2.5 text-right">
        <Money minor={l.unit_price_minor} currency={currency} />
      </td>
      <td className="whitespace-nowrap px-3 py-2.5 text-fg-muted">{l.tax_code ? `${formatRate(l.tax_rate_bps)}` : 'None'}</td>
      <td className="px-3 py-2.5 text-right">
        <Money minor={l.net_minor} currency={currency} />
      </td>
      <td className="px-4 py-2.5 text-right">
        <Money minor={l.total_minor} currency={currency} />
      </td>
    </tr>
  )
}

function SumRow({ label, minor, currency, muted, extra }: { label: string; minor: number; currency: string; muted?: boolean; extra?: ReactNode }) {
  return (
    <tr className="border-b border-line last:border-0">
      <th scope="row" colSpan={5} className={cn('px-4 py-2 text-right font-normal', muted ? 'text-fg-muted' : 'text-fg')}>
        {label}
        {extra}
      </th>
      <td className="px-4 py-2 text-right">
        <Money minor={minor} currency={currency} />
      </td>
    </tr>
  )
}
