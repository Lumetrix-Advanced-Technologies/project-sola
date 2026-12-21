import { useState, type ReactNode } from 'react'
import { Link, useNavigate, useParams } from 'react-router'
import { ArrowLeft, ChevronDown, MoreHorizontal, Pencil, RefreshCw, RotateCcw, Send, Trash2 } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { developer, developerKeys, type DeliveryStatus, type EndpointWithSecret, type WebhookDelivery, type WebhookEndpoint } from '@owletly/sdk/modules/developer'
import {
  Badge,
  Button,
  Card,
  CardBody,
  CardHeader,
  ConfirmDialog,
  DataTable,
  DateTime,
  Dialog,
  Drawer,
  EmptyState,
  JsonViewer,
  KeyValue,
  Menu,
  SkeletonText,
  StatusPill,
  Switch,
  cn,
  useToast,
  type Column,
} from '@owletly/ui'
import { DeveloperPage } from '../components/DeveloperPage'
import { EndpointDialog } from '../components/EndpointDialog'
import { SECRET_LOCK_REASON, SecretReveal } from '../components/SecretReveal'
import { NO_PERMISSION, useDeveloperAccess } from '../lib/access'
import { problemMessage, ProblemNotice } from '../lib/problem'
import { useDeliveries, useEndpoint, useEventTypes, useIntegrationsMode } from '../lib/queries'
import { TRIGGER_LABEL, deliveryLabel, endpointState, responseText, splitUrl } from '../lib/webhooks'

const FILTERS: [DeliveryStatus | '', string][] = [
  ['', 'All'],
  ['pending', 'Waiting'],
  ['succeeded', 'Delivered'],
  ['failed', 'Failed'],
  ['cancelled', 'Cancelled'],
]

/** /developer/webhooks/:endpointId — one endpoint: health, switch, events, secret rotation and its delivery log. */
export function Component() {
  const { endpointId = '' } = useParams()
  const q = useEndpoint(endpointId)
  const back = (
    <Link to="/developer/webhooks" className="inline-flex items-center gap-1.5 rounded-sm text-sm text-fg-subtle outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-focus">
      <ArrowLeft className="size-4" aria-hidden="true" />
      Webhooks
    </Link>
  )
  if (q.isError)
    return (
      <DeveloperPage title="Endpoint" crumbs={back} nav={false}>
        {q.error.status === 404 ? (
          <EmptyState title="Endpoint not found" description="It was deleted, or it belongs to another workspace." action={back} />
        ) : (
          <ProblemNotice error={q.error} title="This endpoint could not be loaded" onRetry={() => void q.refetch()} />
        )}
      </DeveloperPage>
    )
  if (!q.data)
    return (
      <DeveloperPage title="Endpoint" crumbs={back} nav={false}>
        <div role="status" aria-label="Loading the endpoint">
          <SkeletonText lines={6} />
        </div>
      </DeveloperPage>
    )
  return <EndpointView endpoint={q.data} back={back} />
}

