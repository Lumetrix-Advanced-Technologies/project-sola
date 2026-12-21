import { useMemo, useState, type FormEvent, type ReactNode } from 'react'
import { useNavigate, useParams, useSearchParams } from 'react-router'
import { ArrowLeft, ChevronDown, ChevronRight, Plus, Trash2 } from 'lucide-react'
import { ProblemError, newIdempotencyKey } from '@owletly/sdk'
import { books, booksKeys, type Invoice, type InvoiceInput, type InvoiceKind, type InvoiceLineKind, type Tax } from '@owletly/sdk/modules/books'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Button, Checkbox, EmptyState, Field, IconButton, Input, Money, Select, SkeletonText, Textarea, cn, useToast } from '@owletly/ui'
import { AccountSelect } from '../components/controls'
import { BackLink, BooksPage, Panel, TOTAL_ROW } from '../components/ui'
import { amountToMinor, minorToInput } from '../lib/amounts'
import { formatBizDate, todayDhaka } from '../lib/dates'
import { lineFigures, parseQty } from '../lib/invoiceMath'
import { INVOICE_KIND, formatRate } from '../lib/labels'
import { NO_PERMISSION, PERM, usePermissions } from '../lib/permissions'
import { ProblemNotice, fieldError } from '../lib/problem'
import { useAccounts, useBooksWritten, useCompany, useTaxes } from '../lib/queries'

interface FormLine {
  key: string
  kind: InvoiceLineKind
  description: string
  sku: string
  qty: string
  price: string
  discount: string
  /** Tax code; "" = no VAT. */
  tax: string
  account: string
  open: boolean
}

let seq = 0
const KEY = () => `il${++seq}`

const LINE_KINDS: { value: InvoiceLineKind; label: string }[] = [
  { value: 'product', label: 'Goods' },
  { value: 'service', label: 'Service' },
  { value: 'delivery', label: 'Delivery charge' },
  { value: 'other', label: 'Other' },
]

const EDITABLE_KINDS: InvoiceKind[] = ['out_invoice', 'in_invoice']

/** New invoice or vendor bill, or edit a draft. */
export function Component() {
  const { id } = useParams()
  const perms = usePermissions()
  const existing = useOwletlyQuery(booksKeys.invoice(id ?? ''), (c, { signal }) => books.getInvoice(c, id!, { signal }), { enabled: Boolean(id) })
  const taxes = useTaxes()
  const back = id ? `/books/invoices/${id}` : '/books/invoices'
  const title = id ? 'Edit draft' : 'New invoice'
  const crumbs = (
    <BackLink to={back}>
      <span className="inline-flex items-center gap-1">
        <ArrowLeft className="size-3.5" aria-hidden="true" />
        {id ? 'Back to the draft' : 'Invoices'}
      </span>
    </BackLink>
  )
  if (!perms.loading && !perms.can(PERM.invoice)) {
    return (
      <BooksPage title={title} crumbs={crumbs}>
        <EmptyState title="Your role cannot create or edit invoices" description={NO_PERMISSION} />
      </BooksPage>
    )
  }
  if (id && existing.isError) {
    return (
      <BooksPage title={title} crumbs={crumbs}>
        <ProblemNotice error={existing.error} title="The draft could not be loaded" onRetry={() => void existing.refetch()} />
      </BooksPage>
    )
  }
  if ((id && !existing.data) || !taxes.data) {
    return (
      <BooksPage title={title} crumbs={crumbs} width="default">
        {taxes.isError ? (
          <ProblemNotice error={taxes.error} title="Taxes could not be loaded" onRetry={() => void taxes.refetch()} />
        ) : (
          <Panel className="p-5">
            <SkeletonText lines={8} />
          </Panel>
        )}
      </BooksPage>
    )
  }
  if (existing.data && existing.data.state !== 'draft') {
    return (
      <BooksPage title={title} crumbs={crumbs}>
        <EmptyState title="Only drafts can be edited" description="This document is posted. Correct it with a credit note instead." />
      </BooksPage>
    )
  }
  return <InvoiceFormBody key={existing.data?.id ?? 'new'} invoice={existing.data ?? null} taxes={taxes.data} crumbs={crumbs} />
}

