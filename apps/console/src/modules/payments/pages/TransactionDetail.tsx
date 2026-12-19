import { useState, type ReactNode } from 'react'
import type { PaymentRefund } from '@owletly/sdk/modules/payments'
import { Link, useParams } from 'react-router'
import { ArrowLeft, Ban, RefreshCw, TriangleAlert, Undo2 } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { isOpen, isPaid, payments, paymentsKeys, type AttemptDetail } from '@owletly/sdk/modules/payments'
import { Button, Card, CardBody, CardHeader, ConfirmDialog, Dialog, Field, Input, Money, Skeleton, Tooltip, cn, formatMoney, useToast } from '@owletly/ui'
import { PaymentsPage } from '../components/PaymentsPage'
import { DisputeStatusPill, Fact, ModeBadge, Mono, PaymentStatusPill, RefundStatusPill } from '../components/bits'
import { RefundDialog } from '../components/RefundDialog'
import { NO_PERMISSION, PAYMENTS_PERM, useWorkspace } from '../lib/access'
import { humanize, paymentMethodText, paymentStatusLook, providerLabel, purposeLabel } from '../lib/labels'
import { ProblemNotice, problemMessage } from '../lib/problem'
import { useProviders } from '../lib/queries'
import { buildTimeline, createdByText, type TimelineEntry } from '../lib/timeline'
import { manualRef } from '../lib/refunds'
import { When } from '../lib/time'

/** One payment: what was paid, what happened (timeline), refunds and disputes, and the refund action. */
export function Component() {
  const { attemptId = '' } = useParams()
  const ws = useWorkspace()
  const q = useOwletlyQuery(paymentsKeys.attempt(attemptId), (c, { signal }) => payments.getAttempt(c, attemptId, { signal }), {
    // keep a waiting payment (or a pending refund) fresh while the page is open
    refetchInterval: (query) => {
      const a = query.state.data
      return a && (isOpen(a.status) || a.refunds.some((r) => r.status === 'pending')) ? 10_000 : false
    },
  })
  const a = q.data

  const crumbs = (
    <Link to="/payments/transactions" className="inline-flex items-center gap-1 rounded-sm outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-focus">
      <ArrowLeft className="size-3.5" aria-hidden="true" />
      Transactions
    </Link>
  )

  if (q.isPending) {
    return (
      <PaymentsPage title={<Skeleton className="h-8 w-40" />} crumbs={crumbs} nav={false}>
        <Skeleton className="h-48 w-full" />
        <Skeleton className="h-64 w-full" />
      </PaymentsPage>
    )
  }
  if (q.error || !a) {
    return (
      <PaymentsPage title="Payment" crumbs={crumbs} nav={false}>
        <ProblemNotice error={q.error} onRetry={() => void q.refetch()} />
      </PaymentsPage>
    )
  }
  return <Detail a={a} crumbs={crumbs} timeZone={ws.timeZone} />
}

