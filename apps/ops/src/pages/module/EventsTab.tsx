import { useDeferredValue, useState } from 'react'
import { Search } from 'lucide-react'
import { ops, opsKeys } from '@owletly/sdk/modules/ops'
import { Input, TabList, Tabs } from '@owletly/ui'
import { EventsTable } from '../../components/EventsTable'
import { ProblemNotice } from '../../components/QueryState'
import { ScopePicker } from '../../components/ScopePicker'
import { useAccessReason } from '../../lib/access'
import { usePaged } from '../../lib/paged'
import type { ModuleTabProps } from './ModuleDetailPage'

export function EventsTab({ module: m, tenantId, setTenantId }: ModuleTabProps) {
  const id = m.manifest.id
  const [kind, setKind] = useState<'published' | 'consumed'>('published')
  const [type, setType] = useState('')
  const typePrefix = useDeferredValue(type.trim())
  const { reason } = useAccessReason()
  const params = { kind, type: typePrefix || undefined, tenant_id: tenantId ?? undefined, limit: 50 }
  const q = usePaged(opsKeys.moduleEvents(id, { ...params, reason }), (c, cursor, signal) =>
    ops.moduleEvents(c, id, { ...params, cursor, reason: tenantId ? reason || undefined : undefined }, { signal }),
  )

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <Tabs value={kind} onValueChange={(v) => setKind(v as 'published' | 'consumed')}>
          <TabList
            aria-label="Event direction"
            className="border-b-0"
            items={[
              { value: 'published', label: 'Published' },
              { value: 'consumed', label: 'Consumed' },
            ]}
          />
        </Tabs>
        <div className="flex flex-wrap items-center gap-3">
          <ScopePicker value={tenantId} onChange={setTenantId} label="Tenant" />
          <Input
            aria-label="Filter by event type prefix"
            size="sm"
            placeholder={`${id}.order`}
            value={type}
            onChange={(e) => setType(e.target.value)}
            leading={<Search className="size-4" />}
            className="w-full sm:w-56"
          />
        </div>
      </div>
      <p className="text-xs text-fg-subtle">
        Last 24 hours, newest first.{' '}
        {kind === 'published'
          ? `Events ${m.manifest.name} wrote to the outbox (it declares ${m.manifest.publishes.length} event types).`
          : `Events ${m.manifest.name}'s consumers handled, with dead letters (it subscribes to ${m.manifest.consumes.length} event types).`}
        {tenantId ? ' Filtering by tenant is recorded in its audit log.' : ''}
      </p>
      {q.isError ? <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} /> : null}
      <div className="overflow-hidden rounded-lg border border-line bg-surface">
        <EventsTable
          rows={q.isError ? [] : q.rows}
          loading={q.isPending}
          hasMore={q.hasNextPage}
          onLoadMore={() => void q.fetchNextPage()}
          loadingMore={q.isFetchingNextPage}
          hideSource={kind === 'published'}
          empty={typePrefix ? `No ${kind} events starting with “${typePrefix}” in the last 24 hours.` : `No ${kind} events in the last 24 hours.`}
        />
      </div>
    </div>
  )
}
