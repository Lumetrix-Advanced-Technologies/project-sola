import { Fragment, type ReactNode } from 'react'
import { ArrowRight } from 'lucide-react'
import type { AssessmentInputs, Decision, DecisionBasis, Reason } from '@owletly/sdk/modules/shield'
import { Money, cn } from '@owletly/ui'
import { BASIS, DECISION, REASON, channelLabel } from '../lib/labels'
import { evidence, pct, signedPoints } from '../lib/format'
import { bands, basisNote, breakdown, clamp100, confidenceWord, evidenceOf } from '../lib/score'
import { BAND_FILL } from './bits'

/**
 * The score ruler: 0–100 with the tenant's three bands named in words, the evidence-only base as a ring,
 * each reason as a step along the lane above the track, and the final score as the filled dot. The dot
 * glides when the score changes (what-if simulator); reduced motion snaps it.
 */
export function ScoreRuler({
  probability,
  reasons,
  score,
  decision,
  low,
  high,
  className,
}: {
  probability: number
  reasons: Reason[]
  score: number
  decision: Decision
  low: number
  high: number
  className?: string
}) {
  const b = breakdown(probability, reasons, score)
  const lanes = b.steps.length
  const laneH = 14
  const top = 28 + lanes * laneH
  const summary = `Score ${score} of 100: ${DECISION[decision].label}. Evidence alone gives ${b.base.toFixed(1)}${
    b.steps.length ? `; ${b.steps.map((s) => `${REASON[s.reason.code]?.label ?? s.reason.code} ${signedPoints(s.points)}`).join(', ')}` : ''
  }. Bands: auto-approve below ${low}, voice confirm ${low} to ${high - 1}, advance fee ${high} and above.`
  return (
    <figure className={cn('m-0 select-none', className)} aria-label={summary} role="img">
      <div className="relative" style={{ height: top + 34 }}>
        {/* band names */}
        {bands(low, high).map((band) => {
          const active = band.decision === decision
          return (
            <span
              key={band.decision}
              className={cn('absolute top-0 truncate px-1 text-xs', active ? 'font-medium text-fg' : 'text-fg-subtle')}
              style={{ left: `${band.from}%`, width: `${band.to - band.from}%`, textAlign: band.decision === 'advance_fee' ? 'right' : 'left' }}
            >
              {DECISION[band.decision].label}
            </span>
          )
        })}
        {/* reason steps, one lane each, read top-down in the order they apply */}
        {b.steps.map((s, i) => {
          const a = clamp100(Math.min(s.start, s.end))
          const z = clamp100(Math.max(s.start, s.end))
          const up = s.points > 0
          return (
            <div
              key={`${s.reason.code}-${i}`}
              className="absolute flex items-center"
              style={{ top: 20 + i * laneH, left: `${a}%`, width: `${Math.max(z - a, 0.6)}%`, height: laneH }}
            >
              <span className={cn('h-0.5 w-full rounded-full', up ? 'bg-fg-muted' : 'bg-fg-faint')} />
              <span
                aria-hidden="true"
                className={cn(
                  'absolute size-0 border-y-[4px] border-y-transparent',
                  up ? '-right-1 border-l-[5px] border-l-fg-muted' : '-left-1 border-r-[5px] border-r-fg-faint',
                )}
              />
              <span className={cn('absolute whitespace-nowrap text-2xs font-medium tabular-nums text-fg-muted', up ? 'left-full ml-2' : 'right-full mr-2')}>
                {signedPoints(s.points)}
              </span>
            </div>
          )
        })}
        {/* track */}
        <div className="absolute inset-x-0 flex h-2.5 gap-0.5" style={{ top }}>
          {bands(low, high).map((band) => (
            <span
              key={band.decision}
              className="h-full first:rounded-l-full last:rounded-r-full"
              style={{ width: `${band.to - band.from}%`, background: BAND_FILL[band.decision] }}
            />
          ))}
        </div>
        {/* base ring */}
        <span
          aria-hidden="true"
          className="absolute size-3 -translate-x-1/2 rounded-full border-2 border-fg-muted bg-surface"
          style={{ left: `${clamp100(b.base)}%`, top: top - 1 }}
        />
        {/* score dot */}
        <span
          aria-hidden="true"
          className="absolute size-4 -translate-x-1/2 rounded-full bg-[var(--shield-ink)] ring-2 ring-surface transition-[left] duration-500 ease-enter motion-reduce:transition-none"
          style={{ left: `${clamp100(score)}%`, top: top - 3 }}
        />
        {/* ticks */}
        {[0, low, high, 100].map((t) => (
          <span
            key={t}
            className="absolute text-2xs tabular-nums text-fg-subtle"
            style={{ top: top + 16, left: `${t}%`, transform: t === 0 ? 'none' : t === 100 ? 'translateX(-100%)' : 'translateX(-50%)' }}
          >
            {t}
          </span>
        ))}
      </div>
      <figcaption className="mt-1 flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-fg-subtle">
        <span className="inline-flex items-center gap-1.5">
          <span aria-hidden="true" className="size-2.5 rounded-full border-2 border-fg-muted bg-surface" />
          Evidence alone {b.base.toFixed(1)}
        </span>
        <span className="inline-flex items-center gap-1.5">
          <span aria-hidden="true" className="size-2.5 rounded-full bg-[var(--shield-ink)]" />
          Score {score}
        </span>
      </figcaption>
    </figure>
  )
}