function Detail({ a, crumbs, timeZone }: { a: AttemptDetail; crumbs: ReactNode; timeZone: string }) {
  const ws = useWorkspace()
  const qc = useQueryClient()
  const { toast } = useToast()
  const providers = useProviders()
  const provider = providers.data?.data.find((p) => p.name === a.provider)
  const [refundOpen, setRefundOpen] = useState(false)
  const [cancelOpen, setCancelOpen] = useState(false)

  const canRefund = ws.can(PAYMENTS_PERM.refund)
  const canManage = ws.can(PAYMENTS_PERM.manage)
  const pendingRefund = a.refunds.some((r) => r.status === 'pending')
  const refundBlock = !canRefund
    ? NO_PERMISSION
    : !isPaid(a.status)
      ? 'Only paid payments can be refunded.'
      : a.amount_refundable.minor <= 0
        ? 'Everything has been refunded already.'
        : pendingRefund
          ? 'A refund is still being processed.'
          : undefined

  const sync = useOwletlyMutation((c) => payments.syncAttempt(c, a.id), {
    onSuccess: (fresh) => {
      qc.setQueryData(paymentsKeys.attempt(a.id), fresh)
      void qc.invalidateQueries({ queryKey: ['payments', 'attempts'] })
      toast({ tone: 'ok', title: `Checked with ${providerLabel(a.provider)}`, description: `Status: ${paymentStatusLook(fresh.status).label.toLowerCase()}.` })
    },
    onError: (e) => toast({ tone: 'down', title: `Could not check with ${providerLabel(a.provider)}`, description: problemMessage(e) }),
  })

  const cancel = useOwletlyMutation((c) => payments.cancelAttempt(c, a.id, 'Cancelled in the console'), {
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: paymentsKeys.all })
      toast({ tone: 'ok', title: 'Payment cancelled', description: 'The shopper can no longer pay with this link.' })
    },
  })

  const timeline = buildTimeline(a)
  const net = keptOf(a)

  return (
    <PaymentsPage
      nav={false}
      crumbs={crumbs}
      title={<Money minor={a.amount.minor} currency={a.amount.currency} fraction="auto" tabular={false} />}
      description={a.description || purposeLabel(a.purpose)}
      meta={
        <>
          <PaymentStatusPill status={a.status} />
          <ModeBadge mode={a.mode} withHint />
          <span className="text-sm text-fg-subtle">
            {providerLabel(a.provider)}, payment #{a.number}
          </span>
        </>
      }
      actions={
        <>
          {isOpen(a.status) ? (
            <Tooltip content={canManage ? undefined : NO_PERMISSION}>
              <span tabIndex={canManage ? undefined : 0}>
                <Button variant="ghost" icon={<Ban />} disabled={!canManage} onClick={() => setCancelOpen(true)}>
                  Cancel payment
                </Button>
              </span>
            </Tooltip>
          ) : null}
          <Tooltip content={canManage ? `Ask ${providerLabel(a.provider)} for the latest status now` : NO_PERMISSION}>
            <span tabIndex={canManage ? undefined : 0}>
              <Button variant="secondary" icon={<RefreshCw />} loading={sync.isPending} disabled={!canManage} onClick={() => sync.mutate()}>
                Check status
              </Button>
            </span>
          </Tooltip>
          <Tooltip content={refundBlock}>
            <span tabIndex={refundBlock ? 0 : undefined}>
              <Button variant="primary" icon={<Undo2 />} disabled={Boolean(refundBlock) || ws.loading} onClick={() => setRefundOpen(true)}>
                Refund
              </Button>
            </span>
          </Tooltip>
        </>
      }
    >
      {a.late_capture ? (
        <div role="alert" className="flex gap-3 rounded-lg border border-degraded/30 bg-degraded/6 px-4 py-3 text-sm">
          <TriangleAlert className="mt-0.5 size-4 shrink-0 text-degraded" aria-hidden="true" />
          <p className="text-fg">
            <span className="font-medium">Paid after it was closed.</span>{' '}
            <span className="text-fg-muted">The shopper&rsquo;s money arrived after Owletly had closed this payment. Check the order, then keep it or refund it.</span>
          </p>
        </div>
      ) : null}
      {a.status === 'failed' && (a.failure_message || a.failure_code) ? (
        <div className="rounded-lg border border-line bg-surface-2 px-4 py-3 text-sm text-fg-muted">
          <span className="font-medium text-fg">Why it failed: </span>
          {a.failure_message || humanize(a.failure_code ?? '')}
        </div>
      ) : null}

      <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_360px]">
        <div className="flex min-w-0 flex-col gap-6">
          <Card>
            <CardHeader title="Money" />
            <CardBody>
              <dl className="divide-y divide-line">
                <Fact label="Asked for">
                  <Money minor={a.amount.minor} currency={a.amount.currency} fraction="auto" />
                </Fact>
                <Fact label="Paid">
                  <Money minor={a.amount_captured.minor} currency={a.amount_captured.currency} fraction="auto" />
                </Fact>
                {a.amount_refunded.minor > 0 ? (
                  <Fact label="Refunded">
                    <Money minor={-a.amount_refunded.minor} currency={a.amount_refunded.currency} fraction="auto" />
                  </Fact>
                ) : null}
                {a.amount_dispute_lost.minor > 0 ? (
                  <Fact label="Lost in a dispute">
                    <Money minor={-a.amount_dispute_lost.minor} currency={a.amount_dispute_lost.currency} fraction="auto" />
                  </Fact>
                ) : null}
                {a.fee ? (
                  <Fact label={`${providerLabel(a.provider)} fee`}>
                    <Money minor={-a.fee.minor} currency={a.fee.currency} fraction="auto" />
                  </Fact>
                ) : null}
                {a.application_fee.minor > 0 ? (
                  <Fact label="Owletly platform fee">
                    <Money minor={-a.application_fee.minor} currency={a.application_fee.currency} fraction="auto" />
                  </Fact>
                ) : null}
                {net ? (
                  <Fact label={<span className="font-medium text-fg">Kept</span>}>
                    <Money minor={net.minor} currency={net.currency} fraction="auto" className="font-display text-md font-semibold" />
                  </Fact>
                ) : null}
                {isPaid(a.status) ? (
                  <Fact label="Still refundable">
                    <Money minor={a.amount_refundable.minor} currency={a.amount_refundable.currency} fraction="auto" />
                  </Fact>
                ) : null}
                {a.settlement?.exchange_rate ? (
                  <Fact label="Settled">
                    <Money minor={a.settlement.net.minor} currency={a.settlement.net.currency} fraction="auto" />
                    <span className="ml-1 text-xs text-fg-subtle">at {a.settlement.exchange_rate}</span>
                  </Fact>
                ) : null}
              </dl>
            </CardBody>
          </Card>

          <Card>
            <CardHeader title="What happened" description={`Times in ${timeZone.split('/').pop()?.replace(/_/g, ' ')} time.`} />
            <CardBody>
              <Timeline entries={timeline} timeZone={timeZone} />
            </CardBody>
          </Card>
        </div>

        <div className="flex min-w-0 flex-col gap-6">
          <Card>
            <CardHeader title="Details" />
            <CardBody>
              <dl className="divide-y divide-line">
                <Fact label="For">
                  {a.ref_type === 'sales.order' ? (
                    <Link to={`/sales/orders/${a.ref_id}`} className="underline decoration-line-strong underline-offset-4 hover:decoration-fg">
                      {a.description?.replace(/^Order\s+/i, '') || 'Open order'}
                    </Link>
                  ) : (
                    <Mono>{a.ref_type}</Mono>
                  )}
                </Fact>
                <Fact label="Purpose">{purposeLabel(a.purpose)}</Fact>
                <Fact label="Paid with">{paymentMethodText(a.payment_method) ?? <span className="text-fg-faint">—</span>}</Fact>
                <Fact label="Started">
                  <When value={a.created_at} timeZone={timeZone} />
                </Fact>
                {a.captured_at ? (
                  <Fact label="Paid at">
                    <When value={a.captured_at} timeZone={timeZone} />
                  </Fact>
                ) : null}
                {isOpen(a.status) && a.expires_at ? (
                  <Fact label="Link expires">
                    <When value={a.expires_at} timeZone={timeZone} />
                  </Fact>
                ) : null}
                {a.created_by ? <Fact label="Started by">{createdByText(a.created_by).replace(/^By /, '')}</Fact> : null}
                {a.last_synced_at ? (
                  <Fact label="Last checked">
                    <When value={a.last_synced_at} timeZone={timeZone} format="relative" />
                  </Fact>
                ) : null}
                {a.provider_payment_id ? (
                  <Fact label={`${providerLabel(a.provider)} payment id`}>
                    <Mono>{a.provider_payment_id}</Mono>
                  </Fact>
                ) : null}
                {a.provider_charge_id ? (
                  <Fact label="Charge id">
                    <Mono>{a.provider_charge_id}</Mono>
                  </Fact>
                ) : null}
              </dl>
            </CardBody>
          </Card>

          <Card>
            <CardHeader title="Refunds" description={a.refunds.length ? undefined : 'No refunds yet.'} />
            {a.refunds.length ? (
              <CardBody>
                <ul className="divide-y divide-line">
                  {a.refunds.map((r) => (
                    <li key={r.id} className="flex items-start justify-between gap-3 py-2.5 text-sm">
                      <div className="min-w-0">
                        <RefundStatusPill status={r.status} />
                        <p className="mt-1 text-fg-muted">
                          <When value={r.completed_at ?? r.created_at} timeZone={timeZone} />
                          {r.origin === 'provider' ? `, made in ${providerLabel(a.provider)}` : ''}
                          {r.origin === 'manual' && r.status === 'succeeded' ? `, made in the ${providerLabel(a.provider)} merchant panel` : ''}
                        </p>
                        {r.reason ? <p className="mt-0.5 break-words text-fg">{r.reason}</p> : null}
                                {manualRef(r) ? (
                          <p className="mt-0.5 text-xs text-fg-subtle">
                            {providerLabel(a.provider)} reference <Mono>{manualRef(r)}</Mono>
                          </p>
                        ) : null}
                        {r.origin === 'manual' && r.status === 'pending' ? (
                          <ManualRefundActions refund={r} provider={providerLabel(a.provider)} attemptId={a.id} canManage={canRefund} answerLost={a.refund_mode === 'api'} />
                        ) : null}
                      </div>
                      <Money minor={r.amount.minor} currency={r.amount.currency} fraction="auto" className="font-medium" />
                    </li>
                  ))}
                </ul>
              </CardBody>
            ) : null}
          </Card>

          {a.disputes.length ? (
            <Card>
              <CardHeader title="Disputes" />
              <CardBody>
                <ul className="divide-y divide-line">
                  {a.disputes.map((d) => (
                    <li key={d.id} className="flex items-start justify-between gap-3 py-2.5 text-sm">
                      <div className="min-w-0">
                        <DisputeStatusPill status={d.status} />
                        <p className="mt-1 text-fg-muted">{d.reason ? humanize(d.reason) : 'No reason given'}</p>
                        <p className="text-xs text-fg-subtle">
                          Opened <When value={d.opened_at} timeZone={timeZone} format="date" />
                        </p>
                      </div>
                      <Money minor={d.amount.minor} currency={d.amount.currency} fraction="auto" className="font-medium" />
                    </li>
                  ))}
                </ul>
                <p className="mt-2 text-xs text-fg-subtle">Answer disputes in your {providerLabel(a.provider)} dashboard; Owletly follows the outcome.</p>
              </CardBody>
            </Card>
          ) : null}
        </div>
      </div>

      <RefundDialog attempt={a} open={refundOpen} onClose={() => setRefundOpen(false)} partialAllowed={provider?.capabilities?.refund_partial ?? true} />
      <ConfirmDialog
        open={cancelOpen}
        onClose={() => setCancelOpen(false)}
        title="Cancel this payment?"
        description={`The shopper can no longer pay ${formatMoney(a.amount.minor, { currency: a.amount.currency, fraction: 'auto' })} with this link. A new payment can be started from the order.`}
        confirmLabel="Cancel payment"
        cancelLabel="Keep it"
        tone="danger"
        onConfirm={async () => {
          try {
            await cancel.mutateAsync()
          } catch (e) {
            throw new Error(problemMessage(e), { cause: e })
          }
        }}
      />
    </PaymentsPage>
  )
}

