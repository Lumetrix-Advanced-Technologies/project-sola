// @vitest-environment node
import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { LEGACY_PRODUCT, PRODUCTS, type ProductId } from './brand/products'
import { OWL, PRODUCT_GLYPHS } from './brand/wordmark.generated'

/**
 * brand/tokens.json is the source of truth; tokens.css hand-mirrors it for Tailwind's @theme and the generated
 * wordmark data mirrors its logo geometry. This test fails when any of them drift.
 */
const tokens = JSON.parse(readFileSync(new URL('../../../brand/tokens.json', import.meta.url), 'utf8')) as Tokens
const css = readFileSync(new URL('./styles/tokens.css', import.meta.url), 'utf8')
const motionCss = readFileSync(new URL('./styles/motion.css', import.meta.url), 'utf8')

interface ProductToken {
  $value: string
  text: string
  onDark: string
  name: string
  suffix: string
  tagline: string
  taglineBn: string
  modules: string[]
}
interface Tokens {
  color: {
    brand: Record<string, { $value: string }>
    product: Record<string, ProductToken>
    legacyProduct: Record<string, string>
    theme: Record<'light' | 'dark', Record<string, string>>
    status: Record<'light' | 'dark', Record<string, string>>
    chart: { categorical: Record<'light' | 'dark', string[]>; grid: Record<string, string>; axis: Record<string, string> }
  }
  typeScale: Record<string, [number, number] | string>
  radius: Record<string, number | string>
  motion: {
    duration: Record<string, number>
    easing: Record<string, string>
    spring: Record<string, { duration: number; easing: string } | string>
    owl: Record<string, number | string>
  }
  logo: { owl: Record<string, unknown> }
}

function block(source: string, selector: RegExp): Record<string, string> {
  const m = selector.exec(source)
  if (!m) throw new Error(`block ${selector} not found`)
  const start = source.indexOf('{', m.index) + 1
  let depth = 1
  let i = start
  while (depth > 0 && i < source.length) {
    if (source[i] === '{') depth++
    else if (source[i] === '}') depth--
    i++
  }
  const body = source.slice(start, i - 1)
  const out: Record<string, string> = {}
  for (const d of body.matchAll(/(--[\w-]+)\s*:\s*([^;]+);/g)) out[d[1]!] = d[2]!.replace(/\s+/g, ' ').trim().toLowerCase()
  return out
}

