import { useMemo, useState, type ReactNode } from 'react'
import { Link, useNavigate, useParams } from 'react-router'
import { CircleStop, Ellipsis, Link2, Pause, Pencil, Play as PlayIcon, Trash2 } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { play, playKeys, type CampaignDetail } from '@owletly/sdk/modules/play'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { Button, Card, CardBody, CardHeader, ConfirmDialog, DateTime, IconButton, Menu, Money, Skeleton, Tooltip, buttonClass, cn, formatMoney, useToast } from '@owletly/ui'
import { CampaignsCrumb, PLAY_BUTTON, PlayPage } from '../components/PlayPage'
import { Distribution } from '../components/Distribution'
import { Fairness } from '../components/Fairness'
import { LinkFunnel, VoucherSplit } from '../components/Funnels'
import { GamePreview, type PreviewPrize } from '../components/GamePreview'
import { IssueLinkDialog } from '../components/IssueLink'
import { Bn, Meter, PhaseBadge, PrizeTypeLabel, Swatch } from '../components/bits'
import { KIND } from '../lib/labels'
import { bp, pct, prizeValue } from '../lib/format'
import { oddsOf } from '../lib/odds'
import { NO_PERMISSION, PERM, usePermissions } from '../lib/permissions'
import { ProblemNotice, problemMessage } from '../lib/problem'
import { useCampaign, useCampaignStats, useInvalidatePlay, useMeta } from '../lib/queries'

function Kpi({ label, value, sub, children, className }: { label: string; value: ReactNode; sub?: ReactNode; children?: ReactNode; className?: string }) {
  return (
    <div className={cn('flex min-w-0 flex-col gap-1 px-4 py-3', className)}>
      <span className="text-xs text-fg-subtle">{label}</span>
      <span className="truncate text-[22px] font-semibold leading-7 text-fg">{value}</span>
      {children}
      <span className="min-h-4 truncate text-xs text-fg-muted">{sub}</span>
    </div>
  )
}

function windowText(c: CampaignDetail): ReactNode {
  if (c.phase === 'scheduled' && c.starts_at)
    return (
      <>
        Opens <DateTime value={c.starts_at} />
      </>
    )
  if (c.phase === 'ended' && (c.ended_at || c.ends_at))
    return (
      <>
        Ended <DateTime value={c.ended_at ?? c.ends_at} format="date" />
      </>
    )
  if (c.ends_at)
    return (
      <>
        Runs until <DateTime value={c.ends_at} format="date" />
      </>
    )
  return c.status === 'draft' ? 'Not started' : 'No end date'
}

function useLifecycle(c: CampaignDetail | undefined) {
  const qc = useQueryClient()
  const invalidate = useInvalidatePlay()
  const { toast } = useToast()
  const done = (title: string, description?: string) => (next: CampaignDetail) => {
    qc.setQueryData(playKeys.campaign(next.id), next)
    invalidate(next.id)
    toast({ title, description, tone: 'ok' })
  }
  const fail = (title: string) => (e: unknown) => toast({ title, description: problemMessage(e), tone: 'down' })
  return {
    activate: useOwletlyMutation((cl) => play.activateCampaign(cl, c!.id), {
      onSuccess: (n) => done(c?.status === 'paused' ? 'Campaign resumed' : 'Campaign started', n.phase === 'scheduled' ? 'It opens at the start time you set.' : 'Customers with a link can play now.')(n),
      onError: fail('Could not start the campaign'),
    }),
    pause: useOwletlyMutation((cl) => play.pauseCampaign(cl, c!.id), {
      onSuccess: done('Campaign paused', 'Nobody can play until you resume it. Vouchers already won keep working.'),
      onError: fail('Could not pause the campaign'),
    }),
    end: useOwletlyMutation((cl) => play.endCampaign(cl, c!.id), { onSuccess: done('Campaign ended') }),
    remove: useOwletlyMutation((cl) => play.deleteCampaign(cl, c!.id)),
  }
}

