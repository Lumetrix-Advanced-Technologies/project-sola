import { useState } from 'react'
import { History, PencilLine, RefreshCw, Warehouse } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { connect, connectKeys, type ChannelStockLine } from '@owletly/sdk/modules/connect'
import { Badge, Button, Card, CardBody, CardHeader, DateTime, Dialog, Drawer, EmptyState, Field, Input, Skeleton, Textarea, useToast } from '@owletly/ui'
import { NO_PERMISSION } from '../../lib/access'
import { infoOf } from '../../lib/platforms'
import { ProblemNotice } from '../../lib/problem'
import { productLabel, useCatalog } from '../../lib/queries'
import type { DetailProps } from './types'

/** Where a channel-held count came from, in the owner's words. */
export const CHANNEL_QTY_SOURCE: Record<string, string> = {
  channel: 'read from the channel',
  order: 'lowered by an order',
  owner: 'corrected by hand',
  '': 'not known yet',
}

/** A count typed by the owner: a whole number, 0 or more (the API takes a number). Exported for tests. */
export function parseQty(v: string): number | null {
  const t = v.trim()
  return /^\d+$/.test(t) ? Number(t) : null
}

/**
 * Stock the channel holds in its own warehouses (Amazon FBA, Daraz FBD; NEW-23, P2l), tracked apart from your own stock
 * as a stock location: orders the channel fulfils lower it, not your warehouse. Owletly reads the channel's own counts;
 * the owner corrects one by hand (reason required, audited) when they differ.
 */
export default function ChannelStockTab({ connection: c, canManage }: DetailProps) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const name = infoOf(c.platform).short
  const q = useOwletlyQuery(connectKeys.channelStock(c.id), (cl, { signal }) => connect.channelStock(cl, c.id, { signal }), { staleTime: 15_000 })
  const catalog = useCatalog()
  const [correcting, setCorrecting] = useState<ChannelStockLine | null>(null)
  const [history, setHistory] = useState<ChannelStockLine | null>(null)
  const refresh = useOwletlyMutation((cl) => connect.refreshChannelStock(cl, c.id), {
    onSuccess: (loc) => {
      qc.setQueryData(connectKeys.channelStock(c.id), loc)
      toast({ tone: 'ok', title: 'Counts read from the channel', description: `${loc.lines.length} ${loc.lines.length === 1 ? 'listing' : 'listings'} updated.` })
    },
    onError: () => toast({ tone: 'down', title: `${name} did not answer`, description: 'The last counts stay. Try again in a minute.' }),
  })
  const lines = q.data?.lines ?? []

  return (
    <div className="flex flex-col gap-4">
      <Card>
        <CardHeader
          title={
            <span className="flex items-center gap-2">
              <Warehouse className="size-4 text-fg-subtle" aria-hidden="true" />
              {q.data?.name ?? `${name} fulfilment`}
            </span>
          }
          description={`Stock you sent to ${name}’s warehouses. It is counted apart from your own stock: orders ${name} ships lower this count, never your warehouse.`}
          actions={
            <Button size="sm" variant="secondary" icon={<RefreshCw />} loading={refresh.isPending} disabled={!canManage || c.status !== 'active'} title={canManage ? undefined : NO_PERMISSION} onClick={() => refresh.mutate()}>
              Read counts now
            </Button>
          }
        />
        {q.isPending ? (
          <CardBody>
            <Skeleton className="h-24 rounded-lg" />
          </CardBody>
        ) : q.isError ? (
          <CardBody>
            <ProblemNotice error={q.error} title="The channel’s stock could not be loaded" compact onRetry={() => void q.refetch()} />
          </CardBody>
        ) : lines.length === 0 ? (
          <CardBody>
            <EmptyState size="sm" title={`No listing is stocked by ${name}`} description={`Listings ${name} fulfils from its own warehouses appear here once they are linked.`} />
          </CardBody>
        ) : (
          <ul className="divide-y divide-line border-t border-line" aria-label={`Stock held by ${name}`}>
            {lines.map((l) => (
              <li key={l.link_id} className="flex flex-wrap items-center justify-between gap-3 px-5 py-3">
                <div className="min-w-0">
                  <p className="truncate font-medium text-fg">{l.product_id ? productLabel(catalog.byId.get(l.product_id)) : l.title || l.external_sku || l.external_variant_id}</p>
                  <p className="text-xs text-fg-subtle">
                    {l.external_sku ? `${l.external_sku} · ` : ''}
                    {CHANNEL_QTY_SOURCE[l.source ?? ''] ?? l.source}
                    {l.updated_at ? (
                      <>
                        {', '}
                        <DateTime value={l.updated_at} format="relative" />
                      </>
                    ) : null}
                  </p>
                </div>
                <div className="flex items-center gap-2">
                  {l.qty === undefined ? <Badge>Unknown</Badge> : <span className="font-display text-lg font-semibold tabular-nums text-fg">{l.qty}</span>}
                  <Button size="sm" variant="ghost" icon={<History />} aria-label={`Corrections of ${l.external_sku || l.external_variant_id}`} onClick={() => setHistory(l)} />
                  <Button size="sm" variant="secondary" icon={<PencilLine />} disabled={!canManage} title={canManage ? undefined : NO_PERMISSION} onClick={() => setCorrecting(l)}>
                    Correct
                  </Button>
                </div>
              </li>
            ))}
          </ul>
        )}
      </Card>
      {correcting ? <CorrectDialog connectionId={c.id} line={correcting} channel={name} onClose={() => setCorrecting(null)} /> : null}
      <HistoryDrawer line={history} onClose={() => setHistory(null)} />
    </div>
  )
}

