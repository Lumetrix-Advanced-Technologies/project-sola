import { useMemo, useState } from 'react'
import { Link } from 'react-router'
import { CircleCheck, FlaskConical, Info, TriangleAlert } from 'lucide-react'
import type { CampaignStats, Prize } from '@owletly/sdk/modules/play'
import { Button, Checkbox, Money, OwlLoader, Select, cn } from '@owletly/ui'
import { fit, oddsOf, simulate, type SimulationResult } from '../lib/odds'
import { bp, pct } from '../lib/format'

/** "Is the draw fair?" from the plays that really happened: Pearson χ² against the configured chances. */
function RealPlaysCheck({ stats, campaignId }: { stats: CampaignStats; campaignId: string }) {
  const rows = stats.distribution.filter((r) => r.configured_bp > 0 || r.draws > 0)
  const result = useMemo(
    () =>
      fit(
        rows.map((r) => r.draws),
        rows.map((r) => r.configured_bp / 10000),
      ),
    [rows],
  )
  const needed = rows.length ? Math.ceil(5 / Math.max(1e-6, Math.min(...rows.filter((r) => r.configured_bp > 0).map((r) => r.configured_bp / 10000)))) : 0
  let tone: 'ok' | 'warn' | 'wait'
  let headline: string
  let body: string
  if (stats.plays === 0) {
    tone = 'wait'
    headline = 'No plays yet'
    body = 'Once customers play, their results are compared with the configured chances here.'
  } else if (result.tooFew) {
    tone = 'wait'
    headline = 'Too early to judge'
    body = `${stats.plays} plays so far. A fair comparison needs about ${needed.toLocaleString('en-IN')} plays (five expected wins of the rarest prize).`
  } else if (result.p < 0.001 || result.outliers.length) {
    tone = 'warn'
    headline = 'Further from the configured chances than luck explains'
    body = `χ² ${result.chi2.toFixed(1)} on ${result.df} degrees of freedom (p ${result.p < 0.0001 ? '< 0.0001' : `= ${result.p.toFixed(4)}`}). This is expected if chances, stock or the budget changed during the campaign; otherwise check the plays' audit records.`
  } else {
    tone = 'ok'
    headline = 'Consistent with the configured chances'
    body = `χ² ${result.chi2.toFixed(1)} on ${result.df} degrees of freedom, p = ${result.p.toFixed(2)}: the differences are the size luck produces.`
  }
  const Icon = tone === 'ok' ? CircleCheck : tone === 'warn' ? TriangleAlert : Info
  return (
    <div className="flex gap-3">
      <Icon className={cn('mt-0.5 size-4 shrink-0', tone === 'ok' ? 'text-ok' : tone === 'warn' ? 'text-degraded' : 'text-fg-subtle')} aria-hidden="true" />
      <div className="min-w-0 text-sm">
        <p className="font-medium text-fg">{headline}</p>
        <p className="mt-0.5 text-fg-muted">{body}</p>
        <p className="mt-1.5 text-xs text-fg-subtle">
          Every play stores its roll and candidates, so any single result can be re-derived.{' '}
          <Link to={`/play/plays?campaign=${campaignId}`} className="font-medium text-fg underline underline-offset-2">
            See the audit of each play
          </Link>
        </p>
      </div>
    </div>
  )
}

const SIZES = [1_000, 10_000, 100_000]

/**
 * Monte-Carlo check of the configuration, run in the browser with the server's draw rule. owletly-core has this as an
 * operations action (play.simulate_distribution) but does not expose it to workspaces, so the console runs the same
 * rule locally; nothing is saved.
 */