function Timeline({ entries, timeZone }: { entries: TimelineEntry[]; timeZone: string }) {
  return (
    <ol className="relative">
      {entries.map((e, i) => (
        <li key={e.id} className="relative flex gap-3 pb-5 last:pb-0">
          {i < entries.length - 1 ? <span aria-hidden="true" className="absolute left-[5px] top-4 h-full w-px bg-line" /> : null}
          <span
            aria-hidden="true"
            className={cn(
              'relative mt-1.5 size-[11px] shrink-0 rounded-full border-2 border-surface ring-1',
              e.tone === 'ok' && 'bg-ok ring-ok/40',
              e.tone === 'down' && 'bg-down ring-down/40',
              e.tone === 'info' && 'bg-info ring-info/40',
              e.tone === 'degraded' && 'bg-degraded ring-degraded/40',
              e.tone === 'neutral' && 'bg-fg-faint ring-line-strong',
            )}
          />
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-baseline justify-between gap-x-3">
              <p className="text-sm font-medium text-fg">{e.title}</p>
              <When value={e.at} timeZone={timeZone} className="whitespace-nowrap text-xs text-fg-subtle" />
            </div>
            {e.amount ? <Money minor={e.amount.minor} currency={e.amount.currency} fraction="auto" className="text-sm text-fg-muted" /> : null}
            {e.detail ? <p className="mt-0.5 break-words text-sm text-fg-muted">{e.detail}</p> : null}
          </div>
        </li>
      ))}
    </ol>
  )
}

