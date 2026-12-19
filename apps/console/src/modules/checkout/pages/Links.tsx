import { useMemo, useState } from 'react'
import { useNavigate, useParams, useSearchParams } from 'react-router'
import { useInfiniteQuery, type InfiniteData } from '@tanstack/react-query'
import { Link2, Plus } from 'lucide-react'
import type { Page, ProblemError } from '@owletly/sdk'
import { checkout, checkoutKeys, type CheckoutLink, type LinkChannel, type LinkPurpose, type LinkState, type ListLinksParams } from '@owletly/sdk/modules/checkout'
import { useOwletlyClient, useOwletlyQuery } from '@owletly/sdk/react'
import {
  Badge,
  Button,
  Card,
  CardBody,
  CardHeader,
  CopyButton,
  DataTable,
  DateTime,
  EmptyState,
  Money,
  PageContainer,
  PageHeader,
  Select,
  Skeleton,
  StatTile,
  Tooltip,
  type Column,
} from '@owletly/ui'
import { productStyle } from '../../../shell/productStyle'
import { validZone, zonePlace } from '../../../lib/zone'
import { ContactName } from '../../closer/components/ContactName'
import { ProblemNotice } from '../../closer/components/ProblemNotice'
import { useMedia } from '../../closer/lib/media'
import { PERM, usePermissions } from '../../closer/lib/permissions'
import { ChannelTable, DailyChart, FunnelBars, shortDay } from '../components/Charts'
import { CreateLinkDialog } from '../components/CreateLinkDialog'
import { LinkDrawer } from '../components/LinkDrawer'
import { PoweredBySetting } from '../components/PoweredBySetting'
import { ShippingSetting } from '../components/ShippingSetting'
import { ShopSetupNotice } from '../components/ShopSetupNotice'
import { LINK_CHANNEL_LABEL, PURPOSE_LABEL, STATE, channelLabel, creatorLabel, pct, purposeLabel, rejectLabel } from '../lib/labels'

const PERIODS = [
  { value: '7', label: 'Last 7 days' },
  { value: '30', label: 'Last 30 days' },
  { value: '90', label: 'Last 90 days' },
]

function minutesLabel(m: number | null): string {
  if (m === null || !Number.isFinite(m)) return '—'
  if (m < 60) return `${Math.round(m)} min`
  if (m < 48 * 60) return `${(m / 60).toFixed(m < 600 ? 1 : 0).replace(/\.0$/, '')} h`
  return `${Math.round(m / 1440)} days`
}

