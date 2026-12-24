import { useState } from 'react'
import { Link, useParams } from 'react-router'
import { ArrowLeft, CircleAlert, Download, FileCheck2, Link2 } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { billing, billingKeys, type Invoice } from '@owletly/sdk/modules/billing'
import { Button, Dialog, Field, Input, Money, Skeleton, Wordmark, buttonClass, cn, copyText, useToast } from '@owletly/ui'
import { BillingPage, InvoiceStatusPill } from '../components/bits'
import { PayButton } from '../components/PayButton'
import { INVOICE_KIND, RAIL_TEXT, billedBy } from '../lib/labels'
import { WALLET_LABEL } from '../lib/pay'
import { usePayInvoice, useSubscription } from '../lib/queries'
import { creditNoteSeller, invoiceTax, lineTax, missingText } from '../lib/tax'
import { canManageBilling, canReadBilling, useWorkspace } from '../../payments/lib/access'
import { ProblemNotice } from '../../payments/lib/problem'
import { formatWhen } from '../../payments/lib/time'

/**
 * One owletly invoice as a document: the regime's title (Bangladesh: "Tax Invoice", Mushak-6.3; Australia: "Tax
 * invoice"), the seller (the public issuer line with Lumetrix's legal name, address, registration, ABN and email, and
 * on Bangladesh invoices the collection agent's legal line once recorded; ADR-0028), buyer, period, lines with tax,
 * totals, VAT withheld at source, credit notes (naming the same seller) and payment. Open invoices can be paid
 * (Bangladesh: bKash or Nagad, the payer's choice). A Bangladesh invoice is also downloadable as the NBR Mushak-6.3 PDF
 * (`document_url`, English labels; `document_urls.bn` for the Bangla form), rendered by the server when it was issued.
 */
export function Component() {
  const { invoiceId = '' } = useParams()
  const ws = useWorkspace()
  const allowed = canReadBilling(ws.roles, ws.me?.permissions)
  const owner = canManageBilling(ws.roles, ws.me?.permissions)
  const q = useOwletlyQuery(billingKeys.invoice(invoiceId), (c, { signal }) => billing.getInvoice(c, invoiceId, { signal }), { enabled: allowed })
  const sub = useSubscription(allowed)
  const { toast } = useToast()
  const payer = usePayInvoice(sub.data)
  const [vdsOpen, setVdsOpen] = useState(false)
  const inv = q.data
  const doc = inv ? invoiceTax(inv) : null
  const crumbs = (
    <Link to="/billing/invoices" className="inline-flex items-center gap-1 rounded-sm outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-focus">
      <ArrowLeft className="size-3.5" aria-hidden="true" />
      Invoices
    </Link>
  )

  return (
    <BillingPage
      crumbs={crumbs}
      width="narrow"
      title={inv ? <span className="font-mono text-xl">{inv.number}</span> : q.isPending ? <Skeleton className="h-8 w-56" /> : 'Invoice'}
      meta={
        inv ? (
          <>
            <InvoiceStatusPill status={inv.status} />
            <span className="text-sm text-fg-subtle">
              {doc && !doc.legacy && doc.title !== 'Invoice' ? `${doc.title}${doc.form ? ` (${doc.form})` : ''}, ` : ''}
              {INVOICE_KIND[inv.kind] ?? inv.kind}
            </span>
          </>
        ) : null
      }
      actions={
        inv ? (
          <>
            {inv.document_url ? (
              <>
                <a href={inv.document_url} download className={buttonClass({ variant: 'secondary' })}>
                  <Download className="size-4" aria-hidden="true" />
                  Download PDF
                </a>
                {inv.document_urls?.bn ? (
                  <a href={inv.document_urls.bn} download lang="bn" className={buttonClass({ variant: 'ghost' })} aria-label="Download the Bangla PDF (Mushak-6.3)">
                    বাংলা PDF
                  </a>
                ) : null}
              </>
            ) : null}
            {inv.status === 'open' && inv.pay_url ? (
              <Button
                variant="ghost"
                icon={<Link2 />}
                onClick={async () => {
                  const ok = await copyText(inv.pay_url!)
                  toast(ok ? { tone: 'ok', title: 'Pay link copied', description: 'Anyone with the link can pay this invoice, even if the workspace is suspended.' } : { tone: 'down', title: 'Could not copy the link' })
                }}
              >
                Copy pay link
              </Button>
            ) : null}
            {owner && inv.vds_status === 'pending' ? (
              <Button variant="secondary" icon={<FileCheck2 />} onClick={() => setVdsOpen(true)}>
                Record Mushak-6.6
              </Button>
            ) : null}
            <PayButton invoice={inv} owner={owner} sub={sub.data} pending={payer.pending} onPay={(p) => payer.pay(inv, p)} />
          </>
        ) : null
      }
    >
      {q.error ? <ProblemNotice error={q.error} onRetry={() => void q.refetch()} /> : null}
      {q.isPending && allowed ? <Skeleton className="h-96 w-full rounded-xl" /> : null}
      {inv ? <InvoiceDocument inv={inv} workspace={ws.me?.tenant?.name} timeZone={ws.timeZone} /> : null}
      {inv && vdsOpen ? <VdsDialog invoice={inv} onClose={() => setVdsOpen(false)} /> : null}
    </BillingPage>
  )
}