/**
 * A pending manual refund. On a provider that cannot refund through an API (Nagad) the merchant refunds in the
 * provider's merchant panel, then confirms it here with the provider's transaction reference — or says it will not be
 * made (the payment stays refundable). On a provider with a refund API, Owletly asked for it and lost the answer
 * (SSLCommerz kept no reference; bKash may have made it, BUG-1002): the merchant must look before refunding, or the
 * shopper is refunded twice. Books, the order and shield follow the confirmation.
 */
function ManualRefundActions({
  refund,
  provider,
  attemptId,
  canManage,
  answerLost,
}: {
  refund: PaymentRefund
  provider: string
  attemptId: string
  canManage: boolean
  answerLost: boolean
}) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const [mode, setMode] = useState<'confirm' | 'cancel' | null>(null)
  const [ref, setRef] = useState('')
  const [text, setText] = useState('')
  const done = (title: string) => () => {
    void qc.invalidateQueries({ queryKey: paymentsKeys.attempt(attemptId) })
    void qc.invalidateQueries({ queryKey: paymentsKeys.all })
    toast({ tone: 'ok', title })
    setMode(null)
  }
  const confirm = useOwletlyMutation((c) => payments.confirmManualRefund(c, refund.id, { external_ref: ref.trim(), note: text.trim() || undefined }), {
    onSuccess: done('Refund confirmed'),
  })
  const cancel = useOwletlyMutation((c) => payments.cancelManualRefund(c, refund.id, { reason: text.trim() }), { onSuccess: done('Refund withdrawn') })
  const m = mode === 'confirm' ? confirm : cancel
  return (
    <div className="mt-2 flex flex-col gap-2 rounded-md bg-sunken px-3 py-2">
      {answerLost ? (
        <p className="text-sm text-fg">
          Waiting for you: Owletly asked {provider} for this refund of <Money minor={refund.amount.minor} currency={refund.amount.currency} fraction="auto" /> but
          lost its answer, so it may already be made. Look for it in your {provider} merchant panel before refunding: if it is there, confirm it here; if
          not, withdraw it and refund again.
        </p>
      ) : (
        <p className="text-sm text-fg">
          Waiting for you: refund <Money minor={refund.amount.minor} currency={refund.amount.currency} fraction="auto" /> in your {provider} merchant panel, then
          confirm it here.
        </p>
      )}
      <div className="flex flex-wrap gap-2">
        <Tooltip content={canManage ? undefined : NO_PERMISSION}>
          <span tabIndex={canManage ? undefined : 0} className="inline-flex">
            <Button size="sm" variant="primary" disabled={!canManage} onClick={() => (setText(''), setMode('confirm'))}>
              Confirm refund
            </Button>
          </span>
        </Tooltip>
        <Tooltip content={canManage ? undefined : NO_PERMISSION}>
          <span tabIndex={canManage ? undefined : 0} className="inline-flex">
            <Button size="sm" variant="ghost" disabled={!canManage} onClick={() => (setText(''), setMode('cancel'))}>
              Withdraw refund
            </Button>
          </span>
        </Tooltip>
      </div>
      {mode ? (
        <Dialog
          open
          onClose={() => !m.isPending && setMode(null)}
          title={mode === 'confirm' ? `Confirm the ${provider} refund` : 'Withdraw this refund'}
          description={
            mode === 'confirm'
              ? `Only after the money left your ${provider} merchant account. The reference is the transaction id ${provider} shows for the refund.`
              : 'The refund will not be made and the payment stays refundable.'
          }
          footer={
            <>
              <Button variant="ghost" onClick={() => setMode(null)} disabled={m.isPending}>
                Cancel
              </Button>
              <Button
                variant={mode === 'confirm' ? 'primary' : 'danger'}
                loading={m.isPending}
                disabled={mode === 'confirm' ? !ref.trim() : !text.trim()}
                onClick={() => m.mutate()}
              >
                {mode === 'confirm' ? 'Confirm refund' : 'Withdraw refund'}
              </Button>
            </>
          }
        >
          <div className="flex flex-col gap-4">
            {mode === 'confirm' ? (
              <Field label={`${provider} reference`}>
                <Input value={ref} onChange={(e) => setRef(e.target.value)} maxLength={100} spellCheck={false} className="font-mono" autoFocus />
              </Field>
            ) : null}
            <Field label={mode === 'confirm' ? 'Note (optional)' : 'Why it will not be made'}>
              <Input value={text} onChange={(e) => setText(e.target.value)} maxLength={300} />
            </Field>
            {m.error ? <ProblemNotice error={m.error} compact /> : null}
          </div>
        </Dialog>
      ) : null}
    </div>
  )
}

/**
 * What the merchant keeps from this payment: captured − refunded − lost disputes − provider fee. The server's `net`
 * is the provider settlement net (captured − fee) and does not drop when money is refunded, so "Kept" is computed
 * here; without a known fee it falls back to the server's net.
 */
export function keptOf(a: Pick<AttemptDetail, 'net' | 'fee' | 'amount' | 'amount_captured' | 'amount_refunded' | 'amount_dispute_lost'>): { minor: number; currency: string } | undefined {
  if (a.fee && a.fee.currency === a.amount.currency) {
    return { minor: a.amount_captured.minor - a.amount_refunded.minor - a.amount_dispute_lost.minor - a.fee.minor, currency: a.amount.currency }
  }
  return a.net
}

