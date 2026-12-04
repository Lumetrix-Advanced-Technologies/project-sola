import { useMemo, useState } from 'react'
import { Link, useNavigate } from 'react-router'
import { Plus } from 'lucide-react'
import type { Campaign, CampaignStatus } from '@owletly/sdk/modules/play'
import { Button, DataTable, DateTime, EmptyState, Money, StatTile, TabList, Tabs, Tooltip, formatMoneyCompact, type Column } from '@owletly/ui'
import { PLAY_BUTTON, PlayPage } from '../components/PlayPage'
import { Bn, Meter, PhaseBadge } from '../components/bits'
import { KIND } from '../lib/labels'
import { bp, pct } from '../lib/format'
import { NO_PERMISSION, PERM, usePermissions } from '../lib/permissions'
import { ProblemNotice } from '../lib/problem'
import { useCampaigns, useOverview } from '../lib/queries'

type Filter = 'all' | CampaignStatus

function windowCell(c: Campaign) {
  if (c.phase === 'draft') return <span className="text-fg-subtle">Not started</span>
  const end = c.ended_at ?? c.ends_at
  if (c.phase === 'scheduled' && c.starts_at)
    return (
      <span className="text-fg-muted">
        Opens <DateTime value={c.starts_at} format="date" />
      </span>
    )
  if (c.phase === 'ended')
    return (
      <span className="text-fg-muted">
        Ended <DateTime value={end} format="date" />
      </span>
    )
  return end ? (
    <span className="text-fg-muted">
      Until <DateTime value={end} format="date" />
    </span>
  ) : (
    <span className="text-fg-subtle">No end date</span>
  )
}