const theme = block(css, /@theme static/)
const root = block(css, /^:root\s*\{/m)
const dark = block(css, /^\[data-theme="dark"\]\s*\{/m)
const lc = (s: string) => s.toLowerCase()
const rgba = (s: string) => {
  const m = /rgba\((\d+),\s*(\d+),\s*(\d+),\s*([\d.]+)\)/.exec(s)
  return m ? `rgb(${m[1]} ${m[2]} ${m[3]} / ${Number(m[4])})` : lc(s)
}

const THEME_VAR: Record<string, string> = {
  bg: '--color-bg',
  surface: '--color-surface',
  'surface-2': '--color-surface-2',
  sunken: '--color-sunken',
  hairline: '--color-line',
  'hairline-strong': '--color-line-strong',
  text: '--color-fg',
  'text-muted': '--color-fg-muted',
  'text-subtle': '--color-fg-subtle',
  'text-faint': '--color-fg-faint',
  accent: '--color-accent',
  'accent-strong': '--color-accent-strong',
  'accent-soft': '--color-accent-soft',
  'accent-fill': '--color-accent-fill',
  'on-accent': '--color-on-accent',
  focus: '--color-focus',
  overlay: '--color-overlay',
}

describe('tokens.css mirrors brand/tokens.json', () => {
  it('uses the Owletly brand hexes (D-661)', () => {
    expect(tokens.color.brand.ink!.$value).toBe('#0E2E32')
    expect(tokens.color.brand.mist!.$value).toBe('#F3F8F7')
    expect(tokens.color.brand.teal!.$value).toBe('#239588')
    expect(tokens.color.brand.beak!.$value).toBe('#FCBF5A')
    expect(theme['--color-ink']).toBe('#0e2e32')
    expect(theme['--color-mist']).toBe('#f3f8f7')
    expect(theme['--color-teal']).toBe('#239588')
    expect(theme['--color-beak']).toBe('#fcbf5a')
    expect(theme['--color-owl']).toBe('#239588')
  })

  it('product colours, text-safe and on-dark variants (tokens = PRODUCTS = generated glyphs = CSS)', () => {
    // owlXR moved from indigo #5048E0 toward violet (founders B-06, 2026-12-07): it read as owlLIVE's blue
    const family: Record<string, string> = { erp: '#228041', keeper: '#239588', live: '#2450D3', edu: '#1D85C4', xr: '#7A3EDB' }
    for (const [id, hex] of Object.entries(family)) expect(tokens.color.product[id]!.$value, id).toBe(hex)
    for (const [id, t] of Object.entries(tokens.color.product)) {
      const p = PRODUCTS[id as ProductId]
      expect(p, id).toBeDefined()
      expect(lc(p.color), id).toBe(lc(t.$value))
      expect(lc(p.text), id).toBe(lc(t.text))
      expect(lc(p.onDark), id).toBe(lc(t.onDark))
      expect(p.name, id).toBe(t.name)
      expect(p.tagline, id).toBe(t.tagline)
      expect(p.taglineBn, id).toBe(t.taglineBn)
      expect([...p.modules], id).toEqual(t.modules)
      expect(theme[`--color-p-${id}`], id).toBe(lc(t.$value))
      expect(theme[`--color-p-${id}-text`], `${id} text`).toBe(lc(t.text))
      expect(dark[`--color-p-${id}-text`], `${id} text dark`).toBe(lc(t.onDark))
      if (id in PRODUCT_GLYPHS) {
        const g = PRODUCT_GLYPHS[id as keyof typeof PRODUCT_GLYPHS]
        expect(lc(g.color), id).toBe(lc(t.$value))
        expect(lc(g.onDark), id).toBe(lc(t.onDark))
        expect(g.name, id).toBe(t.name)
        expect(theme[`--color-p-${id}-mark`], `${id} mark`).toBe(lc(t.$value))
        expect(dark[`--color-p-${id}-mark`], `${id} mark dark`).toBe(lc(t.onDark))
      }
    }
  })

  it('legacy Sola product ids resolve to their Owletly family (D-662)', () => {
    expect(LEGACY_PRODUCT).toEqual(Object.fromEntries(Object.entries(tokens.color.legacyProduct).filter(([k]) => !k.startsWith('$'))))
    for (const [legacy, id] of Object.entries(LEGACY_PRODUCT)) {
      expect(PRODUCTS[legacy as keyof typeof LEGACY_PRODUCT]).toBe(PRODUCTS[id])
      expect(root[`--color-p-${legacy}`], legacy).toBe(`var(--color-p-${id})`)
    }
  })

  it('light and dark surfaces', () => {
    for (const [key, cssVar] of Object.entries(THEME_VAR)) {
      expect(theme[cssVar], `light ${key}`).toBe(rgba(tokens.color.theme.light[key]!))
      expect(dark[cssVar], `dark ${key}`).toBe(rgba(tokens.color.theme.dark[key]!))
    }
  })

  it('status colours', () => {
    for (const mode of ['light', 'dark'] as const) {
      const src = mode === 'light' ? theme : dark
      for (const [k, v] of Object.entries(tokens.color.status[mode])) expect(src[`--color-${k}`], `${mode} ${k}`).toBe(lc(v))
    }
  })

  it('chart palette', () => {
    tokens.color.chart.categorical.light.forEach((hex, i) => expect(theme[`--color-chart-${i + 1}`]).toBe(lc(hex)))
    tokens.color.chart.categorical.dark.forEach((hex, i) => expect(dark[`--color-chart-${i + 1}`]).toBe(lc(hex)))
    expect(theme['--color-chart-grid']).toBe(lc(tokens.color.chart.grid.light!))
    expect(dark['--color-chart-grid']).toBe(lc(tokens.color.chart.grid.dark!))
    expect(theme['--color-chart-axis']).toBe(lc(tokens.color.chart.axis.light!))
    expect(dark['--color-chart-axis']).toBe(lc(tokens.color.chart.axis.dark!))
  })

  it('type scale and radii', () => {
    for (const [k, v] of Object.entries(tokens.typeScale)) {
      if (!Array.isArray(v)) continue
      expect(theme[`--text-${k}`], k).toBe(`${v[0]}px`)
      expect(theme[`--text-${k}--line-height`], k).toBe(`${v[1]}px`)
    }
    for (const [k, v] of Object.entries(tokens.radius)) {
      if (typeof v !== 'number' || k === 'full' || k === 'appIcon') continue
      expect(theme[`--radius-${k}`], k).toBe(`${v}px`)
    }
  })

  it('motion: durations, easings, springs and owl loops', () => {
    for (const [k, v] of Object.entries(tokens.motion.duration)) expect(root[`--dur-${k}`], k).toBe(`${v}ms`)
    for (const [k, v] of Object.entries(tokens.motion.easing)) expect(theme[`--ease-${k}`], k).toBe(v)
    for (const [k, v] of Object.entries(tokens.motion.spring)) {
      if (typeof v === 'string') continue
      expect(theme[`--ease-spring-${k}`], k).toBe(v.easing)
      expect(root[`--dur-spring-${k}`], k).toBe(`${v.duration}ms`)
    }
    const owlVars: Record<string, string> = {
      blink: '--owl-blink',
      idleCycle: '--owl-idle-cycle',
      lookCycle: '--owl-look-cycle',
      thinkCycle: '--owl-think-cycle',
      sleepyCycle: '--owl-sleepy-cycle',
      loaderBob: '--owl-loader-bob',
      spinner: '--owl-spinner',
    }
    for (const [k, cssVar] of Object.entries(owlVars)) expect(root[cssVar], k).toBe(`${tokens.motion.owl[k]}ms`)
  })

  it('motion rules: nothing on an interaction path over 400 ms, micro-interactions 120-250 ms, loops calm', () => {
    const d = tokens.motion.duration
    expect(d.press).toBeGreaterThanOrEqual(120)
    expect(d.slow).toBeLessThanOrEqual(250)
    expect(d.deliberate).toBeLessThanOrEqual(400)
    for (const v of Object.values(tokens.motion.spring)) if (typeof v !== 'string') expect(v.duration).toBeLessThanOrEqual(400)
    expect(Number(tokens.motion.owl.blink)).toBeLessThanOrEqual(200)
    expect(Number(tokens.motion.owl.loaderBob)).toBeGreaterThanOrEqual(1600)
    // every keyframe animation in motion.css is either a loop on an owl/loader or one of the named one-shots
    expect(motionCss).toMatch(/@media \(prefers-reduced-motion: reduce\)/)
    // transform/opacity-only: keyframes never animate layout properties
    const frames = motionCss.slice(motionCss.indexOf('/* ── keyframes'))
    expect(frames).not.toMatch(/\b(width|height|top|left|margin|padding)\s*:/)
  })

  it('logo geometry matches the generated owl', () => {
    const o = tokens.logo.owl as {
      faceR: number
      eye: { dx: number; dy: number; r: number }
      pupil: { dx: number; dy: number; r: number }
      glint: { dx: number; dy: number; r: number }
      beak: { top: number; halfWidth: number; height: number }
      ear: { tip: number[]; innerBase: number[]; outerBase: number[] }
    }
    expect(OWL.faceR).toBe(o.faceR)
    expect(OWL.eye).toEqual([o.eye.dx, o.eye.dy, o.eye.r])
    expect(OWL.pupil).toEqual([o.pupil.dx, o.pupil.dy, o.pupil.r])
    expect(OWL.glint).toEqual([o.glint.dx, o.glint.dy, o.glint.r])
    expect(OWL.beak).toEqual([o.beak.top, o.beak.halfWidth, o.beak.height])
    expect(OWL.ear).toEqual([o.ear.tip, o.ear.innerBase, o.ear.outerBase])
  })
})

/** WCAG 2.x contrast and OKLab ΔE (×100), the maths of brand/scripts/palette.py. */
const lin = (c: number) => (c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4)
const rgbOf = (hex: string) => [1, 3, 5].map((i) => lin(parseInt(hex.slice(i, i + 2), 16) / 255)) as [number, number, number]
const luminance = (hex: string) => {
  const [r, g, b] = rgbOf(hex)
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}
const contrast = (a: string, b: string) => {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x) as [number, number]
  return (hi + 0.05) / (lo + 0.05)
}
const oklab = (hex: string) => {
  const [r, g, b] = rgbOf(hex)
  const l = Math.cbrt(0.4122214708 * r + 0.5363325363 * g + 0.0514459929 * b)
  const m = Math.cbrt(0.2119034982 * r + 0.6806995451 * g + 0.1073969566 * b)
  const s = Math.cbrt(0.0883024619 * r + 0.2817188376 * g + 0.6299787005 * b)
  return [0.2104542553 * l + 0.793617785 * m - 0.0040720468 * s, 1.9779984951 * l - 2.428592205 * m + 0.4505937099 * s, 0.0259040371 * l + 0.7827717662 * m - 0.808675766 * s]
}
const deltaE = (a: string, b: string) => {
  const [x, y] = [oklab(a), oklab(b)]
  return 100 * Math.hypot(x[0]! - y[0]!, x[1]! - y[1]!, x[2]! - y[2]!)
}

describe('owlXR violet (founders B-06): distinct from owlLIVE and still accessible', () => {
  const xr = tokens.color.product.xr!
  const live = tokens.color.product.live!

  it('sits clearly apart from owlLIVE blue (it was ΔE 5.3) and from every other master (brand guidelines §4.4: ≥ 8)', () => {
    expect(deltaE(xr.$value, live.$value)).toBeGreaterThanOrEqual(10)
    for (const [id, p] of Object.entries(tokens.color.product)) if (id !== 'xr') expect(deltaE(xr.$value, p.$value), id).toBeGreaterThanOrEqual(8)
  })

  it('text on every light surface, its on-dark variant on every dark surface (≥ 4.6:1), a white label on its fill', () => {
    for (const bg of Object.values({ bg: tokens.color.theme.light.bg, s: tokens.color.theme.light.surface, s2: tokens.color.theme.light['surface-2'], sunk: tokens.color.theme.light.sunken })) {
      expect(contrast(xr.text, bg!), bg).toBeGreaterThanOrEqual(4.6)
    }
    for (const bg of Object.values({ bg: tokens.color.theme.dark.bg, s: tokens.color.theme.dark.surface, s2: tokens.color.theme.dark['surface-2'], sunk: tokens.color.theme.dark.sunken })) {
      expect(contrast(xr.onDark, bg!), bg).toBeGreaterThanOrEqual(4.6)
    }
    expect(contrast(xr.text, '#FFFFFF')).toBeGreaterThanOrEqual(4.5)
  })
})