function MonteCarlo({ prizes, budgetLeft, currency }: { prizes: Prize[]; budgetLeft: number | null; currency: string }) {
  const [n, setN] = useState(10_000)
  const [limits, setLimits] = useState(false)
  const [sim, setSim] = useState<SimulationResult | null>(null)
  const [running, setRunning] = useState(false)
  const odds = useMemo(() => oddsOf(prizes, budgetLeft), [prizes, budgetLeft])
  const ordered = useMemo(() => [...prizes].sort((a, b) => a.sort_order - b.sort_order), [prizes])

  function run() {
    setRunning(true)
    // let the button show its busy state before the (synchronous, < 100 ms) run
    setTimeout(() => {
      setSim(simulate(ordered, n, { respectLimits: limits, budgetLeft }))
      setRunning(false)
    }, 16)
  }

  const played = sim ? sim.n - sim.refused : 0
  const check = sim && played > 0 && !sim.respectLimits ? fit(ordered.map((p) => sim.draws.get(p.id) ?? 0), ordered.map((p) => odds.chance.get(p.id) ?? 0)) : null
  const wins = sim ? ordered.filter((p) => p.type !== 'nothing').reduce((s, p) => s + (sim.draws.get(p.id) ?? 0), 0) : 0
  return (
    <div className="@container flex flex-col gap-3">
      <div className="flex flex-wrap items-end gap-3">
        <label className="flex flex-col gap-1 text-xs text-fg-subtle">
          Plays to simulate
          <Select value={String(n)} onChange={(e) => setN(Number(e.target.value))} options={SIZES.map((s) => ({ value: String(s), label: s.toLocaleString('en-IN') }))} className="w-32" />
        </label>
        <Checkbox
          checked={limits}
          onChange={(e) => setLimits(e.target.checked)}
          label="Use up stock and budget as it goes"
          description="Shows how the chances shift once prizes run out."
          className="pb-0.5"
        />
        <Button variant="secondary" icon={<FlaskConical />} loading={running} onClick={run} disabled={!odds.totalWeight} className="ml-auto">
          Run simulation
        </Button>
      </div>
      {!odds.totalWeight ? <p className="text-sm text-fg-subtle">No prize can come up right now, so there is nothing to simulate.</p> : null}
      {sim ? (
        <div className="flex flex-col gap-3" aria-live="polite">
          <dl className="grid grid-cols-2 gap-x-4 gap-y-2 text-sm @xl:grid-cols-4">
            <div>
              <dt className="text-xs text-fg-subtle">Win rate</dt>
              <dd className="font-medium tabular-nums text-fg">{played ? pct(wins / played) : '—'}</dd>
            </div>
            <div>
              <dt className="text-xs text-fg-subtle">Cost per play</dt>
              <dd className="font-medium text-fg">{played ? <Money minor={Math.round(sim.spent / played / 100) * 100} currency={currency} fraction="auto" /> : '—'}</dd>
            </div>
            <div>
              <dt className="text-xs text-fg-subtle">Cost of {played.toLocaleString('en-IN')} plays</dt>
              <dd className="font-medium text-fg">
                <Money minor={sim.spent} currency={currency} compact />
              </dd>
            </div>
            <div>
              <dt className="text-xs text-fg-subtle">{sim.respectLimits ? 'Refused (all used up)' : 'Within tolerance'}</dt>
              <dd className="font-medium tabular-nums text-fg">
                {sim.respectLimits ? sim.refused.toLocaleString('en-IN') : check ? (check.outliers.length ? `${check.outliers.length} prize off` : 'Every prize') : '—'}
              </dd>
            </div>
          </dl>
          <table className="w-full text-sm">
            <caption className="sr-only">Simulated share per prize against the configured chance</caption>
            <thead>
              <tr className="border-b border-line text-left text-xs text-fg-subtle">
                <th scope="col" className="py-1.5 font-normal">
                  Prize
                </th>
                <th scope="col" className="py-1.5 text-right font-normal">
                  Configured
                </th>
                <th scope="col" className="py-1.5 text-right font-normal">
                  Simulated
                </th>
                <th scope="col" className="py-1.5 text-right font-normal">
                  Draws
                </th>
              </tr>
            </thead>
            <tbody>
              {ordered.map((p, i) => {
                const d = sim.draws.get(p.id) ?? 0
                const off = check?.outliers.includes(i)
                return (
                  <tr key={p.id} className="border-b border-line last:border-0">
                    <td className="py-1.5 text-fg">{p.label}</td>
                    <td className="py-1.5 text-right tabular-nums text-fg-muted">{pct(odds.chance.get(p.id) ?? 0)}</td>
                    <td className={cn('py-1.5 text-right tabular-nums', off ? 'font-medium text-degraded' : 'text-fg')}>
                      {played ? pct(d / played) : '—'}
                      {off ? <span className="sr-only"> (outside 4 standard deviations)</span> : null}
                    </td>
                    <td className="py-1.5 text-right tabular-nums text-fg-muted">{d.toLocaleString('en-IN')}</td>
                  </tr>
                )
              })}
            </tbody>
          </table>
          <p className="text-xs text-fg-subtle">
            {sim.respectLimits
              ? sim.firstDepletionAt
                ? `The first prize ran out after ${sim.firstDepletionAt.toLocaleString('en-IN')} plays; from then on the rest became likelier.`
                : 'Nothing ran out within this run.'
              : check
                ? `χ² ${check.chi2.toFixed(1)}, p = ${check.p.toFixed(2)} against the configured chances (tolerance: 4 standard deviations per prize).`
                : ''}{' '}
            Run in your browser with the server's draw rule; nothing is saved.
          </p>
        </div>
      ) : (
        <p className="text-xs text-fg-subtle">
          Plays the campaign forward with the server's draw rule (candidates in display order, one uniform roll). Runs in your browser; nothing is
          saved and no voucher is made.
        </p>
      )}
    </div>
  )
}

export function Fairness({ stats, prizes, budgetLeft, currency, campaignId }: { stats: CampaignStats | undefined; prizes: Prize[]; budgetLeft: number | null; currency: string; campaignId: string }) {
  return (
    <div className="grid gap-6 lg:grid-cols-[minmax(0,0.9fr)_minmax(0,1.1fr)]">
      <section aria-label="Real plays" className="flex flex-col gap-2">
        <h3 className="font-display text-sm font-medium text-fg">Real plays</h3>
        {stats ? <RealPlaysCheck stats={stats} campaignId={campaignId} /> : <OwlLoader variant="inline" product="keeper" label="Loading the plays…" />}
        {stats && stats.plays > 0 ? (
          <p className="text-xs text-fg-subtle">
            Win rate {bp(stats.win_rate_bp)} over {stats.plays} plays by {stats.unique_contacts} customers.
          </p>
        ) : null}
      </section>
      <section aria-label="Simulation" className="flex flex-col gap-2 border-t border-line pt-4 lg:border-l lg:border-t-0 lg:pl-6 lg:pt-0">
        <h3 className="font-display text-sm font-medium text-fg">Test the odds</h3>
        <MonteCarlo prizes={prizes} budgetLeft={budgetLeft} currency={currency} />
      </section>
    </div>
  )
}