function EndpointView({ endpoint: e, back }: { endpoint: WebhookEndpoint; back: ReactNode }) {
  const access = useDeveloperAccess()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const { toast } = useToast()
  const types = useEventTypes()
  const mode = useIntegrationsMode()
  const [dialog, setDialog] = useState<'edit' | 'rotate' | 'delete' | null>(null)
  const [rotated, setRotated] = useState<EndpointWithSecret | null>(null)
  const [stored, setStored] = useState(false)
  const st = endpointState(e)
  const { host, rest } = splitUrl(e.url)
  const can = access.canManageHooks
  const refresh = () => void qc.invalidateQueries({ queryKey: developerKeys.endpoints() })

  const toggle = useOwletlyMutation((c, on: boolean) => developer.updateEndpoint(c, e.id, { enabled: on, version: e.version }), {
    onSuccess: (n) => {
      qc.setQueryData([...developerKeys.endpoints(), e.id], n)
      refresh()
      toast(n.status === 'active' ? { tone: 'ok', title: 'Endpoint on', description: 'New events are sent again. Failed deliveries can be sent again from the log.' } : { tone: 'neutral', title: 'Endpoint off', description: 'Nothing is sent until you switch it on.' })
    },
    onError: (err) => toast({ tone: 'down', title: 'Not changed', description: problemMessage(err) }),
  })
  const test = useOwletlyMutation((c) => developer.sendTest(c, e.id), {
    onSuccess: () => {
      toast({ tone: 'ok', title: 'Test event queued', description: 'It shows in the log below in a moment.' })
      void qc.invalidateQueries({ queryKey: [...developerKeys.endpoints(), e.id, 'deliveries'] })
    },
    onError: (err) => toast({ tone: 'down', title: 'No test sent', description: problemMessage(err) }),
  })
  const rotate = useOwletlyMutation((c) => developer.rotateSecret(c, e.id), {
    onSuccess: (r) => {
      setRotated(r)
      setStored(false)
      refresh()
    },
  })
  const remove = useOwletlyMutation((c) => developer.deleteEndpoint(c, e.id), {
    onSuccess: () => {
      toast({ tone: 'neutral', title: 'Endpoint deleted' })
      refresh()
      navigate('/developer/webhooks', { replace: true })
    },
  })

  return (
    <DeveloperPage
      nav={false}
      crumbs={back}
      title={<span className="break-all font-mono text-xl">{host}</span>}
      description={e.description || 'A webhook endpoint.'}
      meta={<StatusPill status={st.pill} label={st.label} title={st.detail} />}
      actions={
        <div className="flex flex-wrap items-center gap-2">
          <Button
            variant="secondary"
            icon={<Send />}
            loading={test.isPending}
            disabled={!can || st.disabled}
            title={!can ? NO_PERMISSION : st.disabled ? 'Switch the endpoint on first' : 'Sends a connect.webhook_endpoint.tested event'}
            onClick={() => test.mutate()}
          >
            Send test event
          </Button>
          <Menu
            align="end"
            width={240}
            items={[
              { id: 'edit', label: 'Edit address and events', icon: <Pencil />, disabled: !can, onSelect: () => setDialog('edit') },
              { id: 'rotate', label: 'Rotate signing secret', icon: <RefreshCw />, disabled: !can, onSelect: () => setDialog('rotate') },
              { type: 'separator', id: 'sep' },
              { id: 'delete', label: 'Delete endpoint', icon: <Trash2 />, danger: true, disabled: !can, onSelect: () => setDialog('delete') },
            ]}
            trigger={(p) => (
              <Button {...p} variant="secondary" icon={<MoreHorizontal />} iconEnd={<ChevronDown />} aria-label="More endpoint actions">
                <span className="sr-only sm:not-sr-only">More</span>
              </Button>
            )}
          />
        </div>
      }
    >
      {st.disabled ? (
        <div role="status" className={cn('flex flex-wrap items-start gap-3 rounded-lg border px-4 py-3 text-sm', e.disabled_reason === 'owner' ? 'border-line bg-surface-2' : 'border-down/25 bg-down/6')}>
          <div className="min-w-0 flex-1 basis-64">
            <p className="font-medium text-fg">{st.label}</p>
            <p className="mt-0.5 text-fg-muted">
              {st.detail}
              {e.disabled_at ? (
                <>
                  {' '}
                  (since <DateTime value={e.disabled_at} />)
                </>
              ) : null}
            </p>
          </div>
          {e.disabled_reason !== 'ops' ? (
            <Button size="sm" variant="primary" loading={toggle.isPending} disabled={!can} title={can ? undefined : NO_PERMISSION} onClick={() => toggle.mutate(true)}>
              Switch it on again
            </Button>
          ) : null}
        </div>
      ) : null}

      <div className="grid items-start gap-6 lg:grid-cols-[minmax(0,1fr)_320px]">
        <DeliveryLog endpoint={e} canManage={can} />
        <aside className="flex min-w-0 flex-col gap-4" aria-label="Endpoint details">
          <Card>
            <CardBody className="flex flex-col gap-3 pt-5">
              <div className="flex items-center justify-between gap-3">
                <div>
                  <p id="ep-on" className="text-sm font-medium text-fg">
                    Sending
                  </p>
                  <p id="ep-on-help" className="text-xs text-fg-subtle">
                    {e.status === 'active' ? 'New events go to this endpoint.' : 'Off: nothing is sent.'}
                  </p>
                </div>
                <Switch
                  checked={e.status === 'active'}
                  onCheckedChange={(v) => toggle.mutate(v)}
                  disabled={!can || toggle.isPending || e.disabled_reason === 'ops'}
                  aria-label="Send events to this endpoint"
                  aria-describedby="ep-on-help"
                  tone="product"
                />
              </div>
              <KeyValue
                items={[
                  { label: 'Address', value: <span className="break-all">{host}{rest}</span>, mono: true, copy: e.url },
                  { label: 'Signing secret', value: e.secret_hint, mono: true },
                  { label: 'Last delivered', value: e.last_success_at ? <DateTime value={e.last_success_at} format="relative" /> : 'Never' },
                  { label: 'Last failure', value: e.last_failure_at ? <DateTime value={e.last_failure_at} format="relative" /> : 'None' },
                  ...(e.consecutive_failures ? [{ label: 'Failures in a row', value: e.consecutive_failures }] : []),
                  { label: 'Created', value: <DateTime value={e.created_at} format="date" /> },
                ]}
              />
              {e.last_error ? <p className="rounded-md bg-surface-2 px-3 py-2 font-mono text-xs text-fg-muted">{e.last_error}</p> : null}
            </CardBody>
          </Card>
          <Card>
            <CardHeader title="Events" description={`${e.event_types.length} chosen`} actions={can ? <Button size="sm" variant="ghost" icon={<Pencil />} onClick={() => setDialog('edit')}>Change</Button> : undefined} />
            <CardBody className="pt-0">
              <ul className="flex flex-wrap gap-1.5">
                {e.event_types.map((t) => (
                  <li key={t}>
                    <Badge className="font-mono">{t}</Badge>
                  </li>
                ))}
              </ul>
            </CardBody>
          </Card>
        </aside>
      </div>

      <EndpointDialog open={dialog === 'edit'} onClose={() => setDialog(null)} endpoint={e} types={types.data?.data} mode={mode} />
      <ConfirmDialog
        open={dialog === 'rotate'}
        onClose={() => setDialog(null)}
        title="Rotate the signing secret?"
        description="owletly creates a new secret and shows it once. The current secret keeps signing for 24 hours alongside the new one, so you have a day to update your receiver."
        confirmLabel="Rotate secret"
        onConfirm={async () => {
          try {
            await rotate.mutateAsync()
          } catch (err) {
            throw new Error(problemMessage(err), { cause: err })
          }
        }}
      />
      <ConfirmDialog
        open={dialog === 'delete'}
        onClose={() => setDialog(null)}
        title="Delete this endpoint?"
        description={`owletly stops sending to ${host} at once, and its delivery log is deleted with it. This cannot be undone.`}
        confirmLabel="Delete endpoint"
        tone="danger"
        onConfirm={async () => {
          try {
            await remove.mutateAsync()
          } catch (err) {
            throw new Error(problemMessage(err), { cause: err })
          }
        }}
      />
      {rotated ? (
        <Dialog
          open
          dismissible={false}
          onClose={() => setRotated(null)}
          lockedReason={stored ? undefined : SECRET_LOCK_REASON}
          title="New signing secret"
          description="Put it in your receiver within 24 hours; until then both secrets sign every delivery."
          footer={
            <Button variant="primary" disabled={!stored} onClick={() => setRotated(null)}>
              Done
            </Button>
          }
        >
          <p className="sr-only" role="status">
            Secret rotated. Copy the new secret now; it is shown only once.
          </p>
          <SecretReveal secret={rotated.secret} label="Signing secret" lostHint="If you lose it, rotate again." acknowledged={stored} onAcknowledge={setStored} />
        </Dialog>
      ) : null}
    </DeveloperPage>
  )
}