export function Component() {
  const navigate = useNavigate()
  const perms = usePermissions()
  const canManage = perms.can(PERM.manage)
  const [filter, setFilter] = useState<Filter>('all')
  const params = useMemo(() => ({ status: filter === 'all' ? undefined : filter }), [filter])
  const campaigns = useCampaigns(params)
  const overview = useOverview()
  const ov = overview.data
  const rows = campaigns.data?.pages.flatMap((p) => p.data)

  const columns: Column<Campaign>[] = [
    {
      id: 'name',
      header: 'Campaign',
      cell: (c) => (
        <div className="flex min-w-0 flex-col">
          <Link to={`/play/campaigns/${c.id}`} className="truncate font-medium text-fg hover:underline focus-visible:outline-2 focus-visible:outline-offset-2" onClick={(e) => e.stopPropagation()}>
            {c.name}
          </Link>
          {c.name_bn ? <Bn className="truncate text-fg-muted">{c.name_bn}</Bn> : null}
        </div>
      ),
    },
    {
      id: 'phase',
      header: 'Status',
      cell: (c) => (
        <span className="flex flex-col items-start gap-0.5">
          <PhaseBadge phase={c.phase} />
          <span className="text-xs text-fg-subtle">{KIND[c.kind].short}</span>
        </span>
      ),
    },
    { id: 'window', header: 'When', cell: windowCell, hideOnMobile: true },
    { id: 'plays', header: 'Plays', align: 'right', accessor: (c) => c.plays_count },
    {
      id: 'wins',
      header: 'Win rate',
      align: 'right',
      cell: (c) => (c.plays_count ? pct(c.awards_count / c.plays_count, 0) : '—'),
      hideOnMobile: true,
    },
    {
      id: 'budget',
      header: 'Budget used',
      align: 'right',
      cell: (c) =>
        c.budget_minor === null ? (
          <span className="text-fg-muted">
            <Money minor={c.spent_minor} currency={c.currency} compact />, no limit
          </span>
        ) : (
          <div className="ml-auto flex w-36 flex-col items-end gap-1">
            <span className="text-xs text-fg-muted">
              <Money minor={c.spent_minor} currency={c.currency} compact /> of <Money minor={c.budget_minor} currency={c.currency} compact />
            </span>
            <Meter value={c.budget_minor ? c.spent_minor / c.budget_minor : 0} label={`Budget used for ${c.name}`} />
          </div>
        ),
      hideOnMobile: true,
    },
  ]

  const newButton = (
    <Tooltip content={NO_PERMISSION} disabled={canManage || perms.loading}>
      <span>
        <Button variant="primary" className={PLAY_BUTTON} icon={<Plus />} disabled={!canManage} onClick={() => navigate('/play/new')}>
          New campaign
        </Button>
      </span>
    </Tooltip>
  )

  const daily = ov && ov.daily_budget_minor > 0 ? ov.spent_today_minor / ov.daily_budget_minor : null
  return (
    <PlayPage
      title="Games"
      description="Spin-the-wheel and scratch-card campaigns your customers play from a chat link. Every result is drawn on the server, within your prize stock and budget."
      actions={newButton}
    >
      <section aria-label="Today and vouchers" className="grid grid-cols-2 gap-3 md:grid-cols-4">
        <StatTile label="Active campaigns" value={ov ? ov.campaigns.active : '—'} hint={ov ? `${ov.campaigns.draft} ${ov.campaigns.draft === 1 ? 'draft' : 'drafts'}, ${ov.campaigns.paused} paused` : undefined} loading={overview.isPending} />
        <StatTile label="Plays today" value={ov ? ov.plays_today.toLocaleString('en-IN') : '—'} hint={ov ? `${ov.wins_today} won` : undefined} loading={overview.isPending} />
        <StatTile
          label="Spent today"
          value={ov ? formatMoneyCompact(ov.spent_today_minor, { currency: ov.currency }) : '—'}
          hint={ov ? (daily !== null ? `${pct(daily, 0)} of the daily cap` : 'No daily cap') : undefined}
          loading={overview.isPending}
        />
        <StatTile
          label="Vouchers used"
          value={ov ? bp(ov.vouchers.redemption_rate_bp, 0) : '—'}
          hint={ov ? `${ov.vouchers.redeemed} of ${ov.vouchers.issued}, ${ov.active_vouchers} unused` : undefined}
          loading={overview.isPending}
        />
      </section>
      {overview.isError ? <ProblemNotice error={overview.error} onRetry={() => void overview.refetch()} compact /> : null}

      <section className="flex flex-col gap-3">
        <Tabs value={filter} onValueChange={(v) => setFilter(v as Filter)}>
          <TabList
            aria-label="Filter campaigns"
            items={[
              { value: 'all', label: 'All' },
              { value: 'active', label: 'Started', count: ov?.campaigns.active || undefined },
              { value: 'draft', label: 'Drafts', count: ov?.campaigns.draft || undefined },
              { value: 'paused', label: 'Paused', count: ov?.campaigns.paused || undefined },
              { value: 'ended', label: 'Ended' },
            ]}
          />
        </Tabs>
        {campaigns.isError ? (
          <ProblemNotice error={campaigns.error} onRetry={() => void campaigns.refetch()} />
        ) : (
          <DataTable
            caption="Game campaigns"
            columns={columns}
            rows={rows}
            getRowId={(c) => c.id}
            loading={campaigns.isPending}
            onRowClick={(c) => navigate(`/play/campaigns/${c.id}`)}
            hasMore={campaigns.hasNextPage}
            onLoadMore={() => void campaigns.fetchNextPage()}
            loadingMore={campaigns.isFetchingNextPage}
            empty={
              <EmptyState
                size="sm"
                title={filter === 'all' ? 'No game campaigns yet' : 'No campaigns here'}
                description={
                  filter === 'all'
                    ? 'Create a spin-the-wheel or scratch-card campaign, set the prizes and a budget, then send customers their game link from a chat.'
                    : 'Try another status.'
                }
                action={
                  canManage && filter === 'all' ? (
                    <Button variant="primary" className={PLAY_BUTTON} icon={<Plus />} onClick={() => navigate('/play/new')}>
                      New campaign
                    </Button>
                  ) : undefined
                }
              />
            }
          />
        )}
      </section>
    </PlayPage>
  )
}