function InvoiceDocument({ inv, workspace, timeZone }: { inv: Invoice; workspace?: string; timeZone: string }) {
  const fmt = (iso: string) => formatWhen(iso, 'date', timeZone)
  const issuer = inv.legal_issuer
  const t = invoiceTax(inv)
  const cur = inv.currency
  const taxCols = !t.legacy && Boolean(t.taxName)
  const buyerName = t.buyer?.name || workspace || 'This workspace'
  // the seller's registered address from the snapshot (ADR-0028: setting issuer.address_lines, else the rail profile's
  // address at issue), falling back to the legal issuer line of pre-0.2 invoices
  const sellerAddress = inv.tax?.issuer?.address || issuer.address
  return (
    <article aria-label={`${t.title} ${inv.number}`} className="rounded-xl border border-line bg-surface px-5 py-6 sm:px-8 sm:py-8">
      <header className="flex flex-wrap items-start justify-between gap-6">
        <div className="min-w-0 text-sm">
          <Wordmark size="md" className="text-fg" />
          <p className="mt-3 font-medium text-fg">{billedBy(issuer.name)}</p>
          {t.issuerLegalName ? <p className="text-fg">{t.issuerLegalName}</p> : null}
          {sellerAddress ? <p className="text-fg-muted">{sellerAddress}</p> : null}
          {t.issuerId ? (
            <p className="text-fg-muted">
              {t.issuerId.label} <span className="font-mono text-xs text-fg">{t.issuerId.value}</span>
            </p>
          ) : !t.legacy && inv.tax?.tax_invoice ? (
            <p className="text-fg-subtle">{inv.legal_issuer.country === 'BD' ? 'BIN' : inv.legal_issuer.country === 'AU' ? 'ABN' : 'Tax ID'} not yet on record</p>
          ) : null}
          {t.issuerAbn ? (
            <p className="text-fg-muted">
              ABN <span className="font-mono text-xs text-fg">{t.issuerAbn}</span>
            </p>
          ) : null}
          {t.issuerEmail ? <p className="text-fg-muted">{t.issuerEmail}</p> : null}
          {t.collectionAgent ? (
            <p className="mt-2 text-xs leading-5 text-fg-muted">
              {t.collectionAgent.text}
              {t.collectionAgent.address ? <span className="block text-fg-subtle">{t.collectionAgent.address}</span> : null}
            </p>
          ) : null}
        </div>
        <div className="flex flex-col items-end gap-3">
          <div className="text-right">
            <h2 className="font-display text-xl font-semibold text-fg">{t.title}</h2>
            {t.titleLocal || t.form ? (
              <p className="text-sm text-fg-muted">
                {t.titleLocal ? <span lang="bn">{t.titleLocal}</span> : null}
                {t.titleLocal && t.form ? ', ' : ''}
                {t.form ?? ''}
              </p>
            ) : null}
          </div>
          <dl className="grid grid-cols-[auto_auto] gap-x-4 gap-y-1 text-sm">
            <dt className="text-fg-subtle">Number</dt>
            <dd className="text-right font-mono text-xs leading-5 text-fg">{inv.number}</dd>
            <dt className="text-fg-subtle">Issued</dt>
            <dd className="text-right text-fg">{fmt(inv.issued_at)}</dd>
            <dt className="text-fg-subtle">Due</dt>
            <dd className="text-right text-fg">{fmt(inv.due_at)}</dd>
            {inv.paid_at ? (
              <>
                <dt className="text-fg-subtle">Paid</dt>
                <dd className="text-right text-fg">{fmt(inv.paid_at)}</dd>
              </>
            ) : null}
            {inv.voided_at ? (
              <>
                <dt className="text-fg-subtle">Voided</dt>
                <dd className="text-right text-fg">{fmt(inv.voided_at)}</dd>
              </>
            ) : null}
          </dl>
        </div>
      </header>

      <div className="mt-8 grid gap-4 text-sm sm:grid-cols-2">
        <div>
          <p className="text-fg-subtle">Billed to</p>
          <p className="font-medium text-fg">{buyerName}</p>
          {t.buyer?.address ? <p className="text-fg-muted">{t.buyer.address}</p> : null}
          {t.buyer?.id ? (
            <p className="text-fg-muted">
              {t.buyer.idLabel || 'Tax ID'} <span className="font-mono text-xs text-fg">{t.buyer.id}</span>
            </p>
          ) : null}
          {t.buyer?.missing.length ? (
            <p className="mt-1 flex items-start gap-1.5 text-xs text-degraded">
              <CircleAlert className="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
              <span>
                {t.buyer.required ? 'This tax invoice needs' : 'Not on record'}: {missingText(t.buyer.missing)}.{' '}
                <Link to="/billing#tax-details" className="underline underline-offset-4">
                  Add tax details
                </Link>
              </span>
            </p>
          ) : null}
        </div>
        <div>
          <p className="text-fg-subtle">Service period</p>
          <p className="text-fg">
            {fmt(inv.period_start)} to {fmt(inv.period_end)}
          </p>
        </div>
      </div>

      <div className="owletly-scroll relative mt-8 overflow-x-auto">
        <table className={cn('w-full border-collapse text-sm', taxCols ? 'min-w-[560px]' : 'min-w-[420px]')}>
          <caption className="sr-only">Invoice lines</caption>
          <thead>
            <tr className="border-b border-line-strong text-left text-xs text-fg-subtle">
              <th scope="col" className="py-2 pr-4 font-medium">
                Description
              </th>
              <th scope="col" className="py-2 pr-4 text-right font-medium">
                Qty
              </th>
              <th scope="col" className="py-2 pr-4 text-right font-medium">
                Unit price{taxCols ? (t.inclusive ? ` (incl. ${t.taxName})` : ` (excl. ${t.taxName})`) : ''}
              </th>
              {taxCols ? (
                <>
                  <th scope="col" className="py-2 pr-4 text-right font-medium">
                    Value excl. {t.taxName}
                  </th>
                  <th scope="col" className="py-2 pr-4 text-right font-medium">
                    {t.taxName}
                  </th>
                </>
              ) : null}
              <th scope="col" className="py-2 text-right font-medium">
                Amount
              </th>
            </tr>
          </thead>
          <tbody>
            {inv.lines.map((l, i) => {
              const lt = lineTax(l)
              return (
                <tr key={i} className="border-b border-line">
                  <td className="py-3 pr-4 text-fg">{l.description}</td>
                  <td className="py-3 pr-4 text-right tabular-nums text-fg-muted">{l.quantity}</td>
                  <td className="py-3 pr-4 text-right">
                    <Money minor={l.unit_amount_minor} currency={cur} fraction="auto" className="text-fg-muted" />
                  </td>
                  {taxCols ? (
                    <>
                      <td className="py-3 pr-4 text-right">
                        <Money minor={lt.net} currency={cur} className="text-fg-muted" />
                      </td>
                      <td className="py-3 pr-4 text-right">
                        <Money minor={lt.tax} currency={cur} className="text-fg-muted" />
                        {lt.rate ? <span className="block text-xs text-fg-subtle">{lt.rate}</span> : null}
                      </td>
                    </>
                  ) : null}
                  <td className="py-3 text-right">
                    <Money minor={lt.gross} currency={cur} fraction="auto" className="text-fg" />
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </div>

      <dl className="ml-auto mt-4 grid max-w-sm grid-cols-[1fr_auto] gap-x-6 gap-y-1.5 text-sm">
        {taxCols ? (
          <>
            <dt className="text-fg-muted">Value excluding {t.taxName}</dt>
            <dd className="text-right">
              <Money minor={t.net} currency={cur} className="text-fg" />
            </dd>
            <dt className="text-fg-muted">{t.rateText || t.taxName}</dt>
            <dd className="text-right">
              <Money minor={t.tax} currency={cur} className="text-fg" />
            </dd>
          </>
        ) : null}
        <dt className="border-t border-line-strong pt-2 font-medium text-fg">Total ({cur})</dt>
        <dd className="border-t border-line-strong pt-2 text-right">
          <Money minor={t.total} currency={cur} className="font-display text-lg font-semibold text-fg" />
        </dd>
        {t.withheld ? (
          <>
            <dt className="text-fg-muted">VAT deducted at source by you</dt>
            <dd className="text-right">
              <Money minor={-t.withheld} currency={cur} className="text-fg" />
            </dd>
            <dt className="font-medium text-fg">Amount to pay</dt>
            <dd className="text-right">
              <Money minor={t.due} currency={cur} className="font-semibold text-fg" />
            </dd>
          </>
        ) : null}
        {t.refunded ? (
          <>
            <dt className="text-fg-muted">Refunded</dt>
            <dd className="text-right">
              <Money minor={-t.refunded} currency={cur} className="text-fg" />
            </dd>
          </>
        ) : null}
      </dl>

      {t.withheld ? (
        <p className="mt-4 rounded-md bg-surface-2 px-3 py-2 text-sm text-fg-muted">
          {inv.vds_status === 'received'
            ? `Mushak-6.6 certificate ${inv.vds_certificate ?? ''} received${inv.vds_certificate_date ? ` (dated ${fmt(inv.vds_certificate_date)})` : ''}.`
            : 'You deduct the VAT at source and pay it to the government yourself. Send us the Mushak-6.6 certificate once you have it; it is never chased as unpaid.'}
        </p>
      ) : null}

      {inv.credit_notes?.length ? (
        <section aria-labelledby="cn-h" className="mt-6">
          <h3 id="cn-h" className="text-sm font-medium text-fg">
            Credit notes
          </h3>
          <ul className="mt-2 flex flex-col gap-2 text-sm">
            {inv.credit_notes.map((cn) => (
              <li key={cn.id} className="flex flex-wrap items-baseline justify-between gap-2 rounded-md border border-line px-3 py-2">
                <span>
                  <span className="font-mono text-xs text-fg">{cn.number}</span>
                  {cn.tax.form ? <span className="ml-2 text-xs text-fg-subtle">{cn.tax.form}</span> : null}
                  <span className="block text-fg-muted">
                    {fmt(cn.refunded_at)}
                    {cn.reason ? `, ${cn.reason}` : ''}
                  </span>
                  {creditNoteSeller(cn.tax).map((line) => (
                    <span key={line} className="block text-xs text-fg-subtle">
                      {line}
                    </span>
                  ))}
                </span>
                <span className="text-right">
                  <Money minor={-cn.amount_minor} currency={cn.currency} className="font-medium text-fg" />
                  {cn.tax_minor ? (
                    <span className="block text-xs text-fg-subtle">
                      {t.taxName || 'tax'} <Money minor={-cn.tax_minor} currency={cn.currency} />
                    </span>
                  ) : null}
                </span>
              </li>
            ))}
          </ul>
        </section>
      ) : null}

      <footer className="mt-8 flex flex-col gap-1.5 border-t border-line pt-4 text-sm text-fg-muted">
        <p>
          {inv.status === 'paid' ? 'Paid' : 'Payable'} by {paidWith(inv)}
          {inv.kind === 'provider' ? ', collected automatically by Stripe' : ''}.
        </p>
        {inv.payment_ref ? (
          <p>
            Payment reference <span className="break-all font-mono text-xs text-fg">{inv.payment_ref.replace(/^manual:/, '')}</span>
          </p>
        ) : null}
        {inv.void_reason ? <p>Voided: {inv.void_reason}</p> : null}
        {t.notes.map((n) => (
          <p key={n} className="text-xs leading-5 text-fg-subtle">
            {n}
          </p>
        ))}
        {!t.legacy && inv.tax ? (
          <p className="text-xs text-fg-subtle">
            {inv.tax.regime === 'BD_VAT' ? 'Bangladesh VAT' : inv.tax.regime === 'AU_GST' ? 'Australian GST' : inv.tax.regime}
            {inv.tax.code ? `, code ${inv.tax.code}` : ''}. {t.verified ? 'Rate and treatment confirmed by a tax adviser.' : 'Rate and treatment not yet confirmed by a tax adviser.'}
          </p>
        ) : null}
      </footer>
    </article>
  )
}

/** "bKash", "Nagad", "card (Stripe)": the account that collected (or was last offered) the invoice. */
function paidWith(inv: Invoice): string {
  const a = inv.account ?? (inv.provider as string)
  if (a === 'bkash' || a === 'nagad') return WALLET_LABEL[a]
  if (a === 'stripe' || inv.rail === 'stripe') return 'card (Stripe)'
  return RAIL_TEXT[inv.rail]?.short ?? inv.rail
}

/** Record the Mushak-6.6 certificate for VAT the workspace withheld at source (owner). */
function VdsDialog({ invoice, onClose }: { invoice: Invoice; onClose: () => void }) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const [number, setNumber] = useState('')
  const [date, setDate] = useState(() => new Date().toISOString().slice(0, 10))
  const save = useOwletlyMutation((c) => billing.recordVDSCertificate(c, invoice.id, number.trim(), date), {
    onSuccess: (inv) => {
      qc.setQueryData(billingKeys.invoice(invoice.id), inv)
      void qc.invalidateQueries({ queryKey: billingKeys.all })
      toast({ tone: 'ok', title: 'Certificate recorded', description: `Mushak-6.6 ${number.trim()} is on ${invoice.number}.` })
      onClose()
    },
  })
  return (
    <Dialog
      open
      onClose={() => !save.isPending && onClose()}
      title="Record the Mushak-6.6 certificate"
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={save.isPending}>
            Cancel
          </Button>
          <Button variant="primary" loading={save.isPending} disabled={!number.trim() || !date} onClick={() => save.mutate()}>
            Record certificate
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-4 text-sm">
        <p className="text-fg-muted">
          The certificate you issued for the <Money minor={invoice.vds_withheld_minor ?? 0} currency={invoice.currency} /> of VAT you deducted at source on {invoice.number}.
        </p>
        <Field label="Certificate number">
          <Input value={number} onChange={(e) => setNumber(e.target.value)} maxLength={64} autoFocus />
        </Field>
        <Field label="Certificate date">
          <Input type="date" value={date} onChange={(e) => setDate(e.target.value)} />
        </Field>
        {save.error ? <ProblemNotice error={save.error} compact /> : null}
      </div>
    </Dialog>
  )
}
