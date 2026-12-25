import type { ReactNode } from 'react'
import { useOwletlyQuery } from '@owletly/sdk/react'
import {
  calibrationVerdict,
  shield,
  shieldKeys,
  type CalibrationBin,
  type CalibrationGroup,
  type CalibrationReport,
  type CalibrationVerdict,
} from '@owletly/sdk/modules/shield'
import { Badge, Card, CardBody, CardHeader, DateTime, Skeleton, StatTile } from '@owletly/ui'
import { ShieldPage } from '../components/ShieldPage'
import { WorkspaceFiguresNotice, useWorkspaceFigures } from '../components/WorkspaceFigures'
import { ProblemNotice } from '../lib/problem'
import { DECISION } from '../lib/labels'
import { count, pct } from '../lib/format'

/**
 * Calibration (public beta D6; kb/architecture/fraud-scoring.md §9): how well the refusal risk Order risk gave your
 * cash-on-delivery orders matched what came back. A daily snapshot labels every order that finished in the last 90
 * days with the last score before it finished; prepaid orders are left out. The Brier skill compares the risk with
 * always guessing your shop's own refusal rate: above 0 the risk is the better guess. Nothing here names a customer.
 */

const VERDICT: Record<CalibrationVerdict, { label: string; tone: 'ok' | 'down' | 'neutral'; text: string }> = {
  none: { label: 'No outcomes yet', tone: 'neutral', text: 'No cash-on-delivery order has come back delivered or refused in the window yet.' },
  gathering: {
    label: 'Gathering outcomes',
    tone: 'neutral',
    text: 'The figures are shown, but there are not enough finished orders yet to judge the score or to change its settings on them.',
  },
  skilled: { label: 'Better than guessing', tone: 'ok', text: 'The risk Order risk gives predicts refusals better than your shop’s average refusal rate does.' },
  unskilled: {
    label: 'No better than guessing',
    tone: 'down',
    text: 'The risk does not predict refusals better than your average refusal rate. Ask Owletly support before changing the score settings.',
  },
}

/** A metric to three decimals; '—' when undefined. */
export function metric(v: number | null | undefined): string {
  return v === null || v === undefined ? '—' : v.toFixed(3)
}

/** The reliability bin's range in percent ("10–20 %"). */
export function binRange(b: Pick<CalibrationBin, 'lower' | 'upper'>): string {
  return `${Math.round(b.lower * 100)}–${Math.round(b.upper * 100)} %`
}

function decisionLabel(key: string): string {
  return (DECISION as Record<string, { label: string }>)[key]?.label ?? key
}

function Meter({ value, label }: { value: number | null; label: string }) {
  if (value === null) return <span className="text-fg-faint">—</span>
  return (
    <span className="flex items-center gap-2">
      <span className="h-1.5 w-20 overflow-hidden rounded-full bg-line" aria-hidden="true">
        <span className="block h-full rounded-full bg-[var(--shield-mark)]" style={{ width: `${Math.min(100, value * 100)}%` }} />
      </span>
      <span className="tabular-nums" aria-label={label}>
        {pct(value)}
      </span>
    </span>
  )
}

