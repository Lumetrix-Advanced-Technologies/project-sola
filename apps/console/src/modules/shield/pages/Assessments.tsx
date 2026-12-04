import { useMemo } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router'
import { FlaskConical, PenLine, X } from 'lucide-react'
import { shield, shieldKeys, type Assessment, type AssessmentListParams, type Decision, type DecisionBasis } from '@owletly/sdk/modules/shield'
import { Badge, Button, DataTable, DateTime, EmptyState, Field, Input, Money, Select, Tooltip, buttonClass, type Column } from '@owletly/ui'
import { ShieldPage } from '../components/ShieldPage'
import { DecisionBadge, FilterBar, OrderCell, ScoreChip } from '../components/bits'
import { ProblemNotice } from '../lib/problem'
import { BASIS, DECISION, DECISIONS, REASON, reasonLabel } from '../lib/labels'
import { pct, signedPoints } from '../lib/format'
import { confidenceWord } from '../lib/score'
import { useCursorList, useOrderLookup, useShieldSettings, useThresholds } from '../lib/queries'

const TRIGGER: Record<string, string> = { order: 'New order', amended: 'Order changed', reassess: 'Re-scored', port: 'Port check', seed: 'Demo data' }

export function Component() {
  const [params, setParams] = useSearchParams()
  const navigate = useNavigate()
  const settings = useShieldSettings()
  const { low, high } = useThresholds(settings.data)

  const filter: AssessmentListParams = useMemo(() => {
    const f: AssessmentListParams = { limit: 50 }
    const d = params.get('decision')
    if (d && d in DECISION) f.decision = d as Decision
    const b = params.get('basis')
    if (b && b in BASIS) f.basis = b as DecisionBasis
    const min = params.get('min')
    if (min !== null && min !== '' && Number.isFinite(Number(min))) f.min_score = Number(min)
    const max = params.get('max')
    if (max !== null && max !== '' && Number.isFinite(Number(max))) f.max_score = Number(max)
    const from = params.get('from')
    if (from) f.from = from
    const to = params.get('to')
    if (to) f.to = to
    return f
  }, [params])
  const filtered = Boolean(filter.decision || filter.basis || filter.min_score !== undefined || filter.max_score !== undefined || filter.from || filter.to)

  const list = useCursorList<Assessment>(shieldKeys.assessments(filter), (c, cursor, signal) => shield.listAssessments(c, { ...filter, cursor }, { signal }))
  const orders = useOrderLookup(list.rows?.map((a) => a.order_id) ?? [])

  const set = (key: string, value: string) =>
    setParams(
      (prev) => {
        const n = new URLSearchParams(prev)
        if (value) n.set(key, value)
        else n.delete(key)
        return n
      },
      { replace: true },
    )

  const columns: Column<Assessment>[] = [
    {
      id: 'order',
      header: 'Order',
      cell: (a) => <OrderCell orderId={a.order_id} order={orders.get(a.order_id)} loading={orders.loading} link={false} />,
    },
    {
      id: 'score',
      header: 'Score',
      accessor: (a) => a.score,
      sortable: true,
      cell: (a) => <ScoreChip score={a.score} low={low} high={high} />,
      width: 120,
    },
    {
      id: 'decision',
      header: 'Decision',
      cell: (a) => (
        <span className="flex flex-col items-start gap-1">
          <DecisionBadge decision={a.decision} />
          {a.override_decision ? (
            <Tooltip content={a.override_reason ? `Overridden: ${a.override_reason}` : 'Overridden by a teammate'}>
              <span
                tabIndex={0}
                className="inline-flex items-center gap-1 rounded-xs text-2xs text-fg-subtle outline-none focus-visible:ring-2 focus-visible:ring-[var(--shield-ink)]"
              >
                <PenLine className="size-3" aria-hidden="true" />
                Overridden to {a.override_decision === 'cancel' ? 'cancel' : DECISION[a.override_decision].label.toLowerCase()}
              </span>
            </Tooltip>
          ) : a.decision_basis !== 'score' ? (
            <span className="text-2xs text-fg-subtle">{BASIS[a.decision_basis]}</span>
          ) : null}
        </span>
      ),
    },
    {
      id: 'reasons',
      header: 'Reasons',
      cell: (a) =>
        a.reasons.length ? (
          <span className="flex max-w-[22rem] flex-wrap gap-1">
            {a.reasons.map((r, i) => {
              const Icon = REASON[r.code]?.icon
              return (
                <Badge key={`${r.code}-${i}`} tone="neutral" icon={Icon ? <Icon aria-hidden="true" /> : undefined} title={`${r.code}: ${r.detail}`}>
                  {reasonLabel(r.code)}
                  {r.points !== 0 ? <span className="tabular-nums text-fg">{signedPoints(r.points)}</span> : null}
                </Badge>
              )
            })}
          </span>
        ) : (
          <span className="text-xs text-fg-subtle">History only</span>
        ),
      hideOnMobile: true,
    },
    {
      id: 'amount',
      header: 'Amount',
      align: 'right',
      accessor: (a) => a.amount_minor,
      sortable: true,
      cell: (a) => <Money minor={a.amount_minor} currency={a.currency} fraction="auto" />,
    },
    {
      id: 'confidence',
      header: 'History',
      align: 'right',
      accessor: (a) => a.confidence,
      sortable: true,
      hideOnMobile: true,
      cell: (a) => (
        <span className="flex flex-col items-end">
          <span className="tabular-nums">{pct(a.confidence, 0)}</span>
          <span className="text-2xs text-fg-subtle">{confidenceWord(a.confidence)}</span>
        </span>
      ),
    },
    {
      id: 'at',
      header: 'Scored',
      accessor: (a) => new Date(a.created_at),
      sortable: true,
      hideOnMobile: true,
      cell: (a) => (
        <span className="flex flex-col">
          <DateTime value={a.created_at} className="text-sm" />
          <span className="text-2xs text-fg-subtle">{TRIGGER[a.trigger] ?? a.trigger}</span>
        </span>
      ),
    },
  ]

  return (
    <ShieldPage
      title="Assessments"
      description="Every score shield gave, with the reasons behind it. Open one to see the full breakdown or to change what happens to the order."
      actions={
        <Link to="/shield/simulate" className={buttonClass({ variant: 'secondary' })}>
          <FlaskConical className="size-4" aria-hidden="true" />
          What-if score
        </Link>
      }
    >
      <FilterBar
        aside={
          filtered ? (
            <Button size="sm" variant="ghost" icon={<X />} onClick={() => setParams(new URLSearchParams(), { replace: true })}>
              Clear filters
            </Button>
          ) : null
        }
      >
        <Field label="Decision" className="w-40">
          <Select
            size="sm"
            value={filter.decision ?? ''}
            onChange={(e) => set('decision', e.target.value)}
            placeholder="All decisions"
            options={DECISIONS.map((d) => ({ value: d, label: DECISION[d].label }))}
          />
        </Field>
        <Field label="Decided" className="w-44">
          <Select
            size="sm"
            value={filter.basis ?? ''}
            onChange={(e) => set('basis', e.target.value)}
            placeholder="Any way"
            options={(Object.keys(BASIS) as DecisionBasis[]).map((b) => ({ value: b, label: BASIS[b].charAt(0).toUpperCase() + BASIS[b].slice(1) }))}
          />
        </Field>
        <Field label="Score from" className="w-24">
          <Input
            size="sm"
            type="number"
            inputMode="numeric"
            min={0}
            max={100}
            value={params.get('min') ?? ''}
            onChange={(e) => set('min', e.target.value)}
            placeholder="0"
          />
        </Field>
        <Field label="to" className="w-24">
          <Input
            size="sm"
            type="number"
            inputMode="numeric"
            min={0}
            max={100}
            value={params.get('max') ?? ''}
            onChange={(e) => set('max', e.target.value)}
            placeholder="100"
          />
        </Field>
        <Field label="From day" className="w-40">
          <Input size="sm" type="date" value={filter.from ?? ''} onChange={(e) => set('from', e.target.value)} />
        </Field>
        <Field label="To day" className="w-40">
          <Input size="sm" type="date" value={filter.to ?? ''} onChange={(e) => set('to', e.target.value)} />
        </Field>
      </FilterBar>

      {list.error ? <ProblemNotice error={list.error} title="Assessments did not load" onRetry={() => void list.refetch()} /> : null}

      <DataTable
        caption="Risk assessments"
        columns={columns}
        rows={list.error ? [] : list.rows}
        loading={list.isPending}
        getRowId={(a) => a.id}
        onRowClick={(a) => navigate(`/shield/assessments/${a.id}`)}
        hasMore={list.hasNextPage}
        onLoadMore={() => void list.fetchNextPage()}
        loadingMore={list.isFetchingNextPage}
        empty={
          filtered ? (
            <EmptyState
              size="sm"
              title="No assessment matches these filters"
              description="Widen the score range or the days, or clear the filters."
              action={
                <Button size="sm" onClick={() => setParams(new URLSearchParams(), { replace: true })}>
                  Clear filters
                </Button>
              }
            />
          ) : (
            <EmptyState
              size="sm"
              title="No order has been scored yet"
              description="Shield scores every cash-on-delivery order when it is confirmed. Try the what-if score to see how it works."
              action={
                <Link to="/shield/simulate" className={buttonClass({ variant: 'primary', size: 'sm' })}>
                  Open what-if score
                </Link>
              }
            />
          )
        }
      />
      <p className="text-xs text-fg-subtle">
        Times are Dhaka time. Scores below {low} ship automatically, {low} to {high - 1} get a confirmation call, {high} and above ask for an advance delivery
        charge.
      </p>
    </ShieldPage>
  )
}
