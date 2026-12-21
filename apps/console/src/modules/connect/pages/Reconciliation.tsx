import { useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { ArrowLeft, CheckCheck, RotateCw } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { connect, connectKeys, type ReconciliationItem } from '@owletly/sdk/modules/connect'
import { Badge, Button, DateTime, Dialog, EmptyState, Field, Money, Select, Skeleton, TabList, Tabs, Textarea, useToast } from '@owletly/ui'
import { NO_PERMISSION, useConnectAccess } from '../lib/access'
import { RECON_REASON, RECON_STATUS, reconActions, reconDetail } from '../lib/decisions'
import { connectionName } from '../lib/platforms'
import { problemMessage, ProblemNotice } from '../lib/problem'
import { useConnections } from '../lib/queries'
import { ConnectPage, PlatformTile } from '../components/bits'

type View = 'open' | 'all'

/**
 * Settlement lines Owletly could not book by itself (NEW-12, P2h): gateways' settlement reports are imported and fees
 * (also fees kept on refunds) booked automatically; what does not match an order waits here for a person, who books it
 * as reported, ignores it, or fixes the cause and matches it again (recovery).
 */
export function Component() {
  const access = useConnectAccess()
  const [params, setParams] = useSearchParams()
  const view: View = params.get('view') === 'all' ? 'all' : 'open'
  const connectionId = params.get('connection') ?? ''
  const filter = { status: view === 'open' ? ('open' as const) : undefined, connection_id: connectionId || undefined }
  const q = useOwletlyQuery(connectKeys.reconciliation(filter), (c, { signal }) => connect.listReconciliation(c, filter, { signal }))
  const conns = useConnections()
  const byId = new Map((conns.data?.data ?? []).map((c) => [c.id, c]))
  const [acting, setActing] = useState<{ item: ReconciliationItem; kind: 'accept' | 'ignore' } | null>(null)
  const qc = useQueryClient()
  const { toast } = useToast()
  const retry = useOwletlyMutation((c, i: ReconciliationItem) => connect.retryReconciliation(c, i.id), {
    onSuccess: (r) => {
      void qc.invalidateQueries({ queryKey: ['connect', 'reconciliation'] })
      toast(
        r.status === 'resolved'
          ? { tone: 'ok', title: 'Matched and booked', description: 'The line now matches its order.' }
          : { tone: 'neutral', title: 'Still not matching', description: RECON_REASON[r.reason]?.help },
      )
    },
    onError: (e) => toast({ tone: 'down', title: 'Not matched', description: problemMessage(e) }),
  })
  const set = (k: string, v: string) =>
    setParams(
      (p) => {
        const n = new URLSearchParams(p)
        if (v) n.set(k, v)
        else n.delete(k)
        return n
      },
      { replace: true },
    )
  const rows = q.data?.data ?? []

  return (
    <Tabs value={view} onValueChange={(v) => set('view', v === 'all' ? 'all' : '')} className="contents">
      <ConnectPage
        crumbs={
          <Link to="/apps" className="inline-flex items-center gap-1 text-sm text-fg-subtle outline-none hover:text-fg focus-visible:rounded-xs focus-visible:ring-2 focus-visible:ring-focus">
            <ArrowLeft className="size-3.5" aria-hidden="true" />
            Apps & channels
          </Link>
        }
        title="Settlement reconciliation"
        description="Owletly imports your payment gateways’ settlement reports and books their fees, including fees kept on refunds, by itself. A line it cannot match to an order waits here for you."
        header={
          <div className="flex flex-wrap items-end justify-between gap-3">
            <TabList
              aria-label="Which lines"
              items={[
                { value: 'open', label: 'Waiting for you', count: view === 'open' && rows.length ? rows.length : undefined },
                { value: 'all', label: 'All lines' },
              ]}
            />
            <Select
              aria-label="Channel"
              value={connectionId}
              onChange={(e) => set('connection', e.target.value)}
              options={[{ value: '', label: 'Every channel' }, ...(conns.data?.data ?? []).map((c) => ({ value: c.id, label: connectionName(c) }))]}
              className="mb-1 w-56"
            />
          </div>
        }
      >
        {q.isPending ? (
          <div className="flex flex-col gap-3">
            <Skeleton className="h-24 rounded-xl" />
            <Skeleton className="h-24 rounded-xl" />
          </div>
        ) : q.isError ? (
          <ProblemNotice error={q.error} title="The queue could not be loaded" onRetry={() => void q.refetch()} />
        ) : rows.length === 0 ? (
          <div className="rounded-xl border border-dashed border-line-strong bg-surface/60">
            <EmptyState
              size="sm"
              icon={<CheckCheck />}
              title={view === 'open' ? 'Every settlement line is booked' : 'No settlement lines yet'}
              description="Import a gateway’s settlement report from a channel’s Money tab, or let Owletly read it from the gateway."
            />
          </div>
        ) : (
          <ul className="flex flex-col gap-3">
            {rows.map((i) => {
              const r = RECON_REASON[i.reason] ?? { title: i.reason, help: '' }
              const st = RECON_STATUS[i.status]
              const can = reconActions(i)
              const c = byId.get(i.connection_id)
              return (
                <li key={i.id} className="flex flex-col gap-3 rounded-xl border border-line bg-surface p-4">
                  <div className="flex flex-wrap items-start justify-between gap-3">
                    <div className="flex min-w-0 items-start gap-3">
                      {c ? <PlatformTile platform={c.platform} size={32} /> : null}
                      <div className="min-w-0">
                        <p className="font-medium text-fg">
                          {r.title}
                          {i.external_order_id ? <span className="font-normal text-fg-muted"> · order {i.external_order_id}</span> : null}
                        </p>
                        <p className="text-sm text-fg-muted">
                          {c ? (
                            <Link to={`/apps/connections/${c.id}?tab=money`} className="underline decoration-line-strong underline-offset-4 hover:decoration-fg">
                              {connectionName(c)}
                            </Link>
                          ) : null}
                          {c ? ' · ' : ''}
                          <DateTime value={i.created_at} format="date" />
                          {i.attempts > 0 ? ` · matched ${i.attempts} ${i.attempts === 1 ? 'time' : 'times'}` : ''}
                        </p>
                      </div>
                    </div>
                    <Badge tone={st.tone}>{st.label}</Badge>
                  </div>
                  <dl className="grid grid-cols-2 gap-2 text-sm sm:grid-cols-4">
                    <Amount label="Sale" minor={i.gross_minor} currency={i.currency} />
                    <Amount label="Fee" minor={i.fee_minor} currency={i.currency} />
                    <Amount label="Refund" minor={i.refund_minor} currency={i.currency} />
                    {i.expected_minor !== undefined ? <Amount label="Owletly expected" minor={i.expected_minor} currency={i.currency} /> : null}
                  </dl>
                  {reconDetail(i) ? <p className="text-sm text-fg">{reconDetail(i)}</p> : null}
                  {i.status === 'open' ? <p className="text-sm text-fg-muted">{r.help}</p> : i.resolution ? <p className="text-sm text-fg-muted">Note: {i.resolution}</p> : null}
                  {i.status === 'open' ? (
                    <div className="flex flex-wrap justify-end gap-2">
                      {can.retry ? (
                        <Button size="sm" variant="ghost" icon={<RotateCw />} loading={retry.isPending && retry.variables?.id === i.id} disabled={!access.canManage} title={access.canManage ? undefined : NO_PERMISSION} onClick={() => retry.mutate(i)}>
                          Match again
                        </Button>
                      ) : null}
                      <Button size="sm" variant="secondary" disabled={!access.canManage} title={access.canManage ? undefined : NO_PERMISSION} onClick={() => setActing({ item: i, kind: 'ignore' })}>
                        Ignore
                      </Button>
                      {can.accept ? (
                        <Button size="sm" variant="primary" disabled={!access.canManage} title={access.canManage ? undefined : NO_PERMISSION} onClick={() => setActing({ item: i, kind: 'accept' })}>
                          Book as reported
                        </Button>
                      ) : null}
                    </div>
                  ) : null}
                </li>
              )
            })}
          </ul>
        )}
        {acting ? <DecideDialog item={acting.item} kind={acting.kind} onClose={() => setActing(null)} /> : null}
      </ConnectPage>
    </Tabs>
  )
}

function Amount({ label, minor, currency }: { label: string; minor: number; currency: string }) {
  return (
    <div className="rounded-md bg-surface-2 px-2.5 py-1.5">
      <dt className="text-xs text-fg-subtle">{label}</dt>
      <dd>
        <Money minor={minor} currency={currency} fraction="auto" className="text-fg" />
      </dd>
    </div>
  )
}

function DecideDialog({ item, kind, onClose }: { item: ReconciliationItem; kind: 'accept' | 'ignore'; onClose: () => void }) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const [note, setNote] = useState('')
  const [touched, setTouched] = useState(false)
  const m = useOwletlyMutation((c) => (kind === 'accept' ? connect.acceptReconciliation(c, item.id, note.trim()) : connect.ignoreReconciliation(c, item.id, note.trim())), {
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['connect', 'reconciliation'] })
      void qc.invalidateQueries({ queryKey: ['connect', 'settlements'] })
      toast({ tone: 'ok', title: kind === 'accept' ? 'Booked as reported' : 'Ignored', description: kind === 'accept' ? 'The entry is in your books with your note.' : 'Nothing was booked. Your note is kept.' })
      onClose()
    },
  })
  const missing = touched && !note.trim()
  return (
    <Dialog
      open
      onClose={() => !m.isPending && onClose()}
      title={kind === 'accept' ? 'Book this line as reported?' : 'Ignore this line?'}
      description={
        kind === 'accept'
          ? 'Owletly books the money the gateway reported. A difference from the order goes to other income or a small expense, with your note.'
          : 'Nothing is booked for this line. Use this when the line is not yours or was handled another way.'
      }
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={m.isPending}>
            Cancel
          </Button>
          <Button
            variant="primary"
            loading={m.isPending}
            onClick={() => {
              setTouched(true)
              if (note.trim()) m.mutate()
            }}
          >
            {kind === 'accept' ? 'Book it' : 'Ignore it'}
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-3 pb-2">
        <Field label="Note" required help="Your accountant reads it in the books." error={missing ? 'Say why, so your accountant knows.' : undefined}>
          <Textarea value={note} onChange={(e) => setNote(e.target.value)} rows={3} maxLength={500} />
        </Field>
        {m.error ? <ProblemNotice error={m.error} compact /> : null}
      </div>
    </Dialog>
  )
}
