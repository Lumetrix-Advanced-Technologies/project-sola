import { useMemo, useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { ArrowRight, PenLine, PhoneCall, RotateCw } from 'lucide-react'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import type { Order } from '@owletly/sdk/modules/sales'
import {
  shield,
  shieldKeys,
  type AdvancePayment,
  type AdvanceStatus,
  type CallStatus,
  type Verification,
  type VerificationWithCall,
  type VoiceCall,
} from '@owletly/sdk/modules/shield'
import {
  Button,
  CopyButton,
  DataTable,
  DateTime,
  Drawer,
  EmptyState,
  Field,
  KeyValue,
  Money,
  Select,
  Skeleton,
  TabList,
  Tabs,
  buttonClass,
  useToast,
  type Column,
} from '@owletly/ui'
import { ShieldPage } from '../components/ShieldPage'
import { DecisionBadge, FilterBar, Gate, LabelPill, OrderCell } from '../components/bits'
import { AdvanceCard, CallAttempt, advanceWallet, refundOverdue, refundOwed } from '../components/Panels'
import { OverrideDialog, allowedOverrides } from '../components/OverrideDialog'
import { CallLink, ManualCallDrawer, awaitsCall } from '../components/ManualCall'
import { ProblemNotice, problemMessage } from '../lib/problem'
import { ADVANCE_MODE, ADVANCE_STATUS, CALL_STATUS, VERIFICATION_STATE, VOICE_OUTCOME, VOICE_STATES } from '../lib/labels'
import { duration } from '../lib/format'
import { useCursorList, useOrderLookup, useShieldSettings } from '../lib/queries'
import { useNow } from '../lib/time'
import { NO_PERMISSION, PERM, usePermissions } from '../lib/permissions'

type Tab = 'voice' | 'advance' | 'review'

const OPEN_STATES = [...VOICE_STATES, 'manual_review', 'advance_pending', 'awaiting_payment'] as const

export function Component() {
  const [params, setParams] = useSearchParams()
  const tab = (['voice', 'advance', 'review'].includes(params.get('tab') ?? '') ? params.get('tab') : 'voice') as Tab
  const open = useOwletlyQuery(
    [...shieldKeys.verifications([...OPEN_STATES]), 'call'],
    // include=call: review rows carry the customer's number normalised on the server (the manual call queue, D-1683)
    (c, { signal }) => shield.listVerifications(c, { state: [...OPEN_STATES], limit: 200, include: 'call' }, { signal }),
    { refetchInterval: 30_000 },
  )
  const counts = useMemo(() => {
    const rows = open.data?.data ?? []
    return {
      voice: rows.filter((v) => (VOICE_STATES as string[]).includes(v.state)).length,
      advance: rows.filter((v) => v.state === 'awaiting_payment' || v.state === 'advance_pending').length,
      review: rows.filter((v) => v.state === 'manual_review').length,
    }
  }, [open.data])

  return (
    <ShieldPage
      title="Verification"
      description="Orders shield is confirming before they ship: automated calls in Bengali, advance delivery charges by bKash or Nagad, and the ones that need your decision."
    >
      <Tabs
        value={tab}
        onValueChange={(v) =>
          setParams(
            () => {
              const n = new URLSearchParams()
              if (v !== 'voice') n.set('tab', v)
              return n
            },
            { replace: true },
          )
        }
      >
        <TabList
          aria-label="Verification steps"
          items={[
            { value: 'voice', label: 'Voice calls', count: open.data ? counts.voice : undefined },
            { value: 'advance', label: 'Advance fees', count: open.data ? counts.advance : undefined },
            { value: 'review', label: 'Needs your review', count: open.data ? counts.review : undefined },
          ]}
        />
      </Tabs>
      {open.error ? <ProblemNotice error={open.error} title="The queue did not load" onRetry={() => void open.refetch()} /> : null}
      {tab === 'voice' ? <VoiceTab open={open.data?.data} loading={open.isPending} /> : null}
      {tab === 'advance' ? <AdvanceTab /> : null}
      {tab === 'review' ? <ReviewTab rows={open.data?.data.filter((v) => v.state === 'manual_review')} loading={open.isPending} /> : null}
    </ShieldPage>
  )
}

// ── voice ────────────────────────────────────────────────────────────────────────────────────

function useRetryOrderCall() {
  const qc = useQueryClient()
  const { toast } = useToast()
  return useOwletlyMutation((c, orderId: string) => shield.retryOrderCall(c, orderId), {
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: shieldKeys.all })
      toast({ tone: 'ok', title: 'Calling again now', description: 'The result appears here within a few minutes.' })
    },
    onError: (e) => toast({ tone: 'down', title: 'No call placed', description: problemMessage(e) }),
  })
}

