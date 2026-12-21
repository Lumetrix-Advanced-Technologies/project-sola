import { useState } from 'react'
import { useNavigate } from 'react-router'
import { useInfiniteQuery, type InfiniteData } from '@tanstack/react-query'
import { CalendarClock, Megaphone, Plus, Sparkles } from 'lucide-react'
import type { Page, ProblemError } from '@owletly/sdk'
import { closer, closerKeys, type Broadcast, type BroadcastStatus } from '@owletly/sdk/modules/closer'
import { useOwletlyClient } from '@owletly/sdk/react'
import { Badge, Button, DataTable, DateTime, EmptyState, PageContainer, PageHeader, Tabs, TabList, Tooltip, type Column } from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import { ChannelGlyph } from '../components/ChannelGlyph'
import { CloserNav } from '../components/CloserNav'
import { ProblemNotice } from '../components/ProblemNotice'
import { BROADCAST_STATUS, CHANNEL_LABEL } from '../lib/labels'
import { PERM, usePermissions } from '../lib/permissions'
import { BroadcastForm } from '../broadcasts/BroadcastForm'
import { DeliveryBar, countsOf } from '../broadcasts/DeliveryBar'
import { audienceSummary } from '../broadcasts/audience'

const FILTERS: { value: string; label: string }[] = [
  { value: '', label: 'All' },
  { value: 'draft', label: 'Drafts' },
  { value: 'scheduled', label: 'Scheduled' },
  { value: 'sending', label: 'Sending' },
  { value: 'sent', label: 'Sent' },
  { value: 'cancelled', label: 'Cancelled' },
  { value: 'failed', label: 'Failed' },
]

