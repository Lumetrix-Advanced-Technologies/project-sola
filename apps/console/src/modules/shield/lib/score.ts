import type { AssessmentInputs, Decision, DecisionBasis, Reason } from '@owletly/sdk/modules/shield'

/**
 * Pure helpers that turn an SRS-2 assessment into an explanation (kb/architecture/fraud-scoring.md §5):
 *
 *   D = Dnet_w + Dc + local_weight·Dl     R = Rnet_w + Rc + local_weight·Rl
 *   p = (R + α) / (D + R + α + β)         Base = 100·p
 *   raw = Base + Σ reason points          score = clamp(round(raw), 0, 100)
 *
 * Nothing here re-scores: the server's numbers are shown, and these helpers only lay them out.
 */

export interface Band {
  decision: Decision
  from: number
  to: number
}

export const DEFAULT_THRESHOLDS = { low: 30, high: 70 } as const

/** The three score bands on 0–100 for the tenant's thresholds. */
export function bands(low: number = DEFAULT_THRESHOLDS.low, high: number = DEFAULT_THRESHOLDS.high): Band[] {
  return [
    { decision: 'auto_approve', from: 0, to: low },
    { decision: 'voice_confirm', from: low, to: high },
    { decision: 'advance_fee', from: high, to: 100 },
  ]
}

/** Decision the score alone would give (before the policy floor and the reports rule). */
export function decisionForScore(score: number, low: number = DEFAULT_THRESHOLDS.low, high: number = DEFAULT_THRESHOLDS.high): Decision {
  return score < low ? 'auto_approve' : score < high ? 'voice_confirm' : 'advance_fee'
}

export interface Step {
  /** Position before and after this step on the 0–100 ruler (unclamped). */
  start: number
  end: number
  points: number
  reason: Reason
}

export interface Breakdown {
  base: number
  steps: Step[]
  /** Base + Σ points, before rounding and clamping. */
  raw: number
  score: number
  /** True when rounding/clamping moved the score (raw outside 0–100, or a fraction). */
  adjusted: boolean
  /** True when raw fell outside 0–100 and was clamped. */
  clamped: boolean
  /** The reasons carrying points (informational 0-point reasons are listed apart). */
  scored: Reason[]
  informational: Reason[]
}

function finite(n: unknown, fallback = 0): number {
  return typeof n === 'number' && Number.isFinite(n) ? n : fallback
}

/** Lay out base → each reason → score. `probability` is the posterior p (0–1). */
export function breakdown(probability: number, reasons: Reason[], score: number): Breakdown {
  const base = finite(probability) * 100
  const scored = reasons.filter((r) => r.points !== 0)
  const informational = reasons.filter((r) => r.points === 0)
  let at = base
  const steps: Step[] = scored.map((reason) => {
    const start = at
    at += reason.points
    return { start, end: at, points: reason.points, reason }
  })
  const raw = at
  const clamped = raw < 0 || raw > 100
  return { base, steps, raw, score, adjusted: Math.abs(raw - score) >= 0.5 || clamped, clamped, scored, informational }
}

export interface EvidenceRow {
  id: 'network' | 'courier' | 'local'
  label: string
  delivered: number
  refused: number
  /** Multiplier applied to this source in D and R. */
  weight: number
  note: string
}

export interface Evidence {
  rows: EvidenceRow[]
  D: number
  R: number
  alpha: number
  beta: number
  /** Prior refusal rate μ0 = α / (α + β). */
  prior: number
  /** Prior strength k = α + β. */
  k: number
  p: number
  newCustomer: boolean
  /** (D + R) / (D + R + k), recomputed for display. */
  confidence: number
}

/** The evidence table of an assessment's input snapshot. Missing pieces read as zero. */
export function evidenceOf(inputs: AssessmentInputs | null | undefined): Evidence {
  const net = inputs?.network
  const cour = inputs?.courier
  const loc = inputs?.local
  const der = inputs?.derived
  const dnet = finite(net?.dnet_w)
  const rnet = finite(net?.rnet_w)
  const dc = finite(cour?.dc)
  const rc = finite(cour?.rc)
  const dl = finite(loc?.dl)
  const rl = finite(loc?.rl)
  const D = finite(der?.D, dnet + dc + 1.5 * dl)
  const R = finite(der?.R, rnet + rc + 1.5 * rl)
  // local_weight is a setting (default 1.5); recover it from the snapshot when the shop has history
  let weight = 1.5
  if (dl + rl > 0) {
    const w = (D + R - dnet - rnet - dc - rc) / (dl + rl)
    if (Number.isFinite(w) && w > 0) weight = Math.round(w * 100) / 100
  }
  const alpha = finite(der?.alpha, 1.08)
  const beta = finite(der?.beta, 4.92)
  const k = alpha + beta
  const p = (R + alpha) / (D + R + alpha + beta)
  const kOther = finite(net?.k_other_merchants)
  const providers = Object.entries(cour?.providers ?? {})
  const failed = providers.filter(([, v]) => v?.error).map(([name]) => name)
  const netNote =
    net?.participation === false
      ? 'Your workspace does not share with the Owletly network, so it receives nothing.'
      : net?.suppressed
        ? 'Hidden: fewer shops than the privacy minimum.'
        : kOther > 0
          ? `${kOther} other ${kOther === 1 ? 'shop' : 'shops'}, recent orders count more`
          : 'No other shop has seen this number.'
  const courNote = providers.length
    ? `${providers.length} ${providers.length === 1 ? 'courier' : 'couriers'} asked${failed.length ? `; ${failed.join(', ')} did not answer` : ''}`
    : 'No courier history requested.'
  return {
    rows: [
      { id: 'network', label: 'Owletly network', delivered: dnet, refused: rnet, weight: 1, note: netNote },
      { id: 'courier', label: 'Courier history', delivered: dc, refused: rc, weight: 1, note: courNote },
      { id: 'local', label: 'Your shop', delivered: dl, refused: rl, weight, note: `Your own outcomes count ${weight}×` },
    ],
    D,
    R,
    alpha,
    beta,
    prior: alpha / k,
    k,
    p,
    newCustomer: Boolean(der?.new_customer),
    confidence: D + R > 0 ? (D + R) / (D + R + k) : 0,
  }
}

/** Plain words for a confidence value (0–1). */
export function confidenceWord(c: number): string {
  if (c <= 0) return 'No history'
  if (c < 0.35) return 'Little history'
  if (c < 0.7) return 'Some history'
  return 'Strong history'
}

/** Why the decision differs from the score band, if it does. */
export function basisNote(basis: DecisionBasis, decision: Decision, score: number, low: number, high: number): string | null {
  if (basis === 'score') return null
  const byScore = decisionForScore(score, low, high)
  if (basis === 'prepaid') return 'Prepaid: scoring is skipped and the order is approved.'
  if (basis === 'new_customer_policy') return byScore === decision ? null : 'Raised by your new-customer policy (the score alone was lower).'
  if (basis === 'blacklist_rule') return 'Raised to advance fee: two or more verified reports from other shops.'
  return null
}

/** Clamp to the ruler. */
export function clamp100(n: number): number {
  return Math.max(0, Math.min(100, n))
}