function Overview({ days }: { days: number }) {
  const stats = useOwletlyQuery(checkoutKeys.stats(days), (c, { signal }) => checkout.stats(c, days, { signal }), { refetchInterval: 60_000 })
  // Two tiles a row on phones leave no room for a sparkline beside the figure; the day-by-day chart carries the trend there.
  const roomy = useMedia('(min-width: 640px)')
  if (stats.isError) return <ProblemNotice error={stats.error} title="Conversion numbers did not load" onRetry={() => void stats.refetch()} className="mb-8" />
  const s = stats.data
  const loading = stats.isPending
  const daily = s?.daily ?? []
  const issuedTrend = roomy ? daily.map((d) => d.issued) : undefined
  const submittedTrend = roomy ? daily.map((d) => d.submitted) : undefined
  const labels = daily.map((d) => shortDay(d.key))
  const rejected = s ? Object.entries(s.submissions.reject_codes).sort((a, b) => b[1] - a[1]) : []
  return (
    <div className="mb-10 flex flex-col gap-6">
      <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
        <StatTile label="Order links sent" value={s ? s.funnel.issued.toLocaleString('en-IN') : ''} loading={loading} trend={issuedTrend} trendLabels={labels} hint={`${days} days`} />
        <StatTile label="Opened" value={s ? pct(s.rates.open_rate) : ''} loading={loading} hint={s ? `${s.funnel.opened} links` : undefined} />
        <StatTile label="Became orders" value={s ? pct(s.rates.conversion_rate) : ''} loading={loading} trend={submittedTrend} trendLabels={labels} hint={s ? `${s.funnel.submitted} orders` : undefined} />
        <StatTile
          label="Time to order"
          value={s ? minutesLabel(s.median_minutes_to_submit) : ''}
          loading={loading}
          hint="median"
        />
      </div>
      <div className="grid gap-6 xl:grid-cols-[minmax(0,5fr)_minmax(0,7fr)]">
        <Card>
          <CardHeader title="From link to order" description="Cart links sent from chats and by your team in this period." />
          <CardBody className="flex flex-col gap-5">
            {loading || !s ? (
              <div className="flex flex-col gap-3">
                <Skeleton className="h-5" />
                <Skeleton className="h-5 w-3/4" />
                <Skeleton className="h-5 w-1/2" />
              </div>
            ) : s.funnel.issued === 0 ? (
              <p className="text-sm text-fg-subtle">No order links were sent in this period.</p>
            ) : (
              <FunnelBars stats={s} />
            )}
            {s ? (
              <dl className="grid grid-cols-2 gap-px overflow-hidden rounded-md border border-line bg-line text-sm sm:grid-cols-4">
                <div className="bg-surface px-3 py-2">
                  <dt className="text-xs text-fg-subtle">Live right now</dt>
                  <dd className="tabular-nums text-fg">{s.active_links}</dd>
                </div>
                <div className="bg-surface px-3 py-2">
                  <dt className="text-xs text-fg-subtle">Expired unused</dt>
                  <dd className="tabular-nums text-fg">{s.funnel.expired}</dd>
                </div>
                <div className="bg-surface px-3 py-2">
                  <dt className="text-xs text-fg-subtle">Revoked</dt>
                  <dd className="tabular-nums text-fg">{s.funnel.revoked}</dd>
                </div>
                <div className="bg-surface px-3 py-2">
                  <dt className="text-xs text-fg-subtle">Refused at submit</dt>
                  <dd className="tabular-nums text-fg">
                    {s.submissions.rejected}
                    <span className="text-fg-subtle"> of {s.submissions.accepted + s.submissions.rejected}</span>
                  </dd>
                </div>
              </dl>
            ) : null}
            {rejected.length ? (
              <div>
                <h3 className="mb-1 text-xs font-medium text-fg-subtle">Why submissions were refused</h3>
                <ul className="flex flex-wrap gap-1.5">
                  {rejected.map(([code, n]) => (
                    <li key={code}>
                      <Badge tone="degraded">
                        {rejectLabel(code)} <span className="tabular-nums">{n}</span>
                      </Badge>
                    </li>
                  ))}
                </ul>
              </div>
            ) : null}
          </CardBody>
        </Card>
        <Card>
          <CardHeader title="Day by day" description={`${s ? `${zonePlace(validZone(s.timezone))} days. ` : ''}Hover or focus a day for its numbers.`} />
          <CardBody>{loading || !s ? <Skeleton className="h-48" /> : <DailyChart rows={daily} />}</CardBody>
        </Card>
      </div>
      <Card>
        <CardHeader title="By channel" description={s ? `Open rate ${pct(s.rates.open_rate)}, order rate once opened ${pct(s.rates.submit_rate)}.` : undefined} />
        <CardBody>{loading || !s ? <Skeleton className="h-24" /> : <ChannelTable rows={s.by_channel} label={channelLabel} />}</CardBody>
      </Card>
    </div>
  )
}

function linkWhat(l: CheckoutLink) {
  if (l.purpose === 'advance_fee' && l.amount_minor) return <Money fraction="auto" minor={l.amount_minor} currency={l.currency ?? 'BDT'} />
  if (l.cart.length) {
    const qty = l.cart.reduce((n, x) => n + (Number(x.qty) || 0), 0)
    return `${qty} item${qty === 1 ? '' : 's'}`
  }
  return l.order_id ? 'An existing order' : '—'
}

