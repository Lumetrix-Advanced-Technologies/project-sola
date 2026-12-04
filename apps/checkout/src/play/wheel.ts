import { segmentAngle } from '@owletly/sdk/modules/play'

/**
 * Wheel geometry. Segment i spans [i, i+1) × 360/n degrees clockwise from 12 o'clock, which is what
 * `segmentAngle` (SDK) assumes: rotating the wheel clockwise by segmentAngle(i, n) puts i's centre under the
 * pointer at the top. The server has already decided the prize; this only decides how the wheel gets there.
 */

const rad = (deg: number) => ((deg - 90) * Math.PI) / 180

export function polar(cx: number, cy: number, r: number, deg: number): [number, number] {
  return [cx + r * Math.cos(rad(deg)), cy + r * Math.sin(rad(deg))]
}

/** SVG path of segment i of n (a pie slice). */
export function slicePath(i: number, n: number, cx: number, cy: number, r: number): string {
  if (n <= 1) return `M ${cx - r} ${cy} A ${r} ${r} 0 1 1 ${cx + r} ${cy} A ${r} ${r} 0 1 1 ${cx - r} ${cy} Z`
  const a0 = (i * 360) / n
  const a1 = ((i + 1) * 360) / n
  const [x0, y0] = polar(cx, cy, r, a0)
  const [x1, y1] = polar(cx, cy, r, a1)
  const large = a1 - a0 > 180 ? 1 : 0
  const f = (v: number) => v.toFixed(3)
  return `M ${cx} ${cy} L ${f(x0)} ${f(y0)} A ${r} ${r} 0 ${large} 1 ${f(x1)} ${f(y1)} Z`
}

/** Centre angle (degrees clockwise from the top) of segment i. */
export function centreAngle(i: number, n: number): number {
  return ((i + 0.5) * 360) / Math.max(1, n)
}

/**
 * The absolute rotation to animate to from `current`: at least `turns` full turns forward, landing on segment
 * `index` with an optional offset inside it (`jitter` in [-0.5, 0.5] of a segment, kept clear of the edges).
 */
export function targetRotation(current: number, index: number, count: number, turns = 5, jitter = 0): number {
  const seg = 360 / Math.max(1, count)
  const want = (segmentAngle(index, count) - Math.max(-0.35, Math.min(0.35, jitter)) * seg + 360) % 360
  const base = current - (((current % 360) + 360) % 360)
  let target = base + turns * 360 + want
  if (target - current < turns * 360) target += 360
  return target
}

/** Which segment sits under the top pointer at a rotation (inverse of targetRotation). */
export function segmentAt(rotation: number, count: number): number {
  const n = Math.max(1, count)
  const theta = (((360 - (rotation % 360)) % 360) + 360) % 360
  return Math.floor(theta / (360 / n)) % n
}

/** Break a label into at most two lines near its middle space, for narrow wheel slices. */
export function wrapLabel(label: string, max = 11): string[] {
  const s = label.trim()
  if (s.length <= max || !s.includes(' ')) return [s]
  const mid = s.length / 2
  let best = -1
  for (let i = 0; i < s.length; i++) if (s[i] === ' ' && (best < 0 || Math.abs(i - mid) < Math.abs(best - mid))) best = i
  return best < 0 ? [s] : [s.slice(0, best), s.slice(best + 1)]
}