function CorrectDialog({ connectionId, line, channel, onClose }: { connectionId: string; line: ChannelStockLine; channel: string; onClose: () => void }) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const [qty, setQty] = useState(line.qty ?? '')
  const [reason, setReason] = useState('')
  const [touched, setTouched] = useState(false)
  const n = parseQty(qty)
  const m = useOwletlyMutation((cl) => connect.correctChannelStock(cl, line.link_id, n!, reason.trim()), {
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: connectKeys.channelStock(connectionId) })
      void qc.invalidateQueries({ queryKey: ['connect', 'channel-stock-history', line.link_id] })
      toast({ tone: 'ok', title: 'Count corrected', description: 'Your correction and its reason are recorded.' })
      onClose()
    },
  })
  return (
    <Dialog
      open
      onClose={() => !m.isPending && onClose()}
      title={`Correct the count at ${channel}`}
      description="Use the count in the channel’s own report. Your own warehouses do not change."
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
              if (n !== null && reason.trim()) m.mutate()
            }}
          >
            Save the count
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-3 pb-2">
        <Field label="Units at the channel" required error={touched && n === null ? 'A whole number, 0 or more.' : undefined}>
          <Input value={qty} onChange={(e) => setQty(e.target.value)} inputMode="numeric" className="max-w-32" autoFocus />
        </Field>
        <Field label="Reason" required error={touched && !reason.trim() ? 'Say why, for example “FBA inventory report, 7 Dec”.' : undefined}>
          <Textarea value={reason} onChange={(e) => setReason(e.target.value)} rows={2} maxLength={300} />
        </Field>
        {m.error ? <ProblemNotice error={m.error} compact /> : null}
      </div>
    </Dialog>
  )
}

function HistoryDrawer({ line, onClose }: { line: ChannelStockLine | null; onClose: () => void }) {
  const q = useOwletlyQuery(['connect', 'channel-stock-history', line?.link_id ?? ''], (cl, { signal }) => connect.channelStockHistory(cl, line!.link_id, { signal }), { enabled: Boolean(line) })
  return (
    <Drawer open={Boolean(line)} onClose={onClose} title="Corrections by hand" description={line ? line.external_sku || line.external_variant_id : undefined}>
      {q.isPending ? (
        <Skeleton className="h-16 rounded-lg" />
      ) : q.isError ? (
        <ProblemNotice error={q.error} compact />
      ) : (q.data?.data ?? []).length === 0 ? (
        <p className="text-sm text-fg-muted">No corrections yet.</p>
      ) : (
        <ul className="flex flex-col divide-y divide-line">
          {q.data!.data.map((h) => (
            <li key={h.id} className="py-2.5 text-sm">
              <p className="font-medium text-fg">
                {h.before_qty ?? '?'} → {h.after_qty}
              </p>
              <p className="text-fg-muted">{h.reason}</p>
              <p className="text-xs text-fg-subtle">
                <DateTime value={h.created_at} format="datetime" />
              </p>
            </li>
          ))}
        </ul>
      )}
    </Drawer>
  )
}
