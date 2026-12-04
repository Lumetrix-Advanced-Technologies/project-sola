import { useState, type ReactNode } from 'react'
import type { EventRecord } from '@owletly/sdk/modules/ops'
import { Badge, DataTable, DateTime, Drawer, JsonViewer, KeyValue, type Column } from '@owletly/ui'
import { ModuleName } from './ModuleName'
import { TenantRef, useTenantLookup } from '../lib/tenants'

/** Delivery state of an outbox row, or the consume state of an inbox row. */
export function DeliveryBadge({ e }: { e: EventRecord }) {
  if (e.consume_status) return e.consume_status === 'dead' ? <Badge tone="down">Dead letter</Badge> : <Badge tone="ok">Processed</Badge>
  if (e.published_at) return <Badge tone="ok">Published</Badge>
  if (e.last_error) return <Badge tone="degraded">Retrying ({e.attempts})</Badge>
  return <Badge>Pending</Badge>
}

export interface EventsTableProps {
  rows: EventRecord[] | undefined
  loading?: boolean
  hasMore?: boolean
  onLoadMore?: () => void
  loadingMore?: boolean
  /** Hide the source column (inside one module's tab). */
  hideSource?: boolean
  empty?: ReactNode
}

/** Recent events, newest first; a row opens the full envelope and payload. */
export function EventsTable({ rows, loading, hasMore, onLoadMore, loadingMore, hideSource, empty }: EventsTableProps) {
  const [open, setOpen] = useState<EventRecord | null>(null)
  const { byId } = useTenantLookup()
  const consumed = rows?.some((r) => r.consumer)
  const columns: Column<EventRecord>[] = [
    { id: 'type', header: 'Event', cell: (e) => <span className="font-mono text-xs text-fg">{e.type}</span> },
    ...(hideSource ? [] : [{ id: 'source', header: 'Source', hideOnMobile: true, cell: (e: EventRecord) => <ModuleName id={e.source} showId={false} /> }]),
    ...(consumed ? [{ id: 'consumer', header: 'Consumer', hideOnMobile: true, cell: (e: EventRecord) => <span className="font-mono text-xs text-fg-muted">{e.consumer}</span> }] : []),
    { id: 'tenant', header: 'Tenant', hideOnMobile: true, cell: (e) => <TenantRef id={e.tenant_id} byId={byId} globalLabel="Platform" /> },
    { id: 'state', header: 'State', cell: (e) => <DeliveryBadge e={e} /> },
    {
      id: 'at',
      header: 'When',
      align: 'right',
      cell: (e) => (
        <span className="whitespace-nowrap text-xs text-fg-muted" title={e.occurred_at}>
          <DateTime value={e.consumed_at ?? e.created_at} format="relative" />
        </span>
      ),
    },
  ]
  return (
    <>
      <DataTable
        columns={columns}
        rows={rows}
        getRowId={(e) => `${e.id}:${e.consumer ?? ''}`}
        loading={loading}
        density="compact"
        hasMore={hasMore}
        onLoadMore={onLoadMore}
        loadingMore={loadingMore}
        onRowClick={setOpen}
        selectedId={open ? `${open.id}:${open.consumer ?? ''}` : undefined}
        empty={empty ?? 'No events in this window.'}
        caption="Recent events"
      />
      <Drawer open={open !== null} onClose={() => setOpen(null)} title={open?.type ?? ''} description="Event envelope and payload" width={560}>
        {open ? (
          <div className="flex flex-col gap-5">
            <KeyValue
              items={[
                { label: 'Event id', value: open.id, mono: true, copy: open.id },
                { label: 'Source', value: <ModuleName id={open.source} /> },
                { label: 'Tenant', value: <TenantRef id={open.tenant_id} byId={byId} globalLabel="Platform" /> },
                { label: 'Subject', value: open.subject || null, mono: true, copy: open.subject || undefined },
                { label: 'Version', value: `v${open.version}` },
                { label: 'Occurred', value: <DateTime value={open.occurred_at} format="datetime" /> },
                { label: 'Written to outbox', value: <DateTime value={open.created_at} format="datetime" /> },
                { label: 'Published', value: open.published_at ? <DateTime value={open.published_at} format="datetime" /> : 'Not yet' },
                { label: 'Attempts', value: String(open.attempts) },
                ...(open.consumer ? [{ label: 'Consumer', value: open.consumer, mono: true }, { label: 'Consumed', value: open.consumed_at ? <DateTime value={open.consumed_at} format="datetime" /> : null }] : []),
                { label: 'Correlation', value: open.correlation_id || null, mono: true },
                { label: 'Caused by', value: open.causation_id || null, mono: true },
              ]}
            />
            {open.last_error ? <p className="rounded-md bg-down/8 px-3 py-2 font-mono text-xs text-down">{open.last_error}</p> : null}
            <div>
              <p className="mb-1.5 text-xs font-medium text-fg-subtle">Payload</p>
              <JsonViewer value={open.data} expandDepth={2} maxHeight={420} />
            </div>
          </div>
        ) : null}
      </Drawer>
    </>
  )
}