function VoiceTab({ open, loading }: { open: Verification[] | undefined; loading: boolean }) {
  const [status, setStatus] = useState<CallStatus | ''>('')
  const [selected, setSelected] = useState<VoiceCall | null>(null)
  const settings = useShieldSettings()
  const max = settings.data?.settings.voice_max_attempts
  const inProgress = (open ?? []).filter((v) => (VOICE_STATES as string[]).includes(v.state))
  const calls = useCursorList<VoiceCall>(shieldKeys.voiceCalls({ status }), (c, cursor, signal) =>
    shield.listVoiceCalls(c, { status: status || undefined, cursor, limit: 50 }, { signal }),
  )
  const orders = useOrderLookup([...inProgress.map((v) => v.order_id), ...(calls.rows?.map((c) => c.order_id) ?? [])])
  const perms = usePermissions()
  const retry = useRetryOrderCall()

  const columns: Column<VoiceCall>[] = [
    { id: 'order', header: 'Order', cell: (c) => <OrderCell orderId={c.order_id} order={orders.get(c.order_id)} loading={orders.loading} link={false} /> },
    {
      id: 'attempt',
      header: 'Attempt',
      align: 'right',
      accessor: (c) => c.attempt,
      cell: (c) => (
        <span className="tabular-nums">
          {c.attempt}
          {max ? <span className="text-fg-subtle"> / {max}</span> : null}
        </span>
      ),
      width: 90,
    },
    {
      id: 'status',
      header: 'Result',
      cell: (c) => (
        <span className="flex flex-col items-start gap-0.5">
          {CALL_STATUS[c.status] ? <LabelPill label={CALL_STATUS[c.status]} /> : c.status}
          {c.outcome ? <span className="text-2xs text-fg-subtle">{VOICE_OUTCOME[c.outcome] ?? c.outcome}</span> : null}
        </span>
      ),
    },
    {
      id: 'duration',
      header: 'Length',
      align: 'right',
      hideOnMobile: true,
      cell: (c) => <span className="tabular-nums text-fg-muted">{duration(c.duration_s)}</span>,
    },
    {
      id: 'at',
      header: 'Called',
      accessor: (c) => new Date(c.started_at ?? c.created_at),
      sortable: true,
      cell: (c) => <DateTime value={c.started_at ?? c.created_at} />,
    },
  ]

  return (
    <div className="flex flex-col gap-6">
      <section aria-labelledby="voice-open" className="flex flex-col gap-3">
        <div>
          <h2 id="voice-open" className="font-display text-md font-medium text-fg">
            Waiting on a call
          </h2>
          <p className="text-sm text-fg-muted">Calls happen between 9 am and 9 pm Dhaka time. After the last attempt shield follows your no-answer setting.</p>
        </div>
        {loading ? (
          <Skeleton className="h-16 w-full" />
        ) : inProgress.length === 0 ? (
          <p className="rounded-lg border border-line bg-surface px-4 py-5 text-sm text-fg-subtle">No order is waiting on a confirmation call right now.</p>
        ) : (
          <ul className="grid gap-2 md:grid-cols-2">
            {inProgress.map((v) => {
              const o = orders.get(v.order_id)
              const canRetry = o?.status === 'voice_confirming'
              return (
                <li key={v.id} className="flex flex-col gap-2 rounded-lg border border-line bg-surface px-4 py-3">
                  <div className="flex items-start justify-between gap-3">
                    <OrderCell orderId={v.order_id} order={o} loading={orders.loading} />
                    <LabelPill label={VERIFICATION_STATE[v.state]} />
                  </div>
                  <p className="text-xs text-fg-muted">
                    {v.voice_attempts} {v.voice_attempts === 1 ? 'call' : 'calls'} so far
                    {max ? ` of ${max}` : ''}
                    {v.last_voice_outcome ? `, last: ${(VOICE_OUTCOME[v.last_voice_outcome] ?? v.last_voice_outcome).toLowerCase()}` : ''}
                    {v.next_attempt_at ? (
                      <>
                        , next <DateTime value={v.next_attempt_at} format="relative" />
                      </>
                    ) : null}
                  </p>
                  <div className="flex flex-wrap justify-end gap-2">
                    <Gate allowed={perms.can(PERM.verification)} reason={NO_PERMISSION}>
                      <Button
                        size="sm"
                        variant="secondary"
                        icon={<PhoneCall />}
                        disabled={!perms.can(PERM.verification) || !canRetry}
                        loading={retry.isPending && retry.variables === v.order_id}
                        onClick={() => retry.mutate(v.order_id)}
                        title={canRetry ? undefined : 'The order is no longer waiting for a call'}
                      >
                        Call again now
                      </Button>
                    </Gate>
                    <Link to={`/shield/orders/${v.order_id}`} className={buttonClass({ size: 'sm', variant: 'ghost' })}>
                      Open order
                      <ArrowRight className="size-3.5" aria-hidden="true" />
                    </Link>
                  </div>
                </li>
              )
            })}
          </ul>
        )}
      </section>

      <section aria-labelledby="voice-log" className="flex flex-col gap-3">
        <FilterBar>
          <h2 id="voice-log" className="mr-2 self-center font-display text-md font-medium text-fg">
            Call log
          </h2>
          <Field label="Result" className="w-40">
            <Select
              size="sm"
              value={status}
              onChange={(e) => setStatus(e.target.value as CallStatus | '')}
              placeholder="Every result"
              options={(Object.keys(CALL_STATUS) as CallStatus[]).map((s) => ({ value: s, label: CALL_STATUS[s].label }))}
            />
          </Field>
        </FilterBar>
        {calls.error ? <ProblemNotice error={calls.error} onRetry={() => void calls.refetch()} /> : null}
        <DataTable
          caption="Confirmation calls"
          columns={columns}
          rows={calls.error ? [] : calls.rows}
          loading={calls.isPending}
          getRowId={(c) => c.id}
          onRowClick={setSelected}
          selectedId={selected?.id}
          hasMore={calls.hasNextPage}
          onLoadMore={() => void calls.fetchNextPage()}
          loadingMore={calls.isFetchingNextPage}
          empty={
            <EmptyState
              size="sm"
              title={status ? 'No call with this result' : 'No call has been placed yet'}
              description="Orders scored for voice confirmation are called automatically."
            />
          }
        />
      </section>

      <CallDrawer call={selected} order={selected ? orders.get(selected.order_id) : undefined} onClose={() => setSelected(null)} max={max} />
    </div>
  )
}