/** Base → reasons → score as a ledger, with the decision and why. */
export function ScoreLedger({
  probability,
  reasons,
  score,
  decision,
  basis,
  low,
  high,
}: {
  probability: number
  reasons: Reason[]
  score: number
  decision: Decision
  basis: DecisionBasis
  low: number
  high: number
}) {
  const b = breakdown(probability, reasons, score)
  const note = basisNote(basis, decision, score, low, high)
  return (
    <div className="overflow-hidden rounded-lg border border-line">
      <table className="w-full text-sm">
        <caption className="sr-only">How the score was built</caption>
        <thead className="bg-surface-2/60 text-xs text-fg-subtle">
          <tr>
            <th scope="col" className="px-3 py-2 text-left font-medium">
              Step
            </th>
            <th scope="col" className="w-20 px-3 py-2 text-right font-medium">
              Points
            </th>
            <th scope="col" className="w-20 px-3 py-2 text-right font-medium">
              Running
            </th>
          </tr>
        </thead>
        <tbody>
          <tr className="border-t border-line">
            <th scope="row" className="px-3 py-2.5 text-left font-normal">
              <span className="font-medium text-fg">Refusal probability from history</span>
              <span className="block text-xs text-fg-subtle">{pct(probability)} chance this parcel comes back, from the evidence below</span>
            </th>
            <td className="px-3 py-2.5 text-right tabular-nums text-fg-muted">{b.base.toFixed(1)}</td>
            <td className="px-3 py-2.5 text-right tabular-nums text-fg">{b.base.toFixed(1)}</td>
          </tr>
          {b.steps.map((s, i) => {
            const r = REASON[s.reason.code]
            const Icon = r?.icon
            return (
              <tr key={`${s.reason.code}-${i}`} className="border-t border-line">
                <th scope="row" className="px-3 py-2.5 text-left font-normal">
                  <span className="flex items-center gap-1.5 font-medium text-fg">
                    {Icon ? <Icon className="size-3.5 text-fg-muted" aria-hidden="true" strokeWidth={1.75} /> : null}
                    {r?.label ?? s.reason.code}
                    <span className="sr-only"> ({s.reason.code})</span>
                  </span>
                  <span className="block text-xs text-fg-subtle">
                    <span className="font-mono">{s.reason.code}</span>: {s.reason.detail}
                  </span>
                </th>
                <td className="px-3 py-2.5 text-right font-medium tabular-nums text-fg">{signedPoints(s.points)}</td>
                <td className="px-3 py-2.5 text-right tabular-nums text-fg">{s.end.toFixed(1)}</td>
              </tr>
            )
          })}
          {b.informational.map((r, i) => {
            const meta = REASON[r.code]
            const Icon = meta?.icon
            return (
              <tr key={`info-${r.code}-${i}`} className="border-t border-line">
                <th scope="row" className="px-3 py-2.5 text-left font-normal">
                  <span className="flex items-center gap-1.5 text-fg-muted">
                    {Icon ? <Icon className="size-3.5" aria-hidden="true" strokeWidth={1.75} /> : null}
                    {meta?.label ?? r.code}
                  </span>
                  <span className="block text-xs text-fg-subtle">
                    <span className="font-mono">{r.code}</span>: {r.detail}
                  </span>
                </th>
                <td className="px-3 py-2.5 text-right tabular-nums text-fg-subtle">0</td>
                <td className="px-3 py-2.5 text-right tabular-nums text-fg-subtle">{b.raw.toFixed(1)}</td>
              </tr>
            )
          })}
          <tr className="border-t border-line-strong bg-surface-2/40">
            <th scope="row" className="px-3 py-2.5 text-left font-normal">
              <span className="font-medium text-fg">Score</span>
              <span className="block text-xs text-fg-subtle">
                {b.clamped ? `${b.raw.toFixed(1)}, kept within 0–100` : `${b.raw.toFixed(1)} rounded to a whole number`}
              </span>
            </th>
            <td />
            <td className="px-3 py-2.5 text-right text-md font-semibold tabular-nums text-fg">{score}</td>
          </tr>
          <tr className="border-t border-line">
            <th scope="row" className="px-3 py-2.5 text-left font-normal">
              <span className="font-medium text-fg">{DECISION[decision].label}</span>
              <span className="block text-xs text-fg-subtle">
                {note ?? `Score ${score}: auto-approve below ${low}, voice confirm below ${high}, advance fee from ${high}.`}
              </span>
            </th>
            <td colSpan={2} className="px-3 py-2.5 text-right text-xs text-fg-subtle">
              {BASIS[basis]}
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  )
}