function DeliveryLog({ endpoint: e, canManage }: { endpoint: WebhookEndpoint; canManage: boolean }) {
  const [status, setStatus] = useState<DeliveryStatus | ''>('')
  const [open, setOpen] = useState<WebhookDelivery | null>(null)
  const list = useDeliveries(e.id, status)
  const columns: Column<WebhookDelivery>[] = [
    {
      id: 'event',
      header: 'Event',
      cell: (d) => (
        <div className="flex min-w-0 flex-col gap-0.5">
          <code className="break-all font-mono text-xs text-fg">{d.event_type}</code>
          <span className="text-xs text-fg-subtle">
            <DateTime value={d.occurred_at} format="relative" />
            {d.trigger !== 'event' ? ` · ${TRIGGER_LABEL[d.trigger]}` : ''}
          </span>
          {/* phones: status and response under the event (those columns are hidden below md) */}
          <span className="flex flex-wrap items-center gap-1.5 md:hidden">
            <Badge tone={deliveryLabel(d).tone}>{deliveryLabel(d).label}</Badge>
            <span className="text-xs tabular-nums text-fg-subtle">{responseText(d)}</span>
          </span>
        </div>
      ),
    },
    {
      id: 'status',
      header: 'Status',
      hideOnMobile: true,
      cell: (d) => {
        const s = deliveryLabel(d)
        return <Badge tone={s.tone}>{s.label}</Badge>
      },
    },
    { id: 'attempts', header: 'Attempts', align: 'right', hideOnMobile: true, cell: (d) => <span className="tabular-nums text-fg-muted">{d.attempts}</span> },
    { id: 'response', header: 'Response', hideOnMobile: true, cell: (d) => <span className={cn('whitespace-nowrap tabular-nums', d.response_status && d.response_status < 300 ? 'text-fg-muted' : 'text-fg-subtle')}>{responseText(d)}</span> },
  ]
  return (
    <Card className="min-w-0">
      <CardHeader title="Delivery log" description="Every attempt to send an event here, newest first. Kept for 30 days." />
      <CardBody className="flex flex-col gap-3 pt-0">
        <div role="group" aria-label="Show deliveries" className="flex flex-wrap gap-1">
          {FILTERS.map(([id, label]) => (
            <button
              key={id}
              type="button"
              aria-pressed={status === id}
              onClick={() => setStatus(id)}
              className={cn(
                'owl-press inline-flex h-8 items-center rounded-full border px-3 text-sm outline-none focus-visible:ring-2 focus-visible:ring-focus',
                status === id ? 'border-product bg-product-soft font-medium text-fg' : 'border-line text-fg-muted hover:border-line-strong hover:text-fg',
              )}
            >
              {label}
            </button>
          ))}
        </div>
        {list.isError ? (
          <ProblemNotice error={list.error} title="The log could not be loaded" onRetry={list.refetch} />
        ) : (
          <DataTable
            columns={columns}
            rows={list.rows}
            loading={list.isPending}
            getRowId={(d) => d.id}
            onRowClick={(d) => setOpen(d)}
            hasMore={list.hasMore}
            onLoadMore={list.loadMore}
            loadingMore={list.loadingMore}
            density="compact"
            caption="Deliveries"
            empty={<p className="py-8 text-center text-sm text-fg-muted">{status ? 'No deliveries in this state.' : 'Nothing sent yet. Send a test event to see one here.'}</p>}
          />
        )}
      </CardBody>
      <DeliveryDrawer delivery={open} endpointDisabled={e.status !== 'active'} canManage={canManage} onClose={() => setOpen(null)} />
    </Card>
  )
}