function CallDrawer({ call, order, onClose, max }: { call: VoiceCall | null; order?: Order; onClose: () => void; max?: number }) {
  const perms = usePermissions()
  const qc = useQueryClient()
  const { toast } = useToast()
  const all = useOwletlyQuery(
    shieldKeys.voiceCalls({ order_id: call?.order_id }),
    (c, { signal }) => shield.listVoiceCalls(c, { order_id: call!.order_id, limit: 20 }, { signal }),
    {
      enabled: Boolean(call),
    },
  )
  const retry = useOwletlyMutation((c, id: string) => shield.retryVoiceCall(c, id), {
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: shieldKeys.all })
      toast({ tone: 'ok', title: 'Calling again now', description: 'The new attempt appears in the log within a few minutes.' })
    },
    onError: (e) => toast({ tone: 'down', title: 'No call placed', description: problemMessage(e) }),
  })
  const canRetry = order?.status === 'voice_confirming'
  return (
    <Drawer
      open={Boolean(call)}
      onClose={onClose}
      title={order?.number ? `Calls for ${order.number}` : 'Confirmation call'}
      description={order?.customer?.name}
      width={520}
      footer={
        call ? (
          <>
            <Link to={`/shield/orders/${call.order_id}`} className={buttonClass({ variant: 'ghost' })}>
              Open order
            </Link>
            <Gate allowed={perms.can(PERM.verification)} reason={NO_PERMISSION}>
              <Button
                variant="primary"
                icon={<RotateCw />}
                disabled={!perms.can(PERM.verification) || !canRetry}
                loading={retry.isPending}
                onClick={() => retry.mutate(call.id)}
                title={canRetry ? undefined : 'Only orders still waiting for a confirmation call can be called again.'}
              >
                Call again now
              </Button>
            </Gate>
          </>
        ) : null
      }
    >
      {call ? (
        <div className="flex flex-col gap-3 p-5">
          {!canRetry && order ? <p className="text-sm text-fg-muted">This order is past voice confirmation, so no further call is needed.</p> : null}
          {all.isPending ? (
            <Skeleton className="h-24 w-full" />
          ) : (
            <ul className="flex flex-col gap-2">
              {[...(all.data?.data ?? [call])]
                .sort((a, b) => b.attempt - a.attempt)
                .map((c) => (
                  <CallAttempt key={c.id} call={c} max={max} />
                ))}
            </ul>
          )}
        </div>
      ) : null}
    </Drawer>
  )
}

