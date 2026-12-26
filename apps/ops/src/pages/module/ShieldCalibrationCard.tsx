import { ops, opsKeys, type CalibrationSpread, type NetworkCalibration } from '@owletly/sdk/modules/ops'
import { calibrationVerdict, type CalibrationGroup, type CalibrationReport, type CalibrationVerdict } from '@owletly/sdk/modules/shield'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, Card, CardBody, CardHeader, DataTable, DateTime, KeyValue, Skeleton, type Column } from '@owletly/ui'
import { ProblemNotice } from '../../components/QueryState'
import { count } from '../../lib/format'

/**
 * shield's calibration across the network (public beta D6; kb/architecture/fraud-scoring.md §9): every workspace's
 * latest daily snapshot added up, per decision band and per model version, and the workspaces counted by verdict. No
 * workspace is named here: one workspace's figures are business data, read through `ops.tenantShieldCalibration` with
 * an access reason (audited). Below three workspaces with labelled orders shield suppresses the view (the sums would be
 * one workspace's own figures, or one audited read away from them) and the card says how far it is from the threshold.
 * A snapshot is ready from its `min_labels` labelled orders; no scoring weight changes, and
 * `shield.device_reuse` is not switched on, without a ready one (shield.md §9). Aggregates only: no order or customer
 * is read.
 */

const VERDICT: Record<CalibrationVerdict, { label: string; tone: 'ok' | 'degraded' | 'down' | 'neutral' }> = {
  none: { label: 'No labelled orders yet', tone: 'neutral' },
  gathering: { label: 'Gathering outcomes', tone: 'neutral' },
  skilled: { label: 'Beats the base rate', tone: 'ok' },
  unskilled: { label: 'No better than the base rate', tone: 'down' },
}

/** A probability or score to three decimals; '—' when undefined. */
export function metric(v: number | null | undefined, digits = 3): string {
  return v === null || v === undefined || Number.isNaN(v) ? '—' : v.toFixed(digits)
}

/** A share as a percentage with one decimal; '—' when undefined. */
export function share(v: number | null | undefined): string {
  return v === null || v === undefined ? '—' : `${(v * 100).toFixed(1)} %`
}

const groupColumns = (first: string): Column<CalibrationGroup>[] => [
  { id: 'key', header: first, cell: (g) => <span className="font-mono text-xs text-fg">{g.key}</span> },
  { id: 'n', header: 'Labelled', align: 'right', cell: (g) => <span className="tabular-nums">{count(g.labelled)}</span> },
  { id: 'p', header: 'Mean p', align: 'right', cell: (g) => <span className="tabular-nums">{share(g.mean_p)}</span> },
  { id: 'obs', header: 'Refused', align: 'right', cell: (g) => <span className="tabular-nums">{share(g.observed)}</span> },
  { id: 'brier', header: 'Brier', align: 'right', hideOnMobile: true, cell: (g) => <span className="tabular-nums">{metric(g.brier)}</span> },
]

/** The workspaces by verdict, in words ("3 beat the base rate · 1 does not · 2 gathering"). */
export function spreadText(sp: CalibrationSpread | undefined): string {
  if (!sp || sp.workspaces === 0) return 'No workspace has a snapshot.'
  const parts = [
    `${count(sp.skilled)} beat the base rate`,
    `${count(sp.unskilled)} ${sp.unskilled === 1 ? 'does' : 'do'} not`,
    `${count(sp.gathering)} gathering outcomes`,
  ]
  if (sp.none > 0) parts.push(`${count(sp.none)} without a labelled order`)
  return `${count(sp.workspaces)} with a snapshot: ${parts.join(' · ')}`
}

/** Why the network view is withheld and how far it is from showing ("1 of 3 workspaces …"). */
export function suppressedText(n: Pick<NetworkCalibration, 'contributing' | 'min_workspaces' | 'spread'>): string {
  const min = n.min_workspaces || 3
  return `Shown from ${count(min)} workspaces with labelled orders, so that no single workspace’s figures can be read here: ${count(n.contributing)} of ${count(min)} so far (${count(n.spread?.workspaces ?? 0)} with a snapshot). One workspace’s calibration is the audited workspace read.`
}

function Headline({ r, spread }: { r: CalibrationReport; spread: CalibrationSpread | undefined }) {
  return (
    <KeyValue
      items={[
        { label: 'Labelled orders', value: `${count(r.labelled)} from ${count(r.workspaces ?? 1)} workspaces (ready from ${count(r.min_labels)} each)` },
        { label: 'Workspaces', value: spreadText(spread) },
        { label: 'Refusal rate', value: `${share(r.base_rate)} observed, ${share(r.mean_p)} predicted` },
        { label: 'Brier score', value: `${metric(r.brier)} (constant predictor ${metric(r.reference)})` },
        { label: 'Brier skill', value: metric(r.brier_skill) },
        { label: 'ECE · log loss · ROC-AUC', value: `${metric(r.ece)} · ${metric(r.log_loss)} · ${metric(r.auc)}` },
        { label: 'Window', value: r.window_start ? <span><DateTime value={r.window_start} format="date" /> to <DateTime value={r.window_end} format="date" /></span> : '—' },
      ]}
    />
  )
}

export function ShieldCalibrationCard() {
  const q = useOwletlyQuery(opsKeys.shieldCalibration(), (c, { signal }) => ops.shieldCalibration(c, { signal }), { staleTime: 60_000 })
  const r = q.data?.combined ?? null
  const suppressed = q.data?.suppressed === true
  const v = suppressed ? { label: 'Too few workspaces', tone: 'neutral' as const } : VERDICT[calibrationVerdict(r)]
  return (
    <Card className="xl:col-span-2">
      <CardHeader
        title="Calibration"
        description="How well shield’s refusal probabilities matched what happened, from the daily snapshots (fraud-scoring §9). Change a scoring weight or switch shield.device_reuse on only with a ready snapshot."
        actions={q.data ? <Badge tone={v.tone}>{v.label}</Badge> : null}
      />
      {q.isPending ? (
        <CardBody>
          <Skeleton className="h-32" />
        </CardBody>
      ) : q.isError ? (
        <CardBody>
          <ProblemNotice error={q.error} onRetry={() => void q.refetch()} compact />
        </CardBody>
      ) : suppressed && q.data ? (
        <CardBody>
          <p className="text-sm text-fg-muted">{suppressedText(q.data)}</p>
        </CardBody>
      ) : !r ? (
        <CardBody>
          <p className="text-sm text-fg-muted">No snapshot yet: the daily job shield.calibration_snapshot writes one per workspace with a finished cash-on-delivery order (or run the action of the same key).</p>
        </CardBody>
      ) : (
        <>
          <CardBody>
            <Headline r={r} spread={q.data?.spread} />
          </CardBody>
          <div className="grid gap-0 border-t border-line lg:grid-cols-2">
            <DataTable columns={groupColumns('Decision')} rows={r.bands} getRowId={(g) => g.key} density="compact" empty="No decision band yet." caption="Per decision band" />
            <DataTable columns={groupColumns('Model')} rows={r.models} getRowId={(g) => g.key} density="compact" empty="No model yet." caption="Per model version" />
          </div>
        </>
      )}
    </Card>
  )
}