/** Where the base probability came from: each evidence source, the prior and the formula with numbers. */
export function EvidenceTable({ inputs, probability }: { inputs: AssessmentInputs | null | undefined; probability: number }) {
  const ev = evidenceOf(inputs)
  return (
    <div className="flex flex-col gap-3">
      <div className="owletly-scroll relative overflow-x-auto rounded-lg border border-line">
        <table className="w-full min-w-[520px] text-sm">
          <caption className="sr-only">Delivery history behind the refusal probability</caption>
          <thead className="bg-surface-2/60 text-xs text-fg-subtle">
            <tr>
              <th scope="col" className="px-3 py-2 text-left font-medium">
                Source
              </th>
              <th scope="col" className="px-3 py-2 text-right font-medium">
                Delivered
              </th>
              <th scope="col" className="px-3 py-2 text-right font-medium">
                Refused or returned
              </th>
              <th scope="col" className="px-3 py-2 text-left font-medium">
                Note
              </th>
            </tr>
          </thead>
          <tbody>
            {ev.rows.map((r) => (
              <tr key={r.id} className="border-t border-line">
                <th scope="row" className="px-3 py-2 text-left font-medium text-fg">
                  {r.label}
                </th>
                <td className="px-3 py-2 text-right tabular-nums">{evidence(r.delivered)}</td>
                <td className="px-3 py-2 text-right tabular-nums">{evidence(r.refused)}</td>
                <td className="px-3 py-2 text-xs text-fg-subtle">{r.note}</td>
              </tr>
            ))}
            <tr className="border-t border-line-strong bg-surface-2/40">
              <th scope="row" className="px-3 py-2 text-left font-medium text-fg">
                Weighted total
              </th>
              <td className="px-3 py-2 text-right font-medium tabular-nums">D = {evidence(ev.D)}</td>
              <td className="px-3 py-2 text-right font-medium tabular-nums">R = {evidence(ev.R)}</td>
              <td className="px-3 py-2 text-xs text-fg-subtle">{confidenceWord(ev.confidence)}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <div className="rounded-lg bg-surface-2/60 px-4 py-3 text-sm">
        <p className="text-fg-muted">
          Starting belief before any history: {pct(ev.prior)} of COD parcels come back, worth {evidence(ev.k)} orders of evidence (α = {evidence(ev.alpha)}, β ={' '}
          {evidence(ev.beta)}).
        </p>
        <p className="mt-2 flex flex-wrap items-center gap-x-2 gap-y-1 font-mono text-xs text-fg">
          <span>p = (R + α) / (D + R + α + β)</span>
          <ArrowRight className="size-3 text-fg-subtle" aria-label="equals" />
          <span>
            ({evidence(ev.R)} + {evidence(ev.alpha)}) / ({evidence(ev.D)} + {evidence(ev.R)} + {evidence(ev.k)})
          </span>
          <ArrowRight className="size-3 text-fg-subtle" aria-label="equals" />
          <span className="font-semibold">{pct(probability, 2)}</span>
        </p>
      </div>
    </div>
  )
}

/** The order facts the model saw (snapshot), in words. */
export function OrderInputs({ inputs, currency }: { inputs: AssessmentInputs | null | undefined; currency: string }) {
  const o = inputs?.order
  const addr = o?.address
  const vel = inputs?.velocity
  const rows: { label: string; value: ReactNode }[] = [
    { label: 'Amount scored', value: o ? <Money minor={o.amount_minor} currency={o.currency || currency} fraction="auto" /> : '—' },
    { label: 'Prepaid', value: o ? (o.prepaid ? 'Yes, fully prepaid' : 'No, cash on delivery') : '—' },
    { label: 'First order with you', value: o ? (o.first_order ? 'Yes' : 'No') : '—' },
    {
      label: 'Address quality',
      value: o ? (
        <span>
          {o.address_quality.toFixed(2)}
          <span className="text-fg-subtle">
            {' '}
            ({o.address_parser || 'parser'}
            {addr?.district ? `, ${addr.district}${addr.district_source && addr.district_source !== 'field' ? ` via ${addr.district_source}` : ''}` : ''}
            {addr
              ? `; ${[addr.upazila_resolved && 'area found', addr.street_detail && 'street detail', addr.landmark && 'landmark'].filter(Boolean).join(', ') || 'little detail'}`
              : ''}
            )
          </span>
        </span>
      ) : (
        '—'
      ),
    },
    { label: 'Channel', value: channelLabel(o?.channel) },
    {
      label: 'Orders in 24 h',
      value: vel ? `${vel.own} with you, ${vel.network} at other shops` : inputs ? String(inputs.velocity_24h) : '—',
    },
    { label: 'Verified reports', value: inputs ? String(inputs.blacklist_reports) : '—' },
  ]
  return (
    <dl className="grid gap-x-8 gap-y-2.5 text-sm sm:grid-cols-2">
      {rows.map((r) => (
        <Fragment key={r.label}>
          <div className="grid grid-cols-[minmax(120px,44%)_1fr] items-baseline gap-3">
            <dt className="text-fg-subtle">{r.label}</dt>
            <dd className="min-w-0 text-fg">{r.value}</dd>
          </div>
        </Fragment>
      ))}
    </dl>
  )
}