// ── advance ──────────────────────────────────────────────────────────────────────────────────

function AdvanceTab() {
  const [status, setStatus] = useState<AdvanceStatus | ''>('')
  const [picked, setSelected] = useState<AdvancePayment | null>(null)
  const perms = usePermissions()
  const list = useCursorList<AdvancePayment>(shieldKeys.advancePayments({ status }), (c, cursor, signal) =>
    shield.listAdvancePayments(c, { status: status || undefined, cursor, limit: 50 }, { signal }),
  )
  // the drawer follows the list: after a refund or a payment the refetched row replaces the snapshot
  const selected = picked ? (list.rows?.find((r) => r.id === picked.id) ?? picked) : null
  const orders = useOrderLookup(list.rows?.map((p) => p.order_id) ?? [])
  const now = useNow()
  const columns: Column<AdvancePayment>[] = [
    { id: 'order', header: 'Order', cell: (p) => <OrderCell orderId={p.order_id} order={orders.get(p.order_id)} loading={orders.loading} link={false} /> },
    {
      id: 'amount',
      header: 'Amount',
      align: 'right',
      accessor: (p) => p.amount_minor,
      sortable: true,
      cell: (p) => <Money minor={p.amount_minor} currency={p.currency} fraction="auto" />,
    },
    {
      id: 'wallet',
      header: 'Wallet',
      hideOnMobile: true,
      cell: (p) => (
        <span className="flex flex-col">
          <span>{advanceWallet(p)}</span>
          {refundOwed(p) ? (
            refundOverdue(p, now) ? (
              <span className="text-2xs font-medium text-down">
                refund overdue (due <DateTime value={p.refund_due_at} format="relative" />)
              </span>
            ) : (
              <span className="text-2xs text-degraded">
                refund due <DateTime value={p.refund_due_at} format="relative" />
              </span>
            )
          ) : null}
        </span>
      ),
    },
    {
      id: 'status',
      header: 'Status',
      cell: (p) => (
        <span className="flex flex-col items-start gap-0.5">
          <LabelPill label={ADVANCE_STATUS[p.status]} />
          {p.unallocated ? <span className="text-2xs font-medium text-fg">Paid late or twice</span> : null}
        </span>
      ),
    },
    {
      id: 'when',
      header: 'Due or paid',
      accessor: (p) => new Date(p.paid_at ?? p.expires_at),
      sortable: true,
      cell: (p) =>
        p.paid_at ? (
          <span className="flex flex-col">
            <DateTime value={p.paid_at} />
            <span className="text-2xs text-fg-subtle">paid</span>
          </span>
        ) : p.status === 'initiated' ? (
          <span className="flex flex-col">
            <DateTime value={p.expires_at} format="relative" />
            <span className="text-2xs text-fg-subtle">{new Date(p.expires_at).getTime() < now ? 'link expired' : 'link expires'}</span>
          </span>
        ) : (
          // a closed or expired link: when it stopped, not when it would have expired
          <span className="flex flex-col">
            <DateTime value={p.status === 'expired' ? p.expires_at : p.updated_at} />
            <span className="text-2xs text-fg-subtle">{ADVANCE_STATUS[p.status]?.label.toLowerCase() ?? p.status}</span>
          </span>
        ),
    },
    {
      id: 'link',
      header: 'Link',
      hideOnMobile: true,
      cell: (p) => {
        const link = p.link_url ?? p.payment_url
        return link && p.status === 'initiated' ? <CopyButton text={link} size="xs" label="Copy payment link" /> : <span className="text-fg-faint">—</span>
      },
    },
  ]
  return (
    <div className="flex flex-col gap-3">
      <FilterBar>
        <Field label="Status" className="w-44">
          <Select
            size="sm"
            value={status}
            onChange={(e) => setStatus(e.target.value as AdvanceStatus | '')}
            placeholder="Every status"
            options={(Object.keys(ADVANCE_STATUS) as AdvanceStatus[]).map((s) => ({ value: s, label: ADVANCE_STATUS[s].label }))}
          />
        </Field>
      </FilterBar>
      <p className="text-sm text-fg-muted">
        Customers get a link for the delivery charge and pay it by bKash or Nagad, their choice, into your own wallet accounts through Payments; it
        is taken off what they pay at the door. Unpaid links follow your expiry setting: shield
        never cancels on its own unless you turned that on.
      </p>
      {list.error ? <ProblemNotice error={list.error} onRetry={() => void list.refetch()} /> : null}
      <DataTable
        caption="Advance delivery charges"
        columns={columns}
        rows={list.error ? [] : list.rows}
        loading={list.isPending}
        getRowId={(p) => p.id}
        onRowClick={setSelected}
        selectedId={selected?.id}
        hasMore={list.hasNextPage}
        onLoadMore={() => void list.fetchNextPage()}
        loadingMore={list.isFetchingNextPage}
        empty={
          <EmptyState
            size="sm"
            title={status ? 'No payment with this status' : 'No advance has been requested'}
            description="High-risk orders get an advance link automatically."
          />
        }
      />
      <Drawer
        open={Boolean(selected)}
        onClose={() => setSelected(null)}
        title={selected ? (orders.get(selected.order_id)?.number ?? 'Advance payment') : ''}
        description={selected ? orders.get(selected.order_id)?.customer?.name : undefined}
        width={480}
        footer={
          selected ? (
            <Link to={`/shield/orders/${selected.order_id}`} className={buttonClass({ variant: 'secondary' })}>
              Open order
            </Link>
          ) : null
        }
      >
        {selected ? (
          <div className="flex flex-col gap-3 p-5">
            <AdvanceCard payment={selected} canRefund={perms.can(PERM.override)} />
            {(() => {
              const o = orders.get(selected.order_id)
              return (
                <KeyValue
                  items={[
                    ...(o ? [{ label: 'Order total', value: <Money minor={o.total_minor} currency={o.currency} fraction="auto" /> }] : []),
                    ...(o ? [{ label: 'Due at the door', value: <Money minor={o.due_minor} currency={o.currency} fraction="auto" /> }] : []),
                    { label: selected.status === 'initiated' ? 'Link expires' : 'Link expired', value: <DateTime value={selected.expires_at} /> },
                    ...(selected.reminded_at ? [{ label: 'Reminder sent', value: <DateTime value={selected.reminded_at} /> }] : []),
                    ...(selected.provider_payment_id
                      ? [{ label: 'Wallet payment id', value: selected.provider_payment_id, mono: true, copy: selected.provider_payment_id }]
                      : []),
                    ...(selected.payment_attempt_id
                      ? [{ label: 'Payment', value: selected.payment_attempt_id, mono: true, copy: selected.payment_attempt_id }]
                      : []),
                  ]}
                />
              )
            })()}
            <p className="text-xs text-fg-subtle">
              Attempt {selected.attempt}, {ADVANCE_MODE[selected.mode] ?? 'an advance'}. Created <DateTime value={selected.created_at} />.
            </p>
          </div>
        ) : null}
      </Drawer>
    </div>
  )
}

