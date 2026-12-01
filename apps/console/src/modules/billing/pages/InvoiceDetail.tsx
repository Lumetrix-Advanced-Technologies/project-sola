import { Link, useParams } from 'react-router'
import { ArrowLeft, Link2 } from 'lucide-react'
import { useSolaMutation, useSolaQuery } from '@sola/sdk/react'
import { billing, billingKeys, type Invoice } from '@sola/sdk/modules/billing'
import { Button, Money, Skeleton, Wordmark, copyText, useToast } from '@sola/ui'
import { BillingPage, InvoiceStatusPill } from '../components/bits'
import { PayButton } from '../components/PayButton'
import { INVOICE_KIND, RAIL_TEXT, billedBy } from '../lib/labels'
import { goTo } from '../lib/queries'
import { canManageBilling, canReadBilling, useWorkspace } from '../../payments/lib/access'
import { ProblemNotice, problemMessage } from '../../payments/lib/problem'
import { formatWhen } from '../../payments/lib/time'

/** One Sola invoice as a document: issuer, workspace, period, lines, total, payment. Open invoices can be paid. */
export function Component() {
  const { invoiceId = '' } = useParams()
  const ws = useWorkspace()
  const allowed = canReadBilling(ws.roles, ws.me?.permissions)
  const owner = canManageBilling(ws.roles, ws.me?.permissions)
  const q = useSolaQuery(billingKeys.invoice(invoiceId), (c, { signal }) => billing.getInvoice(c, invoiceId, { signal }), { enabled: allowed })
  const { toast } = useToast()
  const pay = useSolaMutation((c) => billing.payInvoice(c, invoiceId), {
    onSuccess: (r) => (r.next_action.type === 'redirect' && r.next_action.url ? goTo(r.next_action.url) : void q.refetch()),
    onError: (e) => toast({ tone: 'down', title: 'Could not open the payment page', description: problemMessage(e) }),
  })
  const inv = q.data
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
            <span className="text-sm text-fg-subtle">{INVOICE_KIND[inv.kind] ?? inv.kind}</span>
          </>
        ) : null
      }
      actions={
        inv && inv.status === 'open' ? (
          <>
            {inv.pay_url ? (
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
            <PayButton invoice={inv} owner={owner} rail={inv.rail} loading={pay.isPending} onPay={() => (owner ? pay.mutate() : inv.pay_url && goTo(inv.pay_url))} />
          </>
        ) : null
      }
    >
      {q.error ? <ProblemNotice error={q.error} onRetry={() => void q.refetch()} /> : null}
      {q.isPending && allowed ? <Skeleton className="h-96 w-full rounded-xl" /> : null}
      {inv ? <InvoiceDocument inv={inv} workspace={ws.me?.tenant?.name} timeZone={ws.timeZone} /> : null}
    </BillingPage>
  )
}

function InvoiceDocument({ inv, workspace, timeZone }: { inv: Invoice; workspace?: string; timeZone: string }) {
  const fmt = (iso: string) => formatWhen(iso, 'date', timeZone)
  const issuer = inv.legal_issuer
  return (
    <article aria-label={`Invoice ${inv.number}`} className="rounded-xl border border-line bg-surface px-5 py-6 sm:px-8 sm:py-8">
      <header className="flex flex-wrap items-start justify-between gap-6">
        <div className="min-w-0 text-sm">
          <Wordmark size="md" className="text-fg" />
          <p className="mt-3 font-medium text-fg">{billedBy(issuer.name)}</p>
          {issuer.address ? <p className="text-fg-muted">{issuer.address}</p> : null}
          {issuer.tax_id ? <p className="text-fg-muted">Tax ID {issuer.tax_id}</p> : null}
        </div>
        <dl className="grid grid-cols-[auto_auto] gap-x-4 gap-y-1 text-sm">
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
      </header>

      <div className="mt-8 grid gap-4 text-sm sm:grid-cols-2">
        <div>
          <p className="text-fg-subtle">Billed to</p>
          <p className="font-medium text-fg">{workspace ?? 'This workspace'}</p>
        </div>
        <div>
          <p className="text-fg-subtle">Service period</p>
          <p className="text-fg">
            {fmt(inv.period_start)} to {fmt(inv.period_end)}
          </p>
        </div>
      </div>

      <div className="sola-scroll relative mt-8 overflow-x-auto">
        <table className="w-full min-w-[420px] border-collapse text-sm">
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
                Unit price
              </th>
              <th scope="col" className="py-2 text-right font-medium">
                Amount
              </th>
            </tr>
          </thead>
          <tbody>
            {inv.lines.map((l, i) => (
              <tr key={i} className="border-b border-line">
                <td className="py-3 pr-4 text-fg">{l.description}</td>
                <td className="py-3 pr-4 text-right tabular-nums text-fg-muted">{l.quantity}</td>
                <td className="py-3 pr-4 text-right">
                  <Money minor={l.unit_amount_minor} currency={inv.currency} fraction="auto" className="text-fg-muted" />
                </td>
                <td className="py-3 text-right">
                  <Money minor={l.amount_minor} currency={inv.currency} fraction="auto" className="text-fg" />
                </td>
              </tr>
            ))}
          </tbody>
          <tfoot>
            <tr>
              <th scope="row" colSpan={3} className="pt-4 pr-4 text-right font-medium text-fg">
                Total ({inv.currency})
              </th>
              <td className="pt-4 text-right">
                <Money minor={inv.amount_minor} currency={inv.currency} className="font-display text-lg font-semibold text-fg" />
              </td>
            </tr>
          </tfoot>
        </table>
      </div>

      <footer className="mt-8 border-t border-line pt-4 text-sm text-fg-muted">
        <p>
          {inv.status === 'paid' ? 'Paid' : 'Payable'} by {RAIL_TEXT[inv.rail]?.short ?? inv.rail}
          {inv.kind === 'provider' ? ', collected automatically by Stripe' : ''}.
        </p>
        {inv.payment_ref ? (
          <p className="mt-1">
            Payment reference <span className="break-all font-mono text-xs text-fg">{inv.payment_ref.replace(/^manual:/, '')}</span>
          </p>
        ) : null}
        {inv.void_reason ? <p className="mt-1">Voided: {inv.void_reason}</p> : null}
      </footer>
    </article>
  )
}