export function Component() {
  const client = useOwletlyClient()
  const navigate = useNavigate()
  const perms = usePermissions()
  const [status, setStatus] = useState('')
  const [creating, setCreating] = useState(false)
  const params = status ? { status: status as BroadcastStatus } : {}
  const list = useInfiniteQuery<Page<Broadcast>, ProblemError, InfiniteData<Page<Broadcast>>, ReturnType<typeof closerKeys.broadcasts>, string | null>({
    queryKey: closerKeys.broadcasts(params),
    queryFn: ({ pageParam, signal }) => closer.listBroadcasts(client, { ...params, limit: 30, cursor: pageParam }, { signal }),
    initialPageParam: null,
    getNextPageParam: (p) => p.next_cursor,
    refetchInterval: (q) => (q.state.data?.pages.some((p) => p.data.some((b) => b.status === 'sending')) ? 4000 : false),
  })
  const rows = list.data?.pages.flatMap((p) => p.data)
  const canManage = perms.can(PERM.broadcastManage)

  const columns: Column<Broadcast>[] = [
    {
      id: 'name',
      header: 'Broadcast',
      accessor: (b) => b.name,
      sortable: true,
      cell: (b) => (
        <div className="flex min-w-0 flex-col gap-0.5">
          <span className="truncate font-medium text-fg">{b.name}</span>
          <span className="flex items-center gap-1.5 text-xs text-fg-subtle">
            {b.source === 'season_start' ? (
              <Tooltip content="Drafted automatically when a season starts in Stock">
                <span tabIndex={0} className="inline-flex items-center gap-1 rounded-sm">
                  <Sparkles className="size-3" aria-hidden="true" />
                  Season start
                </span>
              </Tooltip>
            ) : null}
            <span className="truncate">{audienceSummary(b)}</span>
          </span>
        </div>
      ),
    },
    {
      id: 'channel',
      header: 'Channel',
      hideOnMobile: true,
      accessor: (b) => b.channel,
      cell: (b) =>
        b.channel === 'any' ? (
          <span className="text-fg-muted">Where they last wrote</span>
        ) : (
          <span className="inline-flex items-center gap-1.5 text-fg-muted">
            <ChannelGlyph channel={b.channel} />
            {CHANNEL_LABEL[b.channel]}
          </span>
        ),
    },
    {
      id: 'status',
      header: 'Status',
      accessor: (b) => b.status,
      sortable: true,
      cell: (b) => {
        const s = BROADCAST_STATUS[b.status] ?? { label: b.status, tone: 'neutral' as const }
        return (
          <span className="flex flex-col items-start gap-0.5">
            <Badge tone={s.tone}>{s.label}</Badge>
            {b.status === 'scheduled' && b.scheduled_at ? (
              <span className="inline-flex items-center gap-1 text-xs text-fg-subtle">
                <CalendarClock className="size-3" aria-hidden="true" />
                <DateTime value={b.scheduled_at} />
              </span>
            ) : null}
          </span>
        )
      },
    },
    {
      id: 'delivery',
      header: 'Delivery',
      width: 200,
      hideOnMobile: true,
      cell: (b) => {
        const c = countsOf(b.stats)
        if (b.status === 'draft' || c.recipients === 0) return <span className="text-fg-faint">Not sent</span>
        return (
          <div className="flex flex-col gap-1">
            <span className="text-xs text-fg-muted">
              <span className="font-medium tabular-nums text-fg">{c.sent.toLocaleString('en-IN')}</span> of {c.recipients.toLocaleString('en-IN')} sent
            </span>
            <DeliveryBar counts={c} size="sm" />
          </div>
        )
      },
    },
    {
      id: 'updated',
      header: 'Last change',
      align: 'right',
      sortable: true,
      hideOnMobile: true,
      accessor: (b) => new Date(b.finished_at ?? b.started_at ?? b.updated_at),
      cell: (b) => <DateTime value={b.finished_at ?? b.started_at ?? b.updated_at} format="relative" className="text-fg-muted" />,
    },
  ]

  return (
    <div style={productStyle('keeper')}>
      <CloserNav className="px-4 lg:px-6" />
      <PageContainer>
        <PageHeader
          title="Broadcasts"
          description="Bring past buyers and recent chats back with one message. Offers only reach people who opted in, and Meta's 24-hour rule decides who can get a promotion."
          actions={
            canManage ? (
              <Button variant="primary" icon={<Plus />} onClick={() => setCreating(true)}>
                New broadcast
              </Button>
            ) : (
              <Tooltip content="Your role can see broadcasts but not create them.">
                <span>
                  <Button variant="primary" icon={<Plus />} disabled>
                    New broadcast
                  </Button>
                </span>
              </Tooltip>
            )
          }
        >
          <Tabs value={status} onValueChange={setStatus}>
            <TabList aria-label="Filter by status" items={FILTERS} />
          </Tabs>
        </PageHeader>

        {list.isError ? (
          <ProblemNotice error={list.error} title="Broadcasts did not load" onRetry={() => void list.refetch()} />
        ) : (
          <DataTable
            columns={columns}
            rows={rows}
            loading={list.isPending}
            getRowId={(b) => b.id}
            onRowClick={(b) => navigate(`/closer/broadcasts/${b.id}`)}
            hasMore={list.hasNextPage}
            onLoadMore={() => void list.fetchNextPage()}
            loadingMore={list.isFetchingNextPage}
            caption="Broadcasts"
            empty={
              <EmptyState
                size="sm"
                icon={<Megaphone />}
                title={status ? 'No broadcast with this status' : 'No broadcasts yet'}
                description={status ? 'Pick another filter above.' : 'Season starts in Stock draft one for you automatically, or write your own now.'}
                action={
                  canManage && !status ? (
                    <Button icon={<Plus />} onClick={() => setCreating(true)}>
                      New broadcast
                    </Button>
                  ) : undefined
                }
              />
            }
          />
        )}
      </PageContainer>
      <BroadcastForm open={creating} onClose={() => setCreating(false)} onSaved={(b) => navigate(`/closer/broadcasts/${b.id}`)} />
    </div>
  )
}