export function Component() {
  const client = useOwletlyClient()
  const navigate = useNavigate()
  const { linkId } = useParams()
  const [sp, setSp] = useSearchParams()
  const perms = usePermissions()
  const [creating, setCreating] = useState(false)
  const days = Number(sp.get('days') ?? '30') || 30
  const filters: ListLinksParams = useMemo(
    () => ({
      state: (sp.get('state') || undefined) as LinkState | undefined,
      purpose: (sp.get('purpose') || undefined) as LinkPurpose | undefined,
      channel: (sp.get('channel') || undefined) as LinkChannel | undefined,
    }),
    [sp],
  )
  const setParam = (k: string, v: string) =>
    setSp(
      (prev) => {
        const p = new URLSearchParams(prev)
        if (v) p.set(k, v)
        else p.delete(k)
        return p
      },
      { replace: true },
    )
  const meta = useOwletlyQuery(checkoutKeys.meta(), (c, { signal }) => checkout.meta(c, { signal }), { staleTime: 5 * 60_000 })
  const list = useInfiniteQuery<Page<CheckoutLink>, ProblemError, InfiniteData<Page<CheckoutLink>>, ReturnType<typeof checkoutKeys.links>, string | null>({
    queryKey: checkoutKeys.links(filters),
    queryFn: ({ pageParam, signal }) => checkout.listLinks(client, { ...filters, limit: 25, cursor: pageParam }, { signal }),
    initialPageParam: null,
    getNextPageParam: (p) => p.next_cursor,
    refetchInterval: 30_000,
  })
  const canManage = perms.can(PERM.linkManage)
  const search = sp.toString() ? `?${sp.toString()}` : ''

  const columns: Column<CheckoutLink>[] = [
    {
      id: 'link',
      header: 'Link',
      cell: (l) => (
        <div className="flex min-w-0 flex-col gap-0.5">
          <span className="font-medium text-fg">{purposeLabel(l.purpose)}</span>
          <span className="text-xs text-fg-subtle">
            {channelLabel(l.channel)}, by {creatorLabel(l.created_by)}
          </span>
        </div>
      ),
    },
    { id: 'customer', header: 'Customer', hideOnMobile: true, cell: (l) => <ContactName id={l.contact_id} withPhone markTest className="max-w-48" /> },
    { id: 'what', header: 'For', hideOnMobile: true, cell: (l) => <span className="text-fg-muted">{linkWhat(l)}</span> },
    {
      id: 'state',
      header: 'Status',
      accessor: (l) => l.state,
      sortable: true,
      cell: (l) => {
        const s = STATE[l.state]
        return (
          <span className="flex flex-col items-start gap-0.5">
            <Tooltip content={s.help}>
              <Badge tone={s.tone} tabIndex={0}>
                {s.label}
              </Badge>
            </Tooltip>
            <span className="text-2xs text-fg-subtle">{l.open_count ? `Opened ${l.open_count}×` : 'Not opened'}</span>
          </span>
        )
      },
    },
    {
      id: 'when',
      header: 'Expires',
      align: 'right',
      sortable: true,
      accessor: (l) => new Date(l.submitted_at ?? l.revoked_at ?? l.expires_at),
      cell: (l) =>
        l.state === 'submitted' ? (
          <span className="text-xs text-fg-muted">
            Used <DateTime value={l.submitted_at} format="relative" />
          </span>
        ) : l.state === 'revoked' ? (
          <span className="text-xs text-fg-muted">
            Revoked <DateTime value={l.revoked_at} format="relative" />
          </span>
        ) : (
          <span className="text-xs text-fg-muted">
            {l.state === 'expired' ? 'Expired ' : ''}
            <DateTime value={l.expires_at} format="relative" />
          </span>
        ),
    },
    {
      id: 'copy',
      header: <span className="sr-only">Copy</span>,
      align: 'right',
      width: 48,
      cell: (l) =>
        l.url && l.state === 'open' ? (
          <span onClick={(e) => e.stopPropagation()} onKeyDown={(e) => e.stopPropagation()}>
            <CopyButton text={l.url} size="xs" label="Copy link" />
          </span>
        ) : null,
    },
  ]

  const anyFilter = Boolean(filters.state || filters.purpose || filters.channel)
  return (
    <div style={productStyle('keeper')}>
      <PageContainer>
        <PageHeader
          title="Checkout links"
          description="One-tap order pages you send in chat. The customer checks the cart, adds an address and confirms; Owletly creates the order."
          actions={
            <>
              <Select aria-label="Period" value={String(days)} onChange={(e) => setParam('days', e.target.value === '30' ? '' : e.target.value)} options={PERIODS} className="w-40" />
              {canManage ? (
                <Button variant="primary" icon={<Plus />} onClick={() => setCreating(true)}>
                  New link
                </Button>
              ) : (
                <Tooltip content="Your role can see links but not create them.">
                  <span>
                    <Button variant="primary" icon={<Plus />} disabled>
                      New link
                    </Button>
                  </span>
                </Tooltip>
              )}
            </>
          }
        />
        <Overview days={days} />

        <section aria-labelledby="links-h" className="flex flex-col gap-3">
          <div className="flex flex-wrap items-end justify-between gap-3">
            <h2 id="links-h" className="font-display text-lg font-medium text-fg">
              All links
            </h2>
            <div className="flex flex-wrap gap-2">
              <Select
                aria-label="Status"
                value={filters.state ?? ''}
                onChange={(e) => setParam('state', e.target.value)}
                options={[{ value: '', label: 'Any status' }, ...(Object.keys(STATE) as LinkState[]).map((k) => ({ value: k, label: STATE[k].label }))]}
                className="w-36"
              />
              <Select
                aria-label="Purpose"
                value={filters.purpose ?? ''}
                onChange={(e) => setParam('purpose', e.target.value)}
                options={[{ value: '', label: 'Any purpose' }, ...(Object.keys(PURPOSE_LABEL) as LinkPurpose[]).map((k) => ({ value: k, label: PURPOSE_LABEL[k] }))]}
                className="w-48"
              />
              <Select
                aria-label="Channel"
                value={filters.channel ?? ''}
                onChange={(e) => setParam('channel', e.target.value)}
                options={[{ value: '', label: 'Any channel' }, ...(Object.keys(LINK_CHANNEL_LABEL) as LinkChannel[]).map((k) => ({ value: k, label: LINK_CHANNEL_LABEL[k] }))]}
                className="w-40"
              />
            </div>
          </div>
          {list.isError ? (
            <ProblemNotice error={list.error} title="Links did not load" onRetry={() => void list.refetch()} />
          ) : (
            <DataTable
              columns={columns}
              rows={list.data?.pages.flatMap((p) => p.data)}
              loading={list.isPending}
              getRowId={(l) => l.id}
              selectedId={linkId}
              onRowClick={(l) => navigate(`/checkout/l/${l.id}${search}`)}
              hasMore={list.hasNextPage}
              onLoadMore={() => void list.fetchNextPage()}
              loadingMore={list.isFetchingNextPage}
              caption="Checkout links"
              empty={
                <EmptyState
                  size="sm"
                  icon={<Link2 />}
                  title={anyFilter ? 'No link matches these filters' : 'No checkout links yet'}
                  description={anyFilter ? 'Clear a filter to see more.' : 'The AI agent sends one when a chat is ready to order, or create one for a customer yourself.'}
                  action={
                    anyFilter ? (
                      <Button size="sm" onClick={() => setSp(days === 30 ? {} : { days: String(days) }, { replace: true })}>
                        Clear filters
                      </Button>
                    ) : canManage ? (
                      <Button size="sm" icon={<Plus />} onClick={() => setCreating(true)}>
                        New link
                      </Button>
                    ) : undefined
                  }
                />
              }
            />
          )}
          {meta.data ? (
            <p className="text-xs text-fg-subtle">
              Links last {meta.data.settings.link_ttl_hours} hours by default and work once. Customers may change quantities: {meta.data.settings.allow_qty_edit ? `yes, up to ${meta.data.settings.max_qty_per_line} each` : 'no'}. Payment:{' '}
              {meta.data.payment_methods.map((m) => (m === 'cod' ? 'cash on delivery' : m === 'bkash' ? 'bKash' : m === 'nagad' ? 'Nagad' : m === 'card' ? 'card' : m)).join(', ')}. Your
              shop is the seller on every page{meta.data.settings.merchant_name ? ` (${meta.data.settings.merchant_name})` : ''}
              {meta.data.settings.show_powered_by === false ? '; Owletly is not shown to customers.' : '.'}
            </p>
          ) : null}
          {/* the shop's details and policies on its pages (BUG-0600) */}
          <ShopSetupNotice />
          {meta.data ? <PoweredBySetting on={meta.data.settings.show_powered_by !== false} canChange={perms.can(PERM.checkoutSettings)} /> : null}
          {/* outside Bangladesh: the shop's own shipping (renders nothing for a Bangladeshi workspace; BUG-0490) */}
          <ShippingSetting canChange={perms.can(PERM.salesSettings)} />
        </section>
      </PageContainer>

      <LinkDrawer id={linkId ?? null} onClose={() => navigate(`/checkout${search}`)} />
      <CreateLinkDialog open={creating} onClose={() => setCreating(false)} meta={meta.data} />
    </div>
  )
}