function Table({ caption, head, rows }: { caption: string; head: string[]; rows: ReactNode[][] }) {
  return (
    <div className="relative overflow-x-auto">
      <table className="w-full text-sm">
        <caption className="sr-only">{caption}</caption>
        <thead>
          <tr className="border-b border-line text-left text-xs text-fg-subtle">
            {head.map((h, i) => (
              <th key={h} scope="col" className={i === 0 ? 'px-4 py-2 font-medium' : 'px-4 py-2 text-right font-medium'}>
                {h}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((r, i) => (
            <tr key={i} className="border-b border-line last:border-0">
              {r.map((c, j) => (
                <td key={j} className={j === 0 ? 'px-4 py-2 text-fg' : 'px-4 py-2 text-right tabular-nums text-fg-muted'}>
                  {c}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

function groupRows(gs: CalibrationGroup[], name: (k: string) => string): ReactNode[][] {
  return gs.map((g) => [name(g.key), count(g.labelled), pct(g.mean_p), pct(g.observed), metric(g.brier)])
}

function Report({ r }: { r: CalibrationReport }) {
  const v = VERDICT[calibrationVerdict(r)]
  const bins = r.bins.filter((b) => b.labelled > 0)
  return (
    <>
      <Card>
        <CardBody className="flex flex-wrap items-start justify-between gap-3">
          <div className="max-w-2xl">
            <Badge tone={v.tone}>{v.label}</Badge>
            <p className="mt-2 text-sm text-fg-muted">{v.text}</p>
          </div>
          <p className="text-xs text-fg-subtle">
            Orders that finished <DateTime value={r.window_start} format="date" /> to <DateTime value={r.window_end} format="date" />; computed{' '}
            <DateTime value={r.computed_at} format="relative" />
          </p>
        </CardBody>
      </Card>
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 min-[85rem]:grid-cols-4">
        <StatTile label="Finished orders" value={count(r.labelled)} hint={`ready from ${count(r.min_labels)}`} />
        <StatTile label="Came back" value={pct(r.base_rate)} hint={`predicted ${pct(r.mean_p)}`} />
        <StatTile label="Brier skill" value={metric(r.brier_skill)} hint={`Brier ${metric(r.brier)} vs ${metric(r.reference)}`} />
        <StatTile label="Ranking (ROC-AUC)" value={metric(r.auc)} hint={`calibration error ${metric(r.ece)}`} />
      </div>
      <Card>
        <CardHeader
          title="Predicted risk against what came back"
          description="Orders grouped by the refusal risk they were given. In a well-calibrated score the two columns match; the range is where the true rate lies with 95 % confidence."
        />
        <Table
          caption="Reliability: predicted risk against the share that came back"
          head={['Risk given', 'Orders', 'Predicted', 'Came back', '95 % range']}
          rows={bins.map((b) => [
            binRange(b),
            count(b.labelled),
            <Meter key="p" value={b.mean_p} label="predicted" />,
            <Meter key="o" value={b.observed} label="came back" />,
            b.low !== null && b.high !== null ? `${pct(b.low)}–${pct(b.high)}` : '—',
          ])}
        />
      </Card>
      <div className="grid grid-cols-1 gap-6 min-[85rem]:grid-cols-2">
        <Card>
          <CardHeader title="By decision" description="Orders asked for a call or an advance are often cancelled before they finish, so read each band on its own." />
          <Table caption="By decision" head={['Decision', 'Orders', 'Predicted', 'Came back', 'Brier']} rows={groupRows(r.bands, decisionLabel)} />
        </Card>
        <Card>
          <CardHeader title="By score version" description="srs-2.1 adds the device signal (One device, many numbers) where Owletly switched it on." />
          <Table caption="By score version" head={['Version', 'Orders', 'Predicted', 'Came back', 'Brier']} rows={groupRows(r.models, (k) => k)} />
        </Card>
      </div>
    </>
  )
}

export function Component() {
  // the whole workspace's outcomes: refused to a branch-scoped member (BUG-1502), who is not asked for them
  const figures = useWorkspaceFigures()
  const q = useOwletlyQuery(shieldKeys.calibration(), (c, { signal }) => shield.calibration(c, { history: 30 }, { signal }), {
    enabled: figures.allowed,
  })
  return (
    <ShieldPage
      title="Calibration"
      description="How well the refusal risk Order risk gives matched what came back, from a daily snapshot of the last 90 days of finished cash-on-delivery orders."
    >
      {figures.ready && !figures.allowed ? (
        <WorkspaceFiguresNotice what="The calibration figures" />
      ) : (
        <>
          {q.error ? <ProblemNotice error={q.error} title="The calibration did not load" onRetry={() => void q.refetch()} /> : null}
          {q.isPending ? (
            <Skeleton className="h-40" />
          ) : q.data && q.data.latest ? (
            <Report r={q.data.latest} />
          ) : q.data ? (
            <Card>
              <CardBody>
                <p className="text-sm text-fg-muted">No snapshot yet. Owletly computes one every day once an order has come back delivered or refused.</p>
              </CardBody>
            </Card>
          ) : null}
        </>
      )}
    </ShieldPage>
  )
}
