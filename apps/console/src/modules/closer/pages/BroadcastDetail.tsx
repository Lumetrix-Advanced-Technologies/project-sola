import { useState } from 'react'
import { Link, useNavigate, useParams } from 'react-router'
import { useInfiniteQuery, useQueryClient, type InfiniteData } from '@tanstack/react-query'
import { ArrowLeft, CalendarClock, Ban, FileText, Pencil, Send, Trash2 } from 'lucide-react'
import type { Page, ProblemError } from '@owletly/sdk'
import { closer, closerKeys, type Recipient, type RecipientStatus } from '@owletly/sdk/modules/closer'
import { useOwletlyClient, useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import {
  Badge,
  Button,
  Card,
  CardBody,
  CardHeader,
  ConfirmDialog,
  DataTable,
  DateTime,
  EmptyState,
  KeyValue,
  PageContainer,
  PageHeader,
  Skeleton,
  Tabs,
  TabList,
  Tooltip,
  buttonClass,
  formatDateTime,
  useToast,
  type Column,
} from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import { ChannelName } from '../components/ChannelGlyph'
import { CloserNav } from '../components/CloserNav'
import { ContactName } from '../components/ContactName'
import { ProblemNotice, problemMessage } from '../components/ProblemNotice'
import { BROADCAST_STATUS, RECIPIENT_STATUS, skipReasonLabel } from '../lib/labels'
import { PERM, usePermissions, useTeam } from '../lib/permissions'
import { langOf } from '../lib/text'
import { useNow } from '../lib/time'
import { BroadcastForm } from '../broadcasts/BroadcastForm'
import { audienceSummary } from '../broadcasts/audience'
import { DeliveryBar, countsOf } from '../broadcasts/DeliveryBar'

const RECIPIENT_FILTERS = [
  { value: '', label: 'Everyone' },
  { value: 'sent', label: 'Sent' },
  { value: 'skipped', label: 'Skipped' },
  { value: 'failed', label: 'Failed' },
  { value: 'pending', label: 'Waiting' },
]

function Recipients({ id, live }: { id: string; live: boolean }) {
  const client = useOwletlyClient()
  const [status, setStatus] = useState('')
  const params = status ? { status: status as RecipientStatus } : {}
  const q = useInfiniteQuery<Page<Recipient>, ProblemError, InfiniteData<Page<Recipient>>, readonly unknown[], string | null>({
    queryKey: [...closerKeys.recipients(id), params],
    queryFn: ({ pageParam, signal }) => closer.listRecipients(client, id, { ...params, limit: 50, cursor: pageParam }, { signal }),
    initialPageParam: null,
    getNextPageParam: (p) => p.next_cursor,
    refetchInterval: live ? 4000 : false,
  })
  const columns: Column<Recipient>[] = [
    { id: 'contact', header: 'Contact', cell: (r) => <ContactName id={r.contact_id} withPhone /> },
    {
      id: 'status',
      header: 'Status',
      accessor: (r) => r.status,
      sortable: true,
      cell: (r) => {
        const s = RECIPIENT_STATUS[r.status] ?? { label: r.status, tone: 'neutral' as const }
        return <Badge tone={s.tone}>{s.label}</Badge>
      },
    },
    {
      id: 'reason',
      header: 'Why',
      hideOnMobile: true,
      cell: (r) => (r.status === 'skipped' ? skipReasonLabel(r.skip_reason) : r.status === 'failed' ? <span className="text-down">{r.error || 'The channel refused it'}</span> : <span className="text-fg-faint">—</span>),
    },
    {
      id: 'sent',
      header: 'Sent',
      align: 'right',
      hideOnMobile: true,
      accessor: (r) => (r.sent_at ? new Date(r.sent_at) : null),
      sortable: true,
      cell: (r) => <DateTime value={r.sent_at} />,
    },
    {
      id: 'chat',
      header: '',
      align: 'right',
      cell: (r) =>
        r.conversation_id ? (
          <Link to={`/closer/c/${r.conversation_id}`} className="text-xs text-fg-muted underline decoration-line-strong underline-offset-4 hover:text-fg" onClick={(e) => e.stopPropagation()}>
            Open chat
          </Link>
        ) : null,
    },
  ]
  return (
    <section aria-labelledby="recipients-h" className="flex flex-col gap-3">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <h2 id="recipients-h" className="font-display text-lg font-medium text-fg">
          Recipients
        </h2>
      </div>
      <Tabs value={status} onValueChange={setStatus}>
        <TabList aria-label="Filter recipients" items={RECIPIENT_FILTERS} />
      </Tabs>
      {q.isError ? (
        <ProblemNotice error={q.error} title="Recipients did not load" onRetry={() => void q.refetch()} />
      ) : (
        <DataTable
          columns={columns}
          rows={q.data?.pages.flatMap((p) => p.data)}
          loading={q.isPending}
          getRowId={(r) => r.id}
          density="compact"
          hasMore={q.hasNextPage}
          onLoadMore={() => void q.fetchNextPage()}
          loadingMore={q.isFetchingNextPage}
          caption="Recipients"
          empty={<p className="text-center text-sm text-fg-subtle">{status ? 'Nobody with this status.' : 'Recipients are listed once the broadcast starts sending.'}</p>}
        />
      )}
    </section>
  )
}

/** "system:closer" → owletly; "user:<id>" (optionally "(<name>)") → you, the teammate's name, or "a teammate". */
function creatorName(createdBy: string, myId: string | null, team: { id: string; name: string }[] | undefined): string {
  if (createdBy.startsWith('system:')) return 'Owletly'
  const m = /^user:(\S+)(?:\s*\((.*)\))?/.exec(createdBy)
  if (!m) return 'a teammate'
  if (m[1] === myId) return 'you'
  return m[2] || team?.find((u) => u.id === m[1])?.name || 'a teammate'
}

export function Component() {
  const { broadcastId = '' } = useParams()
  const navigate = useNavigate()
  const qc = useQueryClient()
  const { toast } = useToast()
  const perms = usePermissions()
  const team = useTeam()
  const now = useNow()
  const [editing, setEditing] = useState(false)
  const [confirm, setConfirm] = useState<'send' | 'schedule' | 'cancel' | 'delete' | null>(null)
  const q = useOwletlyQuery(closerKeys.broadcast(broadcastId), (c, { signal }) => closer.getBroadcast(c, broadcastId, { signal }), {
    refetchInterval: (query) => (query.state.data?.status === 'sending' ? 2000 : false),
  })
  const b = q.data
  const preview = useOwletlyQuery(['closer', 'audience-preview', b?.audience ?? null], (c, { signal }) => closer.previewAudience(c, b!.audience, { signal }), {
    // The preview endpoint needs closer.broadcast.manage: read-only roles see the size once it sends.
    enabled: Boolean(b && (b.status === 'draft' || b.status === 'scheduled') && perms.can(PERM.broadcastManage)),
    staleTime: 30_000,
    retry: false,
  })
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: closerKeys.broadcast(broadcastId) })
    void qc.invalidateQueries({ queryKey: ['closer', 'broadcasts'] })
    void qc.invalidateQueries({ queryKey: closerKeys.recipients(broadcastId) })
  }
  const send = useOwletlyMutation((c, at: string | undefined) => closer.sendBroadcast(c, broadcastId, at), {
    onSuccess: (x) => {
      qc.setQueryData(closerKeys.broadcast(x.id), x)
      refresh()
      toast({ tone: 'ok', title: x.status === 'scheduled' ? 'Broadcast scheduled' : 'Broadcast is sending' })
    },
  })
  const cancel = useOwletlyMutation((c) => closer.cancelBroadcast(c, broadcastId), {
    onSuccess: (x) => {
      qc.setQueryData(closerKeys.broadcast(x.id), x)
      refresh()
      toast({ tone: 'ok', title: 'Broadcast cancelled', description: 'Nobody else will receive it.' })
    },
  })
  const remove = useOwletlyMutation((c) => closer.deleteBroadcast(c, broadcastId), {
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['closer', 'broadcasts'] })
      toast({ tone: 'ok', title: 'Draft deleted' })
      navigate('/closer/broadcasts', { replace: true })
    },
  })

  const style = productStyle('keeper')
  const back = (
    <Link to="/closer/broadcasts" className="inline-flex items-center gap-1 hover:text-fg">
      <ArrowLeft className="size-3.5" aria-hidden="true" />
      Broadcasts
    </Link>
  )

  if (q.isPending) {
    return (
      <div style={style}>
        <CloserNav className="px-4 lg:px-6" />
        <PageContainer>
          <div className="flex flex-col gap-4" aria-busy="true">
            <Skeleton className="h-4 w-24" />
            <Skeleton className="h-8 w-80" />
            <Skeleton className="h-40" />
          </div>
        </PageContainer>
      </div>
    )
  }
  if (q.isError || !b) {
    return (
      <div style={style}>
        <CloserNav className="px-4 lg:px-6" />
        <PageContainer>
          <PageHeader crumbs={back} title="Broadcast" />
          {q.error?.status === 404 ? (
            <EmptyState title="This broadcast is gone" description="It may have been deleted." action={<Link to="/closer/broadcasts" className={buttonClass({})}>All broadcasts</Link>} />
          ) : (
            <ProblemNotice error={q.error} title="The broadcast did not load" onRetry={() => void q.refetch()} />
          )}
        </PageContainer>
      </div>
    )
  }

  const can = perms.can(PERM.broadcastManage)
  const st = BROADCAST_STATUS[b.status] ?? { label: b.status, tone: 'neutral' as const }
  const counts = countsOf(b.stats)
  const editable = b.status === 'draft' || b.status === 'scheduled'
  const scheduledFuture = b.scheduled_at && new Date(b.scheduled_at).getTime() > now
  const deletable = (b.status === 'draft' || b.status === 'cancelled') && counts.sent === 0
  const skipReasons = (b.stats?.skip_reasons ?? {}) as Record<string, number>
  const audienceCount = preview.data?.count
  const actionError = send.error ?? cancel.error ?? remove.error

  return (
    <div style={style}>
      <CloserNav className="px-4 lg:px-6" />
      <PageContainer>
        <PageHeader
          crumbs={back}
          title={b.name}
          meta={
            <>
              <Badge tone={st.tone}>{st.label}</Badge>
              {b.source === 'season_start' ? <Badge>Drafted at a season start</Badge> : null}
              <span className="text-sm text-fg-subtle">
                Created <DateTime value={b.created_at} format="relative" /> by {creatorName(b.created_by, perms.userId, team.data)}
              </span>
            </>
          }
          actions={
            can ? (
              <>
                {editable ? (
                  <Button icon={<Pencil />} onClick={() => setEditing(true)}>
                    Edit
                  </Button>
                ) : null}
                {deletable ? (
                  <Button variant="ghost" icon={<Trash2 />} onClick={() => setConfirm('delete')}>
                    Delete
                  </Button>
                ) : null}
                {b.status === 'scheduled' || b.status === 'sending' ? (
                  <Button variant="danger" icon={<Ban />} onClick={() => setConfirm('cancel')}>
                    {b.status === 'sending' ? 'Stop sending' : 'Cancel schedule'}
                  </Button>
                ) : null}
                {b.status === 'draft' && scheduledFuture ? (
                  <Button variant="secondary" icon={<CalendarClock />} onClick={() => setConfirm('schedule')}>
                    Schedule
                  </Button>
                ) : null}
                {editable ? (
                  <Button variant="accent" icon={<Send />} onClick={() => setConfirm('send')}>
                    Send now
                  </Button>
                ) : null}
              </>
            ) : (
              <Tooltip content="Your role can see broadcasts but not send them.">
                <span>
                  <Button variant="accent" icon={<Send />} disabled>
                    Send now
                  </Button>
                </span>
              </Tooltip>
            )
          }
        />

        {actionError ? <ProblemNotice error={actionError} className="mb-5" /> : null}

        <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_340px]">
          <div className="flex min-w-0 flex-col gap-8">
            <Card>
              <CardHeader title="Delivery" description={b.status === 'draft' ? 'Nothing sent yet.' : b.status === 'sending' ? 'Sending in batches; this updates by itself.' : undefined} />
              <CardBody className="flex flex-col gap-5">
                <div className="grid grid-cols-2 gap-px overflow-hidden rounded-md border border-line bg-line sm:grid-cols-4">
                  {[
                    ['Recipients', counts.recipients || audienceCount || 0],
                    ['Sent', counts.sent],
                    ['Skipped', counts.skipped],
                    ['Failed', counts.failed],
                  ].map(([label, v]) => (
                    <div key={label} className="bg-surface px-4 py-3">
                      <p className="text-xs text-fg-subtle">{label}</p>
                      <p className="mt-0.5 text-2xl font-semibold tabular-nums text-fg">{Number(v).toLocaleString('en-IN')}</p>
                    </div>
                  ))}
                </div>
                <DeliveryBar counts={counts} />
                {Object.keys(skipReasons).length ? (
                  <div>
                    <h3 className="mb-1.5 text-sm font-medium text-fg">Why people were skipped</h3>
                    <ul className="flex flex-col divide-y divide-line rounded-md border border-line">
                      {Object.entries(skipReasons)
                        .sort((x, y) => y[1] - x[1])
                        .map(([code, n]) => (
                          <li key={code} className="flex items-center justify-between gap-3 px-3 py-2 text-sm">
                            <span className="text-fg">{skipReasonLabel(code)}</span>
                            <span className="tabular-nums text-fg-muted">{n}</span>
                          </li>
                        ))}
                    </ul>
                  </div>
                ) : null}
              </CardBody>
            </Card>
            <Recipients id={b.id} live={b.status === 'sending'} />
          </div>

          <div className="flex min-w-0 flex-col gap-6">
            <Card>
              <CardHeader title="Message" />
              <CardBody className="flex flex-col gap-4">
                {b.body ? (
                  <p lang={langOf(b.body)} className="whitespace-pre-wrap rounded-2xl rounded-bl-md border border-line bg-surface-2/60 px-3.5 py-2.5 text-sm text-fg">
                    {b.body}
                  </p>
                ) : (
                  <p className="text-sm text-fg-subtle">No message text: only the template is sent.</p>
                )}
                {b.template_name ? (
                  <p className="flex items-start gap-2 text-sm text-fg-muted">
                    <FileText className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
                    <span>
                      WhatsApp template <span className="font-mono text-xs text-fg">{b.template_name}</span> ({b.template_language || 'en'})
                      {b.template_params.length ? `, with ${b.template_params.join(', ')}` : ''}
                    </span>
                  </p>
                ) : null}
              </CardBody>
            </Card>
            <Card>
              <CardHeader title="Audience and timing" />
              <CardBody>
                <KeyValue
                  items={[
                    { label: 'Who', value: audienceSummary(b) },
                    {
                      label: 'Size now',
                      value: preview.isError
                        ? problemMessage(preview.error)
                        : audienceCount !== undefined
                          ? `${audienceCount.toLocaleString('en-IN')} ${audienceCount === 1 ? 'person' : 'people'}${preview.data?.capped ? ' (capped)' : ''}`
                          : editable
                            ? perms.can(PERM.broadcastManage)
                              ? '…'
                              : 'Counted when it sends'
                            : `${counts.recipients.toLocaleString('en-IN')} at send time`,
                    },
                    { label: 'Channel', value: b.channel === 'any' ? 'Where each person last wrote' : <ChannelName channel={b.channel} /> },
                    {
                      label: 'Planned for',
                      value: b.scheduled_at ? <DateTime value={b.scheduled_at} /> : b.status === 'draft' ? 'When you press Send' : b.started_at ? 'Sent right away' : '—',
                    },
                    { label: 'Started', value: b.started_at ? <DateTime value={b.started_at} /> : null },
                    { label: 'Finished', value: b.finished_at ? <DateTime value={b.finished_at} /> : null },
                  ]}
                />
              </CardBody>
            </Card>
            <p className="text-xs text-fg-subtle">
              Offers go only to contacts who opted in. On Messenger and Instagram they reach people who wrote in the last 24 hours; WhatsApp needs an approved template beyond that.
            </p>
          </div>
        </div>
      </PageContainer>

      <BroadcastForm open={editing} onClose={() => setEditing(false)} broadcast={b} />
      <ConfirmDialog
        open={confirm === 'send'}
        onClose={() => setConfirm(null)}
        title="Send this broadcast now?"
        description={`It goes to ${audienceCount !== undefined ? `about ${audienceCount.toLocaleString('en-IN')} ${audienceCount === 1 ? 'person' : 'people'}` : 'the audience'} in batches. People outside the messaging window or without opt-in are skipped. You can stop it while it is sending.`}
        confirmLabel="Send now"
        onConfirm={() => send.mutateAsync(undefined).then(() => undefined)}
      />
      <ConfirmDialog
        open={confirm === 'schedule'}
        onClose={() => setConfirm(null)}
        title="Schedule this broadcast?"
        description={b.scheduled_at ? `It starts sending ${formatDateTime(b.scheduled_at, 'datetime')} (Dhaka). You can cancel before then.` : undefined}
        confirmLabel="Schedule"
        onConfirm={() => send.mutateAsync(b.scheduled_at ?? undefined).then(() => undefined)}
      />
      <ConfirmDialog
        open={confirm === 'cancel'}
        onClose={() => setConfirm(null)}
        tone="danger"
        title={b.status === 'sending' ? 'Stop sending?' : 'Cancel this schedule?'}
        description={b.status === 'sending' ? `${counts.sent} already received it. Nobody else will.` : 'It will not be sent. You can still read its details.'}
        confirmLabel={b.status === 'sending' ? 'Stop sending' : 'Cancel schedule'}
        cancelLabel="Keep it"
        onConfirm={() => cancel.mutateAsync(undefined).then(() => undefined)}
      />
      <ConfirmDialog
        open={confirm === 'delete'}
        onClose={() => setConfirm(null)}
        tone="danger"
        title="Delete this draft?"
        description="It has not reached anyone. This cannot be undone."
        confirmLabel="Delete draft"
        cancelLabel="Keep it"
        onConfirm={() => remove.mutateAsync(undefined).then(() => undefined)}
      />
    </div>
  )
}