function DeliveryDrawer({ delivery, endpointDisabled, canManage, onClose }: { delivery: WebhookDelivery | null; endpointDisabled: boolean; canManage: boolean; onClose: () => void }) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const detail = useOwletlyQuery(['developer', 'webhook-delivery', delivery?.id ?? ''], (c, { signal }) => developer.getDelivery(c, delivery!.id, { signal }), {
    enabled: Boolean(delivery),
    staleTime: 5_000,
  })
  const replay = useOwletlyMutation((c) => developer.replayDelivery(c, delivery!.id), {
    onSuccess: () => {
      toast({ tone: 'ok', title: 'Sent again', description: 'A new delivery with the same event id is on its way.' })
      void qc.invalidateQueries({ queryKey: [...developerKeys.endpoints(), delivery!.endpoint_id, 'deliveries'] })
      onClose()
    },
  })
  const d = detail.data ?? delivery
  const s = d ? deliveryLabel(d) : null
  return (
    <Drawer
      open={Boolean(delivery)}
      onClose={onClose}
      title={d ? <code className="font-mono text-base">{d.event_type}</code> : 'Delivery'}
      description={d ? <>Event {d.event_id.slice(0, 8)}… · <DateTime value={d.occurred_at} /></> : undefined}
      width={560}
      footer={
        d && d.status !== 'pending' ? (
          <Button
            variant="primary"
            icon={<RotateCcw />}
            loading={replay.isPending}
            disabled={!canManage || endpointDisabled}
            title={!canManage ? NO_PERMISSION : endpointDisabled ? 'Switch the endpoint on first' : undefined}
            onClick={() => replay.mutate()}
          >
            Send again
          </Button>
        ) : undefined
      }
    >
      {d && s ? (
        <div className="flex flex-col gap-4 px-5 py-4">
          {replay.error ? <ProblemNotice error={replay.error} title="Not sent again" /> : null}
          {endpointDisabled && d.status !== 'pending' ? <p className="text-sm text-fg-muted">The endpoint is off: switch it on to send this again.</p> : null}
          <KeyValue
            items={[
              { label: 'Status', value: <Badge tone={s.tone}>{s.label}</Badge> },
              { label: 'Attempts', value: d.attempts },
              { label: 'Response', value: responseText(d) },
              ...(d.next_attempt_at && d.status === 'pending' ? [{ label: 'Next attempt', value: <DateTime value={d.next_attempt_at} format="relative" /> }] : []),
              ...(d.delivered_at ? [{ label: 'Delivered', value: <DateTime value={d.delivered_at} /> }] : []),
              { label: 'Sent because', value: TRIGGER_LABEL[d.trigger] },
              { label: 'Event id', value: d.event_id, mono: true, copy: d.event_id },
              { label: 'Delivery id', value: d.id, mono: true, copy: d.id },
            ]}
          />
          {d.last_error ? <p className="rounded-md bg-down/6 px-3 py-2 font-mono text-xs text-down">{d.last_error}</p> : null}
          {detail.isPending ? (
            <SkeletonText lines={4} />
          ) : detail.isError ? (
            <ProblemNotice error={detail.error} title="The details could not be loaded" />
          ) : (
            <>
              {d.attempt_log?.length ? (
                <section aria-labelledby="att-h">
                  <h3 id="att-h" className="mb-1.5 text-sm font-medium text-fg">
                    Attempts
                  </h3>
                  <ol className="flex flex-col divide-y divide-line rounded-md border border-line text-xs">
                    {d.attempt_log.map((a, i) => (
                      <li key={`${a.at}-${i}`} className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-0.5 px-3 py-1.5">
                        <DateTime value={a.at} className="text-fg-muted" />
                        <span className={cn('tabular-nums', a.status && a.status < 300 ? 'text-ok' : 'text-down')}>
                          {a.status ?? 'No answer'} · {a.ms} ms
                        </span>
                        {a.error ? <span className="w-full truncate font-mono text-fg-subtle">{a.error}</span> : null}
                      </li>
                    ))}
                  </ol>
                </section>
              ) : null}
              {d.payload ? (
                <section aria-labelledby="payload-h">
                  <h3 id="payload-h" className="mb-1.5 text-sm font-medium text-fg">
                    What was sent
                  </h3>
                  <JsonViewer value={d.payload} expandDepth={2} />
                </section>
              ) : null}
            </>
          )}
        </div>
      ) : null}
    </Drawer>
  )
}