export function Component() {
  const { campaignId } = useParams()
  const navigate = useNavigate()
  const qc = useQueryClient()
  const { toast } = useToast()
  const perms = usePermissions()
  const canManage = perms.can(PERM.manage)
  const campaign = useCampaign(campaignId)
  const c = campaign.data
  const stats = useCampaignStats(campaignId, Boolean(c))
  const meta = useMeta()
  const life = useLifecycle(c)
  const [confirmEnd, setConfirmEnd] = useState(false)
  const [confirmDelete, setConfirmDelete] = useState(false)
  const [issuing, setIssuing] = useState(false)

  const ordered = useMemo(() => (c ? [...c.prizes].sort((a, b) => a.sort_order - b.sort_order) : []), [c])
  const budgetLeft = c && c.budget_minor !== null ? Math.max(0, c.budget_minor - c.spent_minor) : null
  const odds = useMemo(() => oddsOf(ordered, budgetLeft), [ordered, budgetLeft])
  const preview = useMemo<PreviewPrize[]>(
    () =>
      ordered.map((p) => ({
        id: p.id,
        label: p.label,
        label_bn: p.label_bn,
        type: p.type,
        value: p.value,
        max_discount_minor: p.max_discount_minor,
        min_order_minor: p.min_order_minor,
        color: p.color || 'var(--color-fg-faint)',
        chance: odds.chance.get(p.id) ?? 0,
      })),
    [ordered, odds],
  )

  if (!c) {
    return (
      <PlayPage title="Campaign" crumbs={<CampaignsCrumb>Campaign</CampaignsCrumb>} nav={false}>
        {campaign.isError ? (
          <ProblemNotice error={campaign.error} onRetry={() => void campaign.refetch()} />
        ) : (
          <div className="flex flex-col gap-4" aria-busy="true">
            <Skeleton className="h-24 w-full" />
            <div className="grid gap-4 lg:grid-cols-[minmax(0,1fr)_360px]">
              <Skeleton className="h-96 w-full" />
              <Skeleton className="h-96 w-full" />
            </div>
          </div>
        )}
      </PlayPage>
    )
  }

  const s = stats.data
  const ended = c.status === 'ended'
  const canStart = c.status === 'draft' || c.status === 'paused'
  const canIssue = canManage && (c.phase === 'live' || c.phase === 'scheduled')
  const budgetUsed = c.budget_minor ? c.spent_minor / c.budget_minor : 0
  const deletable = c.status === 'draft' && c.plays_count === 0 && !c.started_at

  const actions = (
    <>
      {canIssue ? (
        <Button variant="secondary" icon={<Link2 />} onClick={() => setIssuing(true)}>
          Send a game link
        </Button>
      ) : null}
      {!ended ? (
        <Link to={`/play/campaigns/${c.id}/edit`} className={buttonClass({ variant: 'secondary' })}>
          <Pencil aria-hidden="true" />
          {canManage ? 'Edit' : 'View setup'}
        </Link>
      ) : (
        <Link to={`/play/campaigns/${c.id}/edit`} className={buttonClass({ variant: 'ghost' })}>
          View setup
        </Link>
      )}
      {canStart ? (
        <Tooltip content={NO_PERMISSION} disabled={canManage || perms.loading}>
          <span>
            <Button variant="primary" className={PLAY_BUTTON} icon={<PlayIcon />} disabled={!canManage} loading={life.activate.isPending} onClick={() => life.activate.mutate()}>
              {c.status === 'paused' ? 'Resume' : 'Start campaign'}
            </Button>
          </span>
        </Tooltip>
      ) : null}
      {c.status === 'active' ? (
        <Tooltip content={NO_PERMISSION} disabled={canManage || perms.loading}>
          <span>
            <Button variant="secondary" icon={<Pause />} disabled={!canManage} loading={life.pause.isPending} onClick={() => life.pause.mutate()}>
              Pause
            </Button>
          </span>
        </Tooltip>
      ) : null}
      {canManage && !ended ? (
        <Menu
          align="end"
          trigger={(p) => (
            <IconButton aria-label="More campaign actions" variant="secondary" {...p}>
              <Ellipsis />
            </IconButton>
          )}
          items={[
            {
              id: 'end',
              label: 'End campaign',
              description: 'Stops play for good. Vouchers already won keep working.',
              icon: <CircleStop />,
              danger: true,
              onSelect: () => setConfirmEnd(true),
            },
            ...(deletable
              ? [
                  {
                    id: 'delete',
                    label: 'Delete draft',
                    description: 'Only for a draft that never ran.',
                    icon: <Trash2 />,
                    danger: true,
                    onSelect: () => setConfirmDelete(true),
                  },
                ]
              : []),
          ]}
        />
      ) : null}
    </>
  )

  return (
    <PlayPage
      title={c.name}
      description={c.name_bn ? <Bn>{c.name_bn}</Bn> : undefined}
      crumbs={<CampaignsCrumb>{c.name}</CampaignsCrumb>}
      meta={
        <>
          <PhaseBadge phase={c.phase} />
          <span className="text-sm text-fg-muted">{KIND[c.kind].label}</span>
          <span className="text-sm text-fg-muted">{windowText(c)}</span>
          <span className="text-sm text-fg-muted">
            {c.max_plays_per_contact} {c.max_plays_per_contact === 1 ? 'play' : 'plays'} per customer
            {c.eligibility?.new_customers_only ? ', new customers only' : ''}
            {c.eligibility?.tags_any?.length ? `, tagged ${c.eligibility.tags_any.join(' or ')}` : ''}
          </span>
        </>
      }
      actions={actions}
      nav={false}
    >
      {c.status === 'draft' ? (
        <p className="rounded-lg border border-line bg-surface-2 px-4 py-3 text-sm text-fg-muted">
          This is a draft: nobody can play yet. Check the prizes and their chances on the right, then press <span className="font-medium text-fg">Start campaign</span>.
        </p>
      ) : null}
      {c.phase === 'paused' ? (
        <p className="rounded-lg border border-line bg-surface-2 px-4 py-3 text-sm text-fg-muted">Paused: links open but nobody can play. Vouchers already won keep working.</p>
      ) : null}

      <section aria-label="Campaign numbers" className="grid grid-cols-2 gap-px overflow-hidden rounded-lg border border-line bg-line md:grid-cols-3 xl:grid-cols-5 [&>*]:bg-surface">
        <Kpi label="Plays" value={c.plays_count.toLocaleString('en-IN')} sub={s ? `by ${s.unique_contacts} customers` : ' '} />
        <Kpi label="Win rate" value={s && s.plays ? bp(s.win_rate_bp, 0) : '—'} sub={s ? (s.plays ? `${s.wins} vouchers won` : 'No plays yet') : ' '} />
        <Kpi
          label="Vouchers used"
          value={s && s.vouchers.issued ? bp(s.vouchers.redemption_rate_bp, 0) : '—'}
          sub={s ? (s.vouchers.issued ? `${s.vouchers.redeemed} of ${s.vouchers.issued} issued` : 'None issued yet') : ' '}
        />
        <Kpi
          label="Budget used"
          value={c.budget_minor === null ? <Money minor={c.spent_minor} currency={c.currency} compact tabular={false} /> : pct(budgetUsed, 0)}
          sub={
            c.budget_minor === null ? (
              'No budget limit'
            ) : (
              <>
                <Money minor={c.spent_minor} currency={c.currency} compact /> of <Money minor={c.budget_minor} currency={c.currency} compact />
              </>
            )
          }
        >
          {c.budget_minor !== null ? <Meter value={budgetUsed} label="Budget used" className="mt-0.5" /> : null}
        </Kpi>
        <Kpi
          className="col-span-2 md:col-span-2 xl:col-span-1"
          label="Real discount given"
          value={s ? <Money minor={s.cost.realized_discount_minor} currency={s.cost.currency} compact tabular={false} /> : '—'}
          sub={s ? 'on orders that used a voucher' : ' '}
        />
      </section>

      <div className="grid gap-6 xl:grid-cols-[minmax(0,1fr)_minmax(320px,380px)] xl:items-start">
        <div className="flex min-w-0 flex-col gap-6">
          <Card>
            <CardHeader
              title="Who won what"
              description={s && s.plays ? `Each prize's share of the ${s.plays} plays against its configured chance.` : 'Each prize against its configured chance, once customers play.'}
            />
            <CardBody>
              {stats.isPending ? (
                <Skeleton className="h-48 w-full" />
              ) : stats.isError ? (
                <ProblemNotice error={stats.error} onRetry={() => void stats.refetch()} compact />
              ) : s && s.distribution.length ? (
                <Distribution rows={s.distribution} plays={s.plays} currency={c.currency} />
              ) : (
                <p className="text-sm text-fg-subtle">No prizes yet.</p>
              )}
            </CardBody>
          </Card>

          <Card>
            <CardHeader title="Is it fair?" description="The server draws every result. Compare what happened with the configured chances, or test the setup before customers do." />
            <CardBody>
              <Fairness stats={s} prizes={ordered} budgetLeft={budgetLeft} currency={c.currency} campaignId={c.id} />
            </CardBody>
          </Card>

          <div className="grid gap-6 md:grid-cols-2">
            <Card>
              <CardHeader
                title="Vouchers"
                actions={
                  <Link to={`/play/vouchers?campaign=${c.id}`} className={buttonClass({ variant: 'ghost', size: 'sm' })}>
                    See all
                  </Link>
                }
              />
              <CardBody>{s ? <VoucherSplit v={s.vouchers} currency={c.currency} /> : <Skeleton className="h-20 w-full" />}</CardBody>
            </Card>
            <Card>
              <CardHeader
                title="Game links"
                actions={
                  <Link to={`/play/plays?campaign=${c.id}`} className={buttonClass({ variant: 'ghost', size: 'sm' })}>
                    See plays
                  </Link>
                }
              />
              <CardBody>{s ? <LinkFunnel links={s.links} /> : <Skeleton className="h-20 w-full" />}</CardBody>
            </Card>
          </div>
        </div>

        <aside className="flex min-w-0 flex-col gap-4 xl:sticky xl:top-[calc(var(--topbar-h)+16px)]" aria-label="Preview and prizes">
          <Card className="p-4">
            <GamePreview kind={c.kind} theme={c.theme} prizes={preview} currency={c.currency} />
          </Card>
          <Card>
            <CardHeader title="Prizes now" description={odds.totalWeight ? `Chance to win ${pct(odds.winChance)}, about ${formatMoney(Math.round(odds.costPerPlay / 100) * 100, { currency: c.currency, fraction: 'auto' })} per play.` : 'No prize can come up right now.'} />
            <ul className="divide-y divide-line border-t border-line">
              {ordered.map((p) => {
                const chance = odds.chance.get(p.id) ?? 0
                const out = odds.excluded.get(p.id)
                return (
                  <li key={p.id} className={cn('flex items-center gap-3 px-4 py-2.5', !chance && 'opacity-70')}>
                    <Swatch color={p.color} />
                    <div className="min-w-0 flex-1">
                      <p className="truncate text-sm font-medium text-fg">{p.label}</p>
                      <p className="flex flex-wrap items-center gap-x-2 text-xs text-fg-subtle">
                        <PrizeTypeLabel type={p.type} />
                        <span>{prizeValue(p, c.currency, { withMinimum: true })}</span>
                      </p>
                    </div>
                    <div className="shrink-0 text-right">
                      <p className="text-sm font-medium tabular-nums text-fg">{chance ? pct(chance) : '—'}</p>
                      <p className="text-xs text-fg-subtle">
                        {out === 'inactive' ? 'Off' : out === 'stock' ? 'None left' : out === 'budget' ? 'Over budget' : out === 'zero_weight' ? 'Weight 0' : p.max_awards !== null ? `${Math.max(0, p.max_awards - p.awarded_count)} left` : `${p.awarded_count} won`}
                      </p>
                    </div>
                  </li>
                )
              })}
            </ul>
          </Card>
        </aside>
      </div>

      <IssueLinkDialog campaign={c} open={issuing} onClose={() => setIssuing(false)} defaultTtl={meta.data?.settings.link_ttl_hours ?? 72} />

      <ConfirmDialog
        open={confirmEnd}
        onClose={() => setConfirmEnd(false)}
        title={`End ${c.name}?`}
        description="Nobody can play again and the campaign cannot be restarted. Vouchers already won keep working until they expire."
        confirmLabel="End campaign"
        tone="danger"
        onConfirm={async () => {
          try {
            await life.end.mutateAsync()
          } catch (e) {
            throw new Error(problemMessage(e), { cause: e })
          }
        }}
      />
      <ConfirmDialog
        open={confirmDelete}
        onClose={() => setConfirmDelete(false)}
        title={`Delete ${c.name}?`}
        description="The draft and its prizes are removed. This cannot be undone."
        confirmLabel="Delete draft"
        tone="danger"
        onConfirm={async () => {
          try {
            await life.remove.mutateAsync()
            void qc.invalidateQueries({ queryKey: ['play', 'campaigns'] })
            toast({ title: 'Draft deleted', tone: 'ok' })
            navigate('/play')
          } catch (e) {
            throw new Error(problemMessage(e), { cause: e })
          }
        }}
      />
    </PlayPage>
  )
}
