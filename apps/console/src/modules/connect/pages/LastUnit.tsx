import { useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { ArrowLeft, Ban, CheckCheck, PackageX, ShieldHalf } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { connect, connectKeys, type LastUnitDecision } from '@owletly/sdk/modules/connect'
import { Badge, Button, DateTime, Dialog, EmptyState, Field, Skeleton, TabList, Tabs, Textarea, useToast } from '@owletly/ui'
import { NO_PERMISSION, useConnectAccess } from '../lib/access'
import { LAST_UNIT_RULE, LAST_UNIT_STATUS, lastUnitOrders, lastUnitOutcome } from '../lib/decisions'
import { infoOf } from '../lib/platforms'
import { problemMessage, ProblemNotice } from '../lib/problem'
import { productLabel, useCatalog } from '../lib/queries'
import { ConnectPage, PlatformTile } from '../components/bits'
import { SafetyBufferDialog } from '../components/SafetyBufferDialog'

type View = 'waiting' | 'all'

/**
 * Two channels sold the same last unit (NEW-10, P2g): the order that reached Owletly first keeps it (ties: the channel's
 * own order time, then your fixed channel order) and the product goes to 0 everywhere at once. The other order is
 * cancelled automatically on your own stores; on Daraz and Amazon, where a seller cancellation can cost rating, it
 * waits here for the owner (CF-18).
 */
export function Component() {
  const access = useConnectAccess()
  const [params, setParams] = useSearchParams()
  const view: View = params.get('view') === 'all' ? 'all' : 'waiting'
  const q = useOwletlyQuery(connectKeys.lastUnit(view === 'waiting' ? 'pending_approval' : ''), (c, { signal }) =>
    connect.listLastUnit(c, view === 'waiting' ? 'pending_approval' : undefined, { signal }),
  )
  const waiting = useOwletlyQuery(connectKeys.lastUnit('pending_approval'), (c, { signal }) => connect.listLastUnit(c, 'pending_approval', { signal }), { enabled: view === 'all' })
  const catalog = useCatalog()
  const [deciding, setDeciding] = useState<{ d: LastUnitDecision; kind: 'cancel' | 'keep' } | null>(null)
  const [buffers, setBuffers] = useState(false)
  const rows = q.data?.data ?? []
  const waitingCount = view === 'waiting' ? rows.length : (waiting.data?.data.length ?? 0)

  return (
    <Tabs value={view} onValueChange={(v) => setParams(v === 'all' ? { view: 'all' } : {}, { replace: true })} className="contents">
      <ConnectPage
        crumbs={<Back />}
        actions={
          <Button variant="secondary" icon={<ShieldHalf />} onClick={() => setBuffers(true)}>
            Safety buffers
          </Button>
        }
        title="Last-unit decisions"
        description="When two channels sell the same last unit, the order that reached Owletly first keeps it and the product goes to 0 everywhere. The other order is cancelled for you on your own stores; on Daraz and Amazon it waits here, because cancelling there can lower your seller rating."
        header={
          <TabList
            aria-label="Which decisions"
            items={[
              { value: 'waiting', label: 'Waiting for you', count: waitingCount || undefined },
              { value: 'all', label: 'All decisions' },
            ]}
          />
        }
      >
        {q.isPending ? (
          <div className="flex flex-col gap-3">
            <Skeleton className="h-28 rounded-xl" />
            <Skeleton className="h-28 rounded-xl" />
          </div>
        ) : q.isError ? (
          <ProblemNotice error={q.error} title="The decisions could not be loaded" onRetry={() => void q.refetch()} />
        ) : rows.length === 0 ? (
          <div className="rounded-xl border border-dashed border-line-strong bg-surface/60">
            <EmptyState
              size="sm"
              icon={<CheckCheck />}
              title={view === 'waiting' ? 'Nothing waits for you' : 'No last unit was sold twice yet'}
              description={
                view === 'waiting'
                  ? 'When Daraz or Amazon sells a last unit another channel already sold, the order to cancel appears here.'
                  : 'Owletly keeps one stock for every channel, so this is rare. Safety buffers on your fastest-selling products make it rarer still.'
              }
            />
          </div>
        ) : (
          <ul className="flex flex-col gap-3">
            {rows.map((d) => (
              <DecisionRow
                key={d.id}
                d={d}
                product={productLabel(catalog.byId.get(d.product_id))}
                canManage={access.canManage}
                onCancel={() => setDeciding({ d, kind: 'cancel' })}
                onKeep={() => setDeciding({ d, kind: 'keep' })}
              />
            ))}
          </ul>
        )}
        {deciding ? <DecideDialog d={deciding.d} kind={deciding.kind} onClose={() => setDeciding(null)} /> : null}
        <SafetyBufferDialog open={buffers} onClose={() => setBuffers(false)} canManage={access.canManage} />
      </ConnectPage>
    </Tabs>
  )
}

function Back() {
  return (
    <Link to="/apps" className="inline-flex items-center gap-1 text-sm text-fg-subtle outline-none hover:text-fg focus-visible:rounded-xs focus-visible:ring-2 focus-visible:ring-focus">
      <ArrowLeft className="size-3.5" aria-hidden="true" />
      Apps & channels
    </Link>
  )
}

function DecisionRow({ d, product, canManage, onCancel, onKeep }: { d: LastUnitDecision; product: string; canManage: boolean; onCancel: () => void; onKeep: () => void }) {
  const st = LAST_UNIT_STATUS[d.status]
  const ch = infoOf(d.loser_platform).short
  const orders = lastUnitOrders(d)
  return (
    <li className="flex flex-col gap-3 rounded-xl border border-line bg-surface p-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex min-w-0 items-start gap-3">
          <PlatformTile platform={d.loser_platform} size={32} />
          <div className="min-w-0">
            <p className="font-medium text-fg">{orders.loser} lost the last unit</p>
            <p className="text-sm text-fg-muted">{product}</p>
          </div>
        </div>
        <Badge tone={st.tone}>{st.label}</Badge>
      </div>
      <dl className="grid gap-x-6 gap-y-1 text-sm sm:grid-cols-2">
        <div>
          <dt className="sr-only">Why</dt>
          <dd className="text-fg-muted">{LAST_UNIT_RULE[d.rule]}</dd>
        </div>
        <div className="flex flex-wrap gap-x-3 sm:justify-end">
          <Link to={`/sales/orders/${d.winner_order_id}`} className="text-fg underline decoration-line-strong underline-offset-4 hover:decoration-fg">
            {orders.winner ? `Kept by ${orders.winner}` : 'Order that kept it'}
          </Link>
          <Link to={`/sales/orders/${d.loser_order_id}`} className="text-fg underline decoration-line-strong underline-offset-4 hover:decoration-fg">
            The {ch} order
          </Link>
        </div>
      </dl>
      <p className="text-sm text-fg">{lastUnitOutcome(d)}</p>
      {d.note ? <p className="text-xs text-fg-subtle">Note: {d.note}</p> : null}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="text-xs text-fg-subtle">
          <DateTime value={d.created_at} format="relative" />
          {d.decided_at ? (
            <>
              {' · decided '}
              <DateTime value={d.decided_at} format="relative" />
            </>
          ) : null}
        </span>
        {d.status === 'pending_approval' ? (
          <div className="flex flex-wrap gap-2">
            <Button size="sm" variant="ghost" disabled={!canManage} title={canManage ? undefined : NO_PERMISSION} onClick={onKeep}>
              Keep both
            </Button>
            <Button size="sm" variant="danger" icon={<Ban />} disabled={!canManage} title={canManage ? undefined : NO_PERMISSION} onClick={onCancel}>
              Cancel the {ch} order
            </Button>
          </div>
        ) : null}
      </div>
    </li>
  )
}

function DecideDialog({ d, kind, onClose }: { d: LastUnitDecision; kind: 'cancel' | 'keep'; onClose: () => void }) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const [note, setNote] = useState('')
  const [touched, setTouched] = useState(false)
  const ch = infoOf(d.loser_platform).short
  const orders = lastUnitOrders(d)
  const m = useOwletlyMutation((c) => (kind === 'cancel' ? connect.approveLastUnit(c, d.id, note.trim() || undefined) : connect.keepLastUnit(c, d.id, note.trim())), {
    onSuccess: (r) => {
      void qc.invalidateQueries({ queryKey: ['connect', 'last-unit'] })
      toast({ tone: 'ok', title: kind === 'cancel' ? `The ${ch} order is being cancelled` : 'Both orders kept', description: lastUnitOutcome(r) })
      onClose()
    },
    onError: (e) => {
      if (e.code === 'decision_closed') {
        void qc.invalidateQueries({ queryKey: ['connect', 'last-unit'] })
        toast({ tone: 'neutral', title: 'Already decided', description: problemMessage(e) })
        onClose()
      }
    },
  })
  const noteMissing = kind === 'keep' && touched && !note.trim()
  return (
    <Dialog
      open
      onClose={() => !m.isPending && onClose()}
      title={kind === 'cancel' ? `Cancel ${orders.loser}?` : 'Keep both orders?'}
      description={
        kind === 'cancel'
          ? `Owletly cancels it on ${ch} and in your order list. ${ch} may count a seller cancellation against your rating.`
          : `${orders.loser} and ${orders.winner ?? 'the order that kept the unit'} both stay. You need a second unit to fulfil both: say how, so your team knows.`
      }
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={m.isPending}>
            Not now
          </Button>
          <Button
            variant={kind === 'cancel' ? 'danger' : 'primary'}
            icon={kind === 'cancel' ? <PackageX /> : undefined}
            loading={m.isPending}
            onClick={() => {
              setTouched(true)
              if (kind === 'keep' && !note.trim()) return
              m.mutate()
            }}
          >
            {kind === 'cancel' ? `Cancel on ${ch}` : 'Keep both'}
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-3 pb-2">
        <Field
          label={kind === 'keep' ? 'How both are fulfilled' : 'Note (optional)'}
          required={kind === 'keep'}
          error={noteMissing ? 'Say how both orders will be fulfilled, for example “one more unit arrives Tuesday”.' : undefined}
        >
          <Textarea value={note} onChange={(e) => setNote(e.target.value)} rows={3} maxLength={500} />
        </Field>
        {m.error && m.error.code !== 'decision_closed' ? <ProblemNotice error={m.error} compact /> : null}
      </div>
    </Dialog>
  )
}