// ── manual review ────────────────────────────────────────────────────────────────────────────

function ReviewTab({ rows, loading }: { rows: VerificationWithCall[] | undefined; loading: boolean }) {
  const orders = useOrderLookup(rows?.map((v) => v.order_id) ?? [])
  const perms = usePermissions()
  const [deciding, setDeciding] = useState<Verification | null>(null)
  const [calling, setCalling] = useState<Verification | null>(null)
  const o = deciding ? orders.get(deciding.order_id) : undefined
  // the drawer follows the list: after a refetch (a refused mark reloads it) it marks the attempt the server expects
  const liveCalling = calling ? (rows?.find((r) => r.order_id === calling.order_id) ?? calling) : null
  if (loading) return <Skeleton className="h-24 w-full" />
  if (!rows?.length)
    return (
      <div className="rounded-lg border border-line bg-surface">
        <EmptyState
          size="sm"
          title="Nothing needs your review"
          description="Orders land here when calls go unanswered, an advance link expires, or voice and advance fees are turned off. Call the customer and mark the result, or decide what happens next."
        />
      </div>
    )
  return (
    <>
      <ul className="flex flex-col gap-2">
        {rows.map((v) => {
          const order = orders.get(v.order_id)
          const allowed = allowedOverrides(order?.status).length > 0
          return (
            <li key={v.id} className="flex flex-col gap-3 rounded-lg border border-line bg-surface px-4 py-3 sm:flex-row sm:items-center">
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-2">
                  <OrderCell orderId={v.order_id} order={order} loading={orders.loading} />
                  {order ? <Money minor={order.total_minor} currency={order.currency} fraction="auto" className="ml-2 text-sm text-fg-muted" /> : null}
                </div>
                <p className="mt-1 text-sm text-fg-muted">
                  {v.review_reason ?? 'Waiting for your decision.'} Shield suggested <DecisionBadge decision={v.decision} className="align-middle" />, waiting
                  since <DateTime value={v.updated_at} format="relative" />
                </p>
                {order && !order.pii_erased_at ? (
                  <p className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1">
                    <CallLink call={v.call} />
                    {v.voice_attempts ? (
                      <span className="text-xs text-fg-subtle">
                        {v.voice_attempts} {v.voice_attempts === 1 ? 'call' : 'calls'} so far
                      </span>
                    ) : null}
                  </p>
                ) : null}
              </div>
              <div className="flex flex-wrap gap-2 sm:justify-end">
                {awaitsCall(order) ? (
                  <Gate allowed={perms.can(PERM.verification)} reason={NO_PERMISSION}>
                    <Button variant="secondary" icon={<PhoneCall />} disabled={!perms.can(PERM.verification)} onClick={() => setCalling(v)}>
                      Call and mark
                    </Button>
                  </Gate>
                ) : null}
                <Gate allowed={perms.can(PERM.override)} reason={NO_PERMISSION}>
                  <Button variant="primary" icon={<PenLine />} disabled={!perms.can(PERM.override) || !allowed} onClick={() => setDeciding(v)}>
                    Decide
                  </Button>
                </Gate>
              </div>
            </li>
          )
        })}
      </ul>
      {deciding ? (
        <OverrideDialog
          open
          onClose={() => setDeciding(null)}
          orderId={deciding.order_id}
          orderNumber={o?.number}
          status={o?.status}
          current={deciding.decision}
          currency={o?.currency}
        />
      ) : null}
      <ManualCallDrawer verification={liveCalling} order={liveCalling ? orders.get(liveCalling.order_id) : undefined} onClose={() => setCalling(null)} />
    </>
  )
}
