import type { ExclusionReason, PrizeType } from '@owletly/sdk/modules/play'

/** The fields of a prize that decide whether and how often it comes up. */
export interface OddsPrize {
  id: string
  label: string
  type: PrizeType
  weight: number
  active: boolean
  max_awards: number | null
  awarded_count: number
  expected_cost_minor: number
}

export interface Odds {
  /** Chance of each prize on the next play (0 when it cannot come up), by id. */
  chance: Map<string, number>
  /** Why a prize cannot come up right now. */
  excluded: Map<string, ExclusionReason | 'inactive'>
  totalWeight: number
  /** Chance that a play wins a voucher. */
  winChance: number
  /** Expected cost of one play in minor units (what the budget pays on average). */
  costPerPlay: number
}

/**
 * The server's candidate rule (kb/architecture/modules/play.md §3.2): active prizes with weight > 0, stock left and
 * an expected cost that fits the budget left (cost 0 always fits). Chance = weight / Σ candidate weights.
 */
export function oddsOf(prizes: OddsPrize[], budgetLeft: number | null = null): Odds {
  const chance = new Map<string, number>()
  const excluded = new Map<string, ExclusionReason | 'inactive'>()
  const candidates: OddsPrize[] = []
  for (const p of prizes) {
    if (!p.active) excluded.set(p.id, 'inactive')
    else if (p.weight <= 0) excluded.set(p.id, 'zero_weight')
    else if (p.max_awards !== null && p.awarded_count >= p.max_awards) excluded.set(p.id, 'stock')
    else if (budgetLeft !== null && p.expected_cost_minor > 0 && p.expected_cost_minor > budgetLeft) excluded.set(p.id, 'budget')
    else candidates.push(p)
  }
  const total = candidates.reduce((s, p) => s + p.weight, 0)
  let win = 0
  let cost = 0
  for (const p of prizes) chance.set(p.id, 0)
  for (const p of candidates) {
    const c = total > 0 ? p.weight / total : 0
    chance.set(p.id, c)
    if (p.type !== 'nothing') win += c
    cost += c * p.expected_cost_minor
  }
  return { chance, excluded, totalWeight: total, winChance: win, costPerPlay: cost }
}

// ── statistics ───────────────────────────────────────────────────────────────────────────────

function gammaln(x: number): number {
  const g = [76.18009172947146, -86.5053203294168, 24.01409824083091, -1.231739572450155, 0.1208650973866179e-2, -0.5395239384953e-5]
  let y = x
  const tmp = x + 5.5 - (x + 0.5) * Math.log(x + 5.5)
  let ser = 1.000000000190015
  for (const c of g) ser += c / ++y
  return -tmp + Math.log((Math.sqrt(2 * Math.PI) * ser) / x)
}

/** Regularised upper incomplete gamma Q(a, x) (Numerical Recipes gammq). */
export function gammaQ(a: number, x: number): number {
  if (x <= 0) return 1
  if (x < a + 1) {
    let sum = 1 / a
    let del = sum
    let ap = a
    for (let n = 0; n < 500; n++) {
      del *= x / ++ap
      sum += del
      if (Math.abs(del) < Math.abs(sum) * 1e-12) break
    }
    return Math.max(0, 1 - sum * Math.exp(-x + a * Math.log(x) - gammaln(a)))
  }
  let b = x + 1 - a
  let c = 1e300
  let d = 1 / b
  let h = d
  for (let i = 1; i < 500; i++) {
    const an = -i * (i - a)
    b += 2
    d = an * d + b
    if (Math.abs(d) < 1e-300) d = 1e-300
    c = b + an / c
    if (Math.abs(c) < 1e-300) c = 1e-300
    d = 1 / d
    const del = d * c
    h *= del
    if (Math.abs(del - 1) < 1e-12) break
  }
  return Math.min(1, Math.exp(-x + a * Math.log(x) - gammaln(a)) * h)
}

export interface FitResult {
  /** Pearson χ² statistic. */
  chi2: number
  df: number
  /** Probability of a deviation at least this large if the draw is fair. */
  p: number
  /** Some expected counts are below 5: the χ² approximation is unreliable, say "too early to tell". */
  tooFew: boolean
  /** Per-category: observed count is more than 4 standard deviations from expected. */
  outliers: number[]
}

