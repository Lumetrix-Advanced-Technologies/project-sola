/**
 * The owl and the wordmark as inline SVG, from the generated outline data the apps' <Wordmark/> uses
 * (packages/ui/src/brand/wordmark.generated.ts, brand/scripts/build_logos.py): pixel-identical to brand/logos/svg and
 * no font needed. Colours are CSS classes (src/site.css), so the marks follow the light and dark scheme; the fill
 * attributes are the light-scheme fallback.
 */
import { FACE, OWL, OWLETLY_BOX, OWLETLY_LETTERS } from '../../../packages/ui/src/brand/wordmark.generated.js'
import { escapeHtml, raw, type Html } from './html.js'

const TEAL = '#239588'
const INK = '#0E2E32'
const BEAK = '#FCBF5A'

const n = (x: number) => String(Math.round(x * 100) / 100)

/** The owl's face (and ear tufts) in owl units: face radius 50, centred on 0,0. */
function owlShapes({ ears, face = TEAL }: { ears: boolean; face?: string }): string {
  const [ex, ey, er] = OWL.eye
  const [px, py, pr] = OWL.pupil
  const [gx, gy, gr] = OWL.glint
  const [bTop, bHalf, bH] = OWL.beak
  const [[tx, ty], [ax, ay], [bx, by]] = OWL.ear
  const tufts = ears
    ? [1, -1].map((s) => `<path class="owl-face" fill="${face}" d="M${n(-s * tx)} ${n(ty)}L${n(-s * ax)} ${n(ay)}L${n(-s * bx)} ${n(by)}Z"/>`).join('')
    : ''
  const eye = (s: number) =>
    `<g class="owl-eye"><circle fill="#FFFFFF" cx="${n(s * ex)}" cy="${n(ey)}" r="${n(er)}"/>` +
    `<circle class="owl-pupil" fill="${INK}" cx="${n(s * ex - s * px)}" cy="${n(ey + py)}" r="${n(pr)}"/>` +
    `<circle fill="#FFFFFF" cx="${n(s * ex - s * px + gx)}" cy="${n(ey + py + gy)}" r="${n(gr)}"/></g>`
  return (
    tufts +
    `<circle class="owl-face" fill="${face}" cx="0" cy="0" r="${OWL.faceR}"/>` +
    eye(-1) +
    eye(1) +
    `<path fill="${BEAK}" d="M${n(-bHalf)} ${n(bTop)}L${n(bHalf)} ${n(bTop)}L0 ${n(bTop + bH)}Z"/>`
  )
}

/** The owl head: the mascot (ears) or a product's owl dot (face only, in that product's colour class). */
export function owl({ ears = true, label, className = 'owl', face }: { ears?: boolean; label?: string; className?: string; face?: string } = {}): Html {
  const box = ears ? '-51 -73 102 124' : '-51 -51 102 102'
  const a11y = label ? `role="img" aria-label="${escapeHtml(label)}"` : 'aria-hidden="true" focusable="false"'
  return raw(`<svg class="${escapeHtml(className)}" viewBox="${box}" ${a11y}>${owlShapes({ ears, face })}</svg>`)
}

/** The "owletly" wordmark (the logo stays lower-case, brand guidelines §3.2; CF-16): letters in currentColor. */
export function wordmark({ label = 'Owletly', className = 'wordmark' }: { label?: string; className?: string } = {}): Html {
  const [cx, cy, r] = FACE
  const scale = r / OWL.faceR
  const [, top, width, bottom] = OWLETLY_BOX
  return raw(
    `<svg class="${escapeHtml(className)}" viewBox="0 ${top} ${width} ${bottom - top}" role="img" aria-label="${escapeHtml(label)}">` +
      `<g transform="translate(${n(cx)} ${n(cy)}) scale(${n(scale)})">${owlShapes({ ears: false })}</g>` +
      `<path fill="currentColor" d="${OWLETLY_LETTERS}"/></svg>`,
  )
}