function InvoiceFormBody({ invoice, taxes, crumbs }: { invoice: Invoice | null; taxes: Tax[]; crumbs: ReactNode }) {
  const navigate = useNavigate()
  const toast = useToast()
  const written = useBooksWritten()
  const company = useCompany()
  const accounts = useAccounts()
  const [sp] = useSearchParams()
  const initialKind = (invoice?.kind ?? (EDITABLE_KINDS.includes(sp.get('kind') as InvoiceKind) ? sp.get('kind') : 'out_invoice')) as InvoiceKind
  const [kind, setKind] = useState<InvoiceKind>(initialKind)
  const scope = INVOICE_KIND[kind].customer ? 'sales' : 'purchase'
  const scopeTaxes = useMemo(() => taxes.filter((t) => t.scope === scope && !t.archived_at), [taxes, scope])
  const defaultTax = (scopeTaxes.find((t) => t.rate_bps === 1500) ?? scopeTaxes[0])?.code ?? ''
  const newLine = (): FormLine => ({
    key: KEY(),
    kind: 'product',
    description: '',
    sku: '',
    qty: '1',
    price: '',
    discount: '',
    tax: defaultTax,
    account: '',
    open: false,
  })

  const [partner, setPartner] = useState(invoice?.partner_name ?? '')
  const [issue, setIssue] = useState(invoice?.issue_date ?? todayDhaka())
  const [due, setDue] = useState(invoice?.due_date ?? '')
  const [ref, setRef] = useState(invoice?.ref ?? '')
  const [notes, setNotes] = useState(invoice?.notes ?? '')
  const [inclusive, setInclusive] = useState(invoice?.tax_inclusive ?? false)
  const [lines, setLines] = useState<FormLine[]>(() =>
    invoice?.lines?.length
      ? invoice.lines.map((l) => ({
          key: KEY(),
          kind: l.kind,
          description: l.description,
          sku: l.sku,
          qty: String(Number(l.qty)),
          price: minorToInput(l.unit_price_minor),
          discount: minorToInput(l.discount_minor),
          tax: l.tax_code,
          account: l.account_code,
          open: false,
        }))
      : [newLine()],
  )
  const [idemKey, setIdemKey] = useState(newIdempotencyKey)
  const [tried, setTried] = useState(false)

  const rateOf = (code: string) => scopeTaxes.find((t) => t.code === code)?.rate_bps ?? taxes.find((t) => t.code === code)?.rate_bps ?? 0
  const computed = lines.map((l) => {
    const q = parseQty(l.qty)
    const p = amountToMinor(l.price)
    const d = l.discount.trim() ? amountToMinor(l.discount) : 0
    const errors: string[] = []
    if (q === null || q === 0n) errors.push('Quantity must be a number above zero.')
    if (p === null) errors.push('Enter a unit price.')
    if (d === null) errors.push('Discount must be an amount.')
    const fig = q && p !== null && d !== null ? lineFigures(q, p, d, rateOf(l.tax), inclusive) : null
    if (fig && fig.total < 0) errors.push('The discount is larger than the line.')
    return { fig, errors, empty: !l.description.trim() && !l.price.trim() }
  })
  const used = computed.filter((c) => !c.empty)
  const totals = used.reduce(
    (s, c) => ({
      net: s.net + (c.fig?.net ?? 0),
      tax: s.tax + (c.fig?.tax ?? 0),
      total: s.total + (c.fig?.total ?? 0),
    }),
    { net: 0, tax: 0, total: 0 },
  )
  const lineErrors = computed.some((c) => !c.empty && c.errors.length > 0)
  const dueBeforeIssue = Boolean(due && issue && due < issue)
  const lock = company.data?.lock_date ?? null
  const issueLocked = Boolean(lock && issue && issue <= lock)
  const valid = used.length > 0 && !lineErrors && !dueBeforeIssue && Boolean(issue)

  const save = useOwletlyMutation(
    (c, post: boolean) => {
      const input: InvoiceInput = {
        kind,
        partner_name: partner.trim() || undefined,
        issue_date: issue,
        due_date: due || undefined,
        tax_inclusive: inclusive,
        ref: ref.trim() || undefined,
        notes: notes.trim() || undefined,
        lines: lines
          .filter((_, i) => !computed[i]!.empty)
          .map((l) => ({
            kind: l.kind,
            description: l.description.trim() || undefined,
            sku: l.sku.trim() || undefined,
            qty: l.qty.trim().replace(/,/g, ''),
            unit_price_minor: amountToMinor(l.price) ?? 0,
            discount_minor: l.discount.trim() ? (amountToMinor(l.discount) ?? 0) : 0,
            tax_code: l.tax,
            account_code: l.account || undefined,
          })),
        post,
      }
      if (invoice) {
        return books.updateInvoice(c, invoice.id, { ...input, post: undefined }).then((saved) => (post ? books.postInvoice(c, saved.id) : saved))
      }
      return books.createInvoice(c, input, { idempotencyKey: idemKey })
    },
    {
      onSuccess: (inv, post) => {
        written()
        toast.toast({
          tone: 'ok',
          title: post ? `Posted ${inv.number ?? ''}` : invoice ? 'Draft saved' : `Draft ${INVOICE_KIND[inv.kind].short.toLowerCase()} saved`,
          description: post ? 'It is in the ledger and waiting for payment.' : 'Post it when it is ready; drafts do not touch the ledger.',
        })
        navigate(`/books/invoices/${inv.id}`)
      },
      onError: (err) => {
        if (err instanceof ProblemError && err.status >= 400 && err.status < 500) setIdemKey(newIdempotencyKey())
      },
    },
  )

  const update = (i: number, patch: Partial<FormLine>) => setLines((ls) => ls.map((l, j) => (j === i ? { ...l, ...patch } : l)))
  const submit = (post: boolean) => (e?: FormEvent) => {
    e?.preventDefault()
    setTried(true)
    if (valid && !save.isPending) save.mutate(post)
  }
  const serverLine = (i: number) => {
    let n = -1
    for (let j = 0; j <= i; j++) if (!computed[j]!.empty) n++
    return computed[i]!.empty ? undefined : fieldError(save.error, `lines[${n}]`)
  }
  const accountTypes = scope === 'sales' ? (['income'] as const) : (['expense', 'asset'] as const)
  const docName = INVOICE_KIND[kind].short.toLowerCase()

  return (
    <BooksPage
      width="default"
      title={invoice ? `Edit draft ${docName}` : `New ${docName}`}
      description={
        scope === 'sales'
          ? 'For wholesale and other sales outside the order flow. Order invoices are made automatically at dispatch.'
          : 'A supplier’s bill. Bills for goods received through Stock arrive here as drafts.'
      }
      crumbs={crumbs}
    >
      <form onSubmit={submit(false)} noValidate className="flex flex-col gap-6">
        {save.error ? <ProblemNotice error={save.error} title={`The ${docName} was not saved`} /> : null}
        <Panel className="grid gap-4 px-5 py-4 sm:grid-cols-2 lg:grid-cols-3">
          <Field label="Document" error={fieldError(save.error, 'kind')}>
            <Select
              value={kind}
              disabled={Boolean(invoice)}
              onChange={(e) => {
                const k = e.target.value as InvoiceKind
                setKind(k)
                const sc = INVOICE_KIND[k].customer ? 'sales' : 'purchase'
                const def =
                  (taxes.filter((t) => t.scope === sc && !t.archived_at).find((t) => t.rate_bps === 1500) ?? taxes.find((t) => t.scope === sc))?.code ?? ''
                setLines((ls) => ls.map((l) => ({ ...l, tax: def, account: '' })))
              }}
              options={EDITABLE_KINDS.map((k) => ({
                value: k,
                label: INVOICE_KIND[k].label,
              }))}
            />
          </Field>
          <Field label={scope === 'sales' ? 'Customer' : 'Supplier'} className="lg:col-span-2" error={fieldError(save.error, 'partner_name')}>
            <Input
              value={partner}
              onChange={(e) => setPartner(e.target.value)}
              autoComplete="off"
              placeholder={scope === 'sales' ? 'Rangdhonu Boutique' : 'Rangpur Panjabi Karkhana'}
            />
          </Field>
          <Field
            label="Issue date"
            required
            error={fieldError(save.error, 'issue_date')}
            help={issueLocked ? `Books are closed through ${formatBizDate(lock)}; posting will be refused.` : undefined}
          >
            <Input type="date" value={issue} onChange={(e) => setIssue(e.target.value)} aria-invalid={issueLocked || undefined} />
          </Field>
          <Field
            label="Due date"
            help="Empty: the usual terms from settings."
            error={dueBeforeIssue ? 'The due date is before the issue date.' : fieldError(save.error, 'due_date')}
          >
            <Input type="date" value={due} min={issue || undefined} onChange={(e) => setDue(e.target.value)} />
          </Field>
          <Field label="Reference" help={scope === 'purchase' ? 'The supplier’s bill number' : 'PO or challan number'} error={fieldError(save.error, 'ref')}>
            <Input value={ref} onChange={(e) => setRef(e.target.value)} autoComplete="off" />
          </Field>
          <div className="sm:col-span-2 lg:col-span-3">
            <Checkbox
              checked={inclusive}
              onChange={(e) => setInclusive(e.target.checked)}
              label="Prices include VAT"
              description="Tick when the prices you type already include VAT (typical for retail prices). Untick to add VAT on top."
            />
          </div>
        </Panel>

        <Panel aria-labelledby="inv-form-lines">
          <div className="border-b border-line px-5 py-3">
            <h2 id="inv-form-lines" className="font-display text-md font-medium text-fg">
              Lines
            </h2>
          </div>
          <div className="hidden grid-cols-[28px_minmax(200px,2fr)_80px_120px_110px_130px_120px_36px] gap-2 border-b border-line bg-surface-2/60 px-5 py-2 text-xs font-medium text-fg-subtle xl:grid">
            <span />
            <span>Description</span>
            <span className="text-right">Qty</span>
            <span className="text-right">Unit price</span>
            <span className="text-right">Discount</span>
            <span>VAT</span>
            <span className="text-right">Line total</span>
            <span className="sr-only">Remove</span>
          </div>
          <ol>
            {lines.map((l, i) => {
              const c = computed[i]!
              const n = i + 1
              const err = (tried || l.price.trim()) && !c.empty ? c.errors[0] : undefined
              const server = serverLine(i)
              return (
                <li key={l.key} className="border-b border-line px-5 py-3 last:border-0">
                  <div className="grid grid-cols-[28px_1fr_1fr] gap-2 xl:grid-cols-[28px_minmax(200px,2fr)_80px_120px_110px_130px_120px_36px] xl:items-center">
                    <IconButton
                      size="sm"
                      aria-label={`${l.open ? 'Hide' : 'Show'} line ${n} details`}
                      aria-expanded={l.open}
                      onClick={() => update(i, { open: !l.open })}
                      className="row-span-1"
                    >
                      {l.open ? <ChevronDown /> : <ChevronRight />}
                    </IconButton>
                    <Input
                      aria-label={`Line ${n} description`}
                      className="col-span-2 xl:col-span-1"
                      value={l.description}
                      onChange={(e) => update(i, { description: e.target.value })}
                      placeholder="Cotton panjabi, winter range"
                    />
                    <Input
                      aria-label={`Line ${n} quantity`}
                      inputMode="decimal"
                      className="col-start-2 text-right tabular-nums xl:col-start-auto"
                      value={l.qty}
                      onChange={(e) => update(i, { qty: e.target.value })}
                    />
                    <Input
                      aria-label={`Line ${n} unit price`}
                      inputMode="decimal"
                      className="text-right tabular-nums"
                      value={l.price}
                      onChange={(e) => update(i, { price: e.target.value })}
                      placeholder="Price"
                    />
                    <Input
                      aria-label={`Line ${n} discount`}
                      inputMode="decimal"
                      className="col-start-2 text-right tabular-nums xl:col-start-auto"
                      value={l.discount}
                      onChange={(e) => update(i, { discount: e.target.value })}
                      placeholder="Discount"
                    />
                    <Select aria-label={`Line ${n} VAT`} value={l.tax} onChange={(e) => update(i, { tax: e.target.value })}>
                      {scopeTaxes.map((t) => (
                        <option key={t.code} value={t.code}>
                          {t.rate_bps ? formatRate(t.rate_bps) : t.name} ({t.code})
                        </option>
                      ))}
                      <option value="">No VAT</option>
                    </Select>
                    <span className="col-start-2 self-center text-right xl:col-start-auto">
                      {c.fig ? <Money minor={c.fig.total} className="font-medium" /> : <span className="text-fg-faint">—</span>}
                    </span>
                    <div className="flex justify-end">
                      <IconButton aria-label={`Remove line ${n}`} disabled={lines.length <= 1} onClick={() => setLines((ls) => ls.filter((_, j) => j !== i))}>
                        <Trash2 />
                      </IconButton>
                    </div>
                  </div>
                  {l.open ? (
                    <div className="mt-2 grid gap-2 sm:grid-cols-3 xl:ml-[36px]">
                      <Field label="Kind">
                        <Select
                          size="sm"
                          value={l.kind}
                          onChange={(e) =>
                            update(i, {
                              kind: e.target.value as InvoiceLineKind,
                            })
                          }
                          options={LINE_KINDS}
                        />
                      </Field>
                      <Field label="SKU">
                        <Input size="sm" value={l.sku} onChange={(e) => update(i, { sku: e.target.value })} className="font-mono" />
                      </Field>
                      <Field label={scope === 'sales' ? 'Income account' : 'Expense or asset account'} help="Empty: the usual account for the kind.">
                        <AccountSelect
                          size="sm"
                          accounts={accounts.data}
                          by="code"
                          types={[...accountTypes]}
                          value={l.account}
                          onValueChange={(v) => update(i, { account: v })}
                          placeholder="Default"
                        />
                      </Field>
                    </div>
                  ) : null}
                  {err || server ? (
                    <p role="alert" className="mt-1.5 text-xs font-medium text-down xl:ml-[36px]">
                      Line {n}: {server ?? err}
                    </p>
                  ) : null}
                </li>
              )
            })}
          </ol>
          <div className="flex flex-wrap items-start justify-between gap-4 border-t border-line px-5 py-3">
            <Button variant="ghost" icon={<Plus />} onClick={() => setLines((ls) => [...ls, newLine()])}>
              Add line
            </Button>
            <table className="text-sm">
              <caption className="sr-only">Totals preview</caption>
              <tbody>
                <tr>
                  <th scope="row" className="py-1 pr-6 text-left font-normal text-fg-muted">
                    {inclusive ? 'Net of VAT' : 'Subtotal'}
                  </th>
                  <td className="py-1 text-right">
                    <Money minor={totals.net} />
                  </td>
                </tr>
                <tr>
                  <th scope="row" className="py-1 pr-6 text-left font-normal text-fg-muted">
                    VAT
                  </th>
                  <td className="py-1 text-right">
                    <Money minor={totals.tax} />
                  </td>
                </tr>
                <tr className={TOTAL_ROW}>
                  <th scope="row" className="py-1.5 pr-6 text-left">
                    Total
                  </th>
                  <td className="py-1.5 text-right">
                    <Money minor={totals.total} />
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
        </Panel>

        <Field label="Notes" help="Printed on the document." error={fieldError(save.error, 'notes')}>
          <Textarea rows={3} value={notes} onChange={(e) => setNotes(e.target.value)} />
        </Field>

        <div className={cn('flex flex-wrap items-center justify-end gap-2 border-t border-line pt-4')}>
          {tried && !valid ? (
            <p className="mr-auto text-sm text-down">{used.length === 0 ? 'Add at least one line with a price.' : 'Fix the marked lines first.'}</p>
          ) : null}
          <Button variant="ghost" onClick={() => navigate(invoice ? `/books/invoices/${invoice.id}` : '/books/invoices')} disabled={save.isPending}>
            Cancel
          </Button>
          <Button variant="secondary" type="submit" loading={save.isPending && save.variables === false} disabled={save.isPending}>
            Save draft
          </Button>
          <Button variant="primary" onClick={() => submit(true)()} loading={save.isPending && save.variables === true} disabled={save.isPending}>
            Save and post
          </Button>
        </div>
      </form>
    </BooksPage>
  )
}
