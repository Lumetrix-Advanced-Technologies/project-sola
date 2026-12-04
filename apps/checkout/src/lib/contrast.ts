/**
 * WCAG contrast helpers for merchant-supplied colours (theme primaries, wheel segments, avatar colours).
 * The page never trusts a merchant colour for text: it picks ink or white for the label by measured contrast
 * (brand §4.5), and falls back to the neutral ink button when neither reaches AA.
 */

export function parseHex(hex: string): [number, number, number] | null {
  const m = /^#?([0-9a-f]{3}|[0-9a-f]{6})(?:[0-9a-f]{2})?$/i.exec(hex.trim())
  if (!m?.[1]) return null
  let h = m[1]
  if (h.length === 3) h = h.replace(/./g, (c) => c + c)
  return [parseInt(h.slice(0, 2), 16), parseInt(h.slice(2, 4), 16), parseInt(h.slice(4, 6), 16)]
}

export function luminance(hex: string): number | null {
  const rgb = parseHex(hex)
  if (!rgb) return null
  const [r, g, b] = rgb.map((v) => {
    const c = v / 255
    return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4
  }) as [number, number, number]
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}

export function contrastRatio(l1: number, l2: number): number {
  const [hi, lo] = l1 > l2 ? [l1, l2] : [l2, l1]
  return (hi + 0.05) / (lo + 0.05)
}

/** Relative luminance of brand ink (token --color-ink, #0E2E32) and of white labels. */
const INK_L = 0.0228
const WHITE_L = 1

export interface Label {
  /** Which label colour reads best on the fill. */
  on: 'ink' | 'white'
  ratio: number
}

/** The better of ink and white as a label on `fill`; null for an unparseable colour. */
export function labelOn(fill: string): Label | null {
  const l = luminance(fill)
  if (l === null) return null
  const ink = contrastRatio(l, INK_L)
  const white = contrastRatio(l, WHITE_L)
  return ink >= white ? { on: 'ink', ratio: ink } : { on: 'white', ratio: white }
}

/** A fill + label pair that passes AA for normal text, or null (use the neutral ink button instead). */
export function accessibleFill(fill: string | undefined | null, min = 4.5): Label | null {
  if (!fill) return null
  const label = labelOn(fill)
  return label && label.ratio >= min ? label : null
}
