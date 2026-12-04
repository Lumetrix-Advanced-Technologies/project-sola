import { useMemo, useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { CircleCheck, CircleX, RotateCcw, Trophy } from 'lucide-react'
import type { Play, PlayOutcome } from '@owletly/sdk/modules/play'
import { DataTable, DateTime, Drawer, EmptyState, KeyValue, Money, Select, cn, type Column } from '@owletly/ui'
import { PlayPage } from '../components/PlayPage'
import { Bn, PrizeTypeLabel } from '../components/bits'
import { EXCLUSION } from '../lib/labels'
import { pct, shortId } from '../lib/format'
import { useContactNames } from '../lib/contacts'
import { ProblemNotice } from '../lib/problem'
import { useCampaign, useCampaignNames, usePlays } from '../lib/queries'

/**
 * The draw, made visible: each candidate's weight as a run on one line, in display order, and the roll that landed
 * in the winner's run. Re-deriving the prize from this record is what "audit replays" means.
 */
function AuditStrip({ p, labels }: { p: Play; labels: Map<string, string> }) {
  const total = Math.max(1, p.audit.total_weight)
  const runs = p.audit.candidates.reduce<Array<(typeof p.audit.candidates)[number] & { start: number; end: number }>>((acc, c) => {
    const start = acc.length ? acc[acc.length - 1]!.end : 0
    return [...acc, { ...c, start, end: start + c.weight }]
  }, [])
  return (
    <div className="flex flex-col gap-2">
      <div className="relative pt-5">
        <span
          className="absolute top-0 -translate-x-1/2 whitespace-nowrap rounded-sm bg-inverse px-1.5 text-2xs font-medium tabular-nums text-on-inverse"
          style={{ left: `${(Math.min(p.audit.roll + 0.5, total) / total) * 100}%` }}
        >
          roll {p.audit.roll}
        </span>
        <div className="flex h-7 w-full gap-0.5" aria-hidden="true">
          {runs.map((r) => (
            <span
              key={r.prize_id}
              className={cn('h-full first:rounded-l-md last:rounded-r-md', r.prize_id === p.prize_id ? 'bg-[var(--play-ink)]' : 'bg-line-strong')}
              style={{ width: `${(r.weight / total) * 100}%` }}
            />
          ))}
        </div>
      </div>
      <table className="w-full text-sm">
        <caption className="sr-only">Candidates in display order with their weight ranges</caption>
        <thead>
          <tr className="border-b border-line text-left text-xs text-fg-subtle">
            <th scope="col" className="py-1.5 font-normal">
              Candidate
            </th>
            <th scope="col" className="py-1.5 text-right font-normal">
              Weight
            </th>
            <th scope="col" className="py-1.5 text-right font-normal">
              Range
            </th>
            <th scope="col" className="py-1.5 text-right font-normal">
              Chance
            </th>
          </tr>
        </thead>
        <tbody>
          {runs.map((r) => {
            const won = r.prize_id === p.prize_id
            return (
              <tr key={r.prize_id} className={cn('border-b border-line last:border-0', won && 'font-medium')}>
                <td className="py-1.5 text-fg">
                  {labels.get(r.prize_id) ?? shortId(r.prize_id)}
                  {won ? <span className="ml-1.5 text-xs text-[var(--play-ink)]">drawn</span> : null}
                </td>
                <td className="py-1.5 text-right tabular-nums text-fg-muted">{r.weight}</td>
                <td className="py-1.5 text-right tabular-nums text-fg-muted">
                  {r.start} to {r.end - 1}
                </td>
                <td className="py-1.5 text-right tabular-nums text-fg-muted">{pct(r.weight / total)}</td>
              </tr>
            )
          })}
        </tbody>
      </table>
      {p.audit.excluded?.length ? (
        <p className="text-xs text-fg-subtle">
          Left out of this draw: {p.audit.excluded.map((x) => `${labels.get(x.prize_id) ?? shortId(x.prize_id)} (${EXCLUSION[x.reason] ?? x.reason})`).join(', ')}.
        </p>
      ) : null}
    </div>
  )
}

function PlayDrawer({ p, onClose, campaignName, customer }: { p: Play | null; onClose: () => void; campaignName: string; customer: string | undefined }) {
  const campaign = useCampaign(p?.campaign_id)
  const labels = useMemo(() => new Map((campaign.data?.prizes ?? []).map((x) => [x.id, x.label])), [campaign.data])
  return (
    <Drawer open={Boolean(p)} onClose={onClose} title="Play record" description="Exactly what the server drew, kept so anyone can check it." width={520}>
      {p ? (
        <div className="flex flex-col gap-5 p-5">
          <KeyValue
            items={[
              { label: 'Result', value: p.outcome === 'win' ? `Won ${p.prize_label ?? 'a prize'}` : 'No prize (Try again)' },
              { label: 'Campaign', value: <Link to={`/play/campaigns/${p.campaign_id}`} className="underline underline-offset-2">{campaignName}</Link> },
              {
                label: 'Customer',
                value: p.contact_id ? (
                  <Link to={`/crm/contacts/${p.contact_id}`} className="underline underline-offset-2">
                    {customer ?? shortId(p.contact_id)}
                  </Link>
                ) : (
                  'Anonymous link'
                ),
              },
              { label: 'Played', value: <DateTime value={p.played_at} format="datetime" /> },
              { label: 'Cost to the budget', value: <Money minor={p.expected_cost_minor} currency={p.currency} fraction="auto" /> },
              { label: 'Draw method', value: p.audit.algo, mono: true },
              { label: 'Play id', value: p.id, mono: true, copy: p.id },
            ]}
          />
          <div
            className={cn(
              'flex items-start gap-2 rounded-md border px-3 py-2 text-sm',
              p.audit_replay_ok ? 'border-ok/30 bg-ok/6' : 'border-down/30 bg-down/6',
            )}
          >
            {p.audit_replay_ok ? <CircleCheck className="mt-0.5 size-4 shrink-0 text-ok" aria-hidden="true" /> : <CircleX className="mt-0.5 size-4 shrink-0 text-down" aria-hidden="true" />}
            <span>
              <span className="font-medium text-fg">{p.audit_replay_ok ? 'Replays correctly' : 'Does not replay'}</span>
              <span className="block text-fg-muted">
                {p.audit_replay_ok
                  ? `Roll ${p.audit.roll} of ${p.audit.total_weight} falls in the drawn prize's range, so the stored record re-derives this result.`
                  : 'The stored roll does not lead to the recorded prize. Report this play id to the owletly team.'}
              </span>
            </span>
          </div>
          <section className="flex flex-col gap-2">
            <h3 className="font-display text-sm font-medium text-fg">The draw</h3>
            <AuditStrip p={p} labels={labels} />
          </section>
        </div>
      ) : null}
    </Drawer>
  )
}

export function Component() {
  const [search, setSearch] = useSearchParams()
  const campaignId = search.get('campaign') ?? ''
  const outcome = (search.get('outcome') ?? '') as PlayOutcome | ''
  const params = useMemo(() => ({ campaign_id: campaignId || undefined, outcome: outcome || undefined }), [campaignId, outcome])
  const plays = usePlays(params)
  const names = useCampaignNames()
  const rows = plays.data?.pages.flatMap((p) => p.data)
  const customers = useContactNames(rows?.map((r) => r.contact_id) ?? [])
  const [open, setOpen] = useState<Play | null>(null)
  const setParam = (k: string, v: string) => {
    const next = new URLSearchParams(search)
    if (v) next.set(k, v)
    else next.delete(k)
    setSearch(next, { replace: true })
  }

  const columns: Column<Play>[] = [
    { id: 'when', header: 'Played', cell: (p) => <DateTime value={p.played_at} />, accessor: (p) => p.played_at },
    {
      id: 'result',
      header: 'Result',
      cell: (p) =>
        p.outcome === 'win' ? (
          <span className="flex min-w-0 flex-col">
            <span className="inline-flex items-center gap-1.5 font-medium text-fg">
              <Trophy className="size-3.5 text-[var(--play-ink)]" aria-hidden="true" />
              {p.prize_label ?? 'Prize'}
            </span>
            {p.prize_type ? <PrizeTypeLabel type={p.prize_type} /> : null}
          </span>
        ) : (
          <span className="inline-flex items-center gap-1.5 text-fg-muted">
            <RotateCcw className="size-3.5" aria-hidden="true" />
            No prize
          </span>
        ),
    },
    {
      id: 'campaign',
      header: 'Campaign',
      cell: (p) => <span className="truncate text-fg-muted">{names.map.get(p.campaign_id)?.name ?? shortId(p.campaign_id)}</span>,
      hideOnMobile: true,
    },
    {
      id: 'customer',
      header: 'Customer',
      cell: (p) => (p.contact_id ? <Bn className="truncate text-fg">{customers.get(p.contact_id) ?? shortId(p.contact_id)}</Bn> : <span className="text-fg-subtle">Anonymous</span>),
      hideOnMobile: true,
    },
    { id: 'cost', header: 'Cost', align: 'right', cell: (p) => <Money minor={p.expected_cost_minor} currency={p.currency} fraction="auto" className={p.expected_cost_minor ? 'text-fg' : 'text-fg-subtle'} /> },
    {
      id: 'audit',
      header: 'Audit',
      align: 'right',
      cell: (p) => (
        <span className={cn('inline-flex items-center gap-1 text-xs', p.audit_replay_ok ? 'text-fg-muted' : 'font-medium text-down')}>
          {p.audit_replay_ok ? <CircleCheck className="size-3.5 text-ok" aria-hidden="true" /> : <CircleX className="size-3.5" aria-hidden="true" />}
          {p.audit_replay_ok ? 'Replays' : 'Mismatch'}
          <span className="tabular-nums text-fg-subtle">
            {p.audit.roll}/{p.audit.total_weight}
          </span>
        </span>
      ),
      hideOnMobile: true,
    },
  ]

  const campaignOptions = [{ value: '', label: 'All campaigns' }, ...[...names.map.values()].map((c) => ({ value: c.id, label: c.name }))]
  return (
    <PlayPage title="Plays" description="Every play, newest first, with what the server drew and the record that proves it. Open a play to see its draw.">
      <div className="flex flex-wrap gap-3">
        <Select aria-label="Campaign" value={campaignId} onChange={(e) => setParam('campaign', e.target.value)} options={campaignOptions} className="w-full sm:w-64" />
        <Select
          aria-label="Result"
          value={outcome}
          onChange={(e) => setParam('outcome', e.target.value)}
          options={[
            { value: '', label: 'Every result' },
            { value: 'win', label: 'Won a prize' },
            { value: 'nothing', label: 'No prize' },
          ]}
          className="w-full sm:w-44"
        />
      </div>
      {plays.isError ? (
        <ProblemNotice error={plays.error} onRetry={() => void plays.refetch()} />
      ) : (
        <DataTable
          caption="Plays"
          columns={columns}
          rows={rows}
          getRowId={(p) => p.id}
          loading={plays.isPending}
          onRowClick={setOpen}
          selectedId={open?.id}
          hasMore={plays.hasNextPage}
          onLoadMore={() => void plays.fetchNextPage()}
          loadingMore={plays.isFetchingNextPage}
          empty={<EmptyState size="sm" title="No plays yet" description={campaignId || outcome ? 'Nothing matches these filters.' : 'Plays appear here as customers open their game links and play.'} />}
        />
      )}
      <PlayDrawer
        p={open}
        onClose={() => setOpen(null)}
        campaignName={open ? (names.map.get(open.campaign_id)?.name ?? shortId(open.campaign_id)) : ''}
        customer={open?.contact_id ? customers.get(open.contact_id) : undefined}
      />
    </PlayPage>
  )
}