/** Goodness of fit of observed counts to expected probabilities (which must sum to 1 over the categories). */
export function fit(observed: number[], probs: number[]): FitResult {
  const n = observed.reduce((s, v) => s + v, 0)
  let chi2 = 0
  let k = 0
  let tooFew = n === 0
  const outliers: number[] = []
  observed.forEach((o, i) => {
    const p = probs[i] ?? 0
    if (p <= 0) {
      if (o > 0) outliers.push(i)
      return
    }
    const e = n * p
    if (e < 5) tooFew = true
    chi2 += ((o - e) * (o - e)) / e
    k++
    const sd = Math.sqrt(n * p * (1 - p))
    if (sd > 0 && Math.abs(o - e) > 4 * sd) outliers.push(i)
  })
  const df = Math.max(1, k - 1)
  return { chi2, df, p: k > 1 ? gammaQ(df / 2, chi2 / 2) : 1, tooFew, outliers }
}

// ── Monte Carlo (browser) ────────────────────────────────────────────────────────────────────

/** Uniform integers in [0, max) from crypto.getRandomValues, rejection-sampled like the server (no modulo bias). */
export function cryptoIntn(): (max: number) => number {
  const buf = new Uint32Array(4096)
  let at = buf.length
  const next = () => {
    if (at >= buf.length) {
      crypto.getRandomValues(buf)
      at = 0
    }
    return buf[at++]!
  }
  return (max: number) => {
    if (max <= 1) return 0
    const limit = Math.floor(0x1_0000_0000 / max) * max
    for (;;) {
      const x = next()
      if (x < limit) return x % max
    }
  }
}

export interface SimulationResult {
  n: number
  /** Draws per prize id. */
  draws: Map<string, number>
  /** Plays refused because nothing could be drawn any more (stock or budget used up). */
  refused: number
  /** Expected cost awarded over the run, minor units. */
  spent: number
  /** Play number at which the first prize dropped out (stock or budget), when limits are respected. */
  firstDepletionAt: number | null
  respectLimits: boolean
}

/**
 * Plays the campaign forward `n` times with the server's selection rule (candidates in display order, cumulative
 * weights, one uniform roll). With `respectLimits` stock and the budget deplete as prizes are awarded, which is how
 * the odds shift during a real campaign; without, every play sees the configured odds.
 */
export function simulate(prizes: OddsPrize[], n: number, opts: { respectLimits: boolean; budgetLeft: number | null; intn?: (max: number) => number }): SimulationResult {
  const intn = opts.intn ?? cryptoIntn()
  const awarded = new Map(prizes.map((p) => [p.id, p.awarded_count]))
  const draws = new Map(prizes.map((p) => [p.id, 0]))
  let budget = opts.budgetLeft
  let spent = 0
  let refused = 0
  let firstDepletionAt: number | null = null
  let candidates = prizes.filter((p) => p.active && p.weight > 0 && (p.max_awards === null || p.awarded_count < p.max_awards))
  if (opts.respectLimits && budget !== null) candidates = candidates.filter((p) => p.expected_cost_minor === 0 || p.expected_cost_minor <= budget!)
  let total = candidates.reduce((s, p) => s + p.weight, 0)
  for (let i = 0; i < n; i++) {
    if (total <= 0) {
      refused += n - i
      break
    }
    const roll = intn(total)
    let acc = 0
    let won = candidates[candidates.length - 1]!
    for (const c of candidates) {
      acc += c.weight
      if (roll < acc) {
        won = c
        break
      }
    }
    draws.set(won.id, (draws.get(won.id) ?? 0) + 1)
    spent += won.expected_cost_minor
    if (!opts.respectLimits) continue
    const a = (awarded.get(won.id) ?? 0) + 1
    awarded.set(won.id, a)
    if (budget !== null) budget -= won.expected_cost_minor
    const before = candidates.length
    candidates = candidates.filter(
      (p) => (p.max_awards === null || (awarded.get(p.id) ?? 0) < p.max_awards) && (budget === null || p.expected_cost_minor === 0 || p.expected_cost_minor <= budget),
    )
    if (candidates.length !== before) {
      total = candidates.reduce((s, p) => s + p.weight, 0)
      if (firstDepletionAt === null) firstDepletionAt = i + 1
    }
  }
  return { n, draws, refused, spent, firstDepletionAt, respectLimits: opts.respectLimits }
}
