// @vitest-environment node
import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { PRODUCTS } from './brand/products'
import { WORDMARKS } from './brand/wordmark.generated'

/**
 * brand/tokens.json is the source of truth; tokens.css hand-mirrors it for Tailwind's @theme.
 * This test fails when the two drift.
 */
const tokens = JSON.parse(readFileSync(new URL('../../../brand/tokens.json', import.meta.url), 'utf8')) as Tokens
const css = readFileSync(new URL('./styles/tokens.css', import.meta.url), 'utf8')

interface Tokens {
  color: {
    brand: Record<string, { $value: string }>
    product: Record<string, { $value: string }>
    theme: Record<'light' | 'dark', Record<string, string>>
    status: Record<'light' | 'dark', Record<string, string>>
    chart: { categorical: Record<'light' | 'dark', string[]>; grid: Record<string, string>; axis: Record<string, string> }
  }
  typeScale: Record<string, [number, number] | string>
  radius: Record<string, number | string>
  motion: { duration: Record<string, number>; easing: Record<string, string> }
}

function block(selector: RegExp): Record<string, string> {
  const m = selector.exec(css)
  if (!m) throw new Error(`block ${selector} not found in tokens.css`)
  const start = css.indexOf('{', m.index) + 1
  let depth = 1
  let i = start
  while (depth > 0 && i < css.length) {
    if (css[i] === '{') depth++
    else if (css[i] === '}') depth--
    i++
  }
  const body = css.slice(start, i - 1)
  const out: Record<string, string> = {}
  for (const d of body.matchAll(/(--[\w-]+)\s*:\s*([^;]+);/g)) out[d[1]!] = d[2]!.trim().toLowerCase()
  return out
}

const theme = block(/@theme static/)
const root = block(/^:root\s*\{/m)
const dark = block(/\[data-theme="dark"\]\s*\{/)
const lc = (s: string) => s.toLowerCase()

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
  focus: '--color-focus',
}

describe('tokens.css mirrors brand/tokens.json', () => {
  it('uses the contract §1 brand hexes', () => {
    expect(tokens.color.brand.cream!.$value).toBe('#FBF8F2')
    expect(tokens.color.brand.ink!.$value).toBe('#1C1917')
    expect(tokens.color.brand.muted!.$value).toBe('#57534E')
    expect(tokens.color.brand.hairline!.$value).toBe('#E5E2DC')
    expect(theme['--color-cream']).toBe('#fbf8f2')
    expect(theme['--color-ink']).toBe('#1c1917')
  })

  it('product colours', () => {
    for (const [id, t] of Object.entries(tokens.color.product)) {
      expect(theme[`--color-p-${id}`], id).toBe(lc(t.$value))
      expect(lc(PRODUCTS[id as keyof typeof PRODUCTS].color), id).toBe(lc(t.$value))
      expect(lc(WORDMARKS[id as keyof typeof WORDMARKS].color), id).toBe(lc(t.$value))
    }
  })

  it('light and dark surfaces', () => {
    for (const [key, cssVar] of Object.entries(THEME_VAR)) {
      expect(theme[cssVar], `light ${key}`).toBe(lc(tokens.color.theme.light[key]!))
      expect(dark[cssVar], `dark ${key}`).toBe(lc(tokens.color.theme.dark[key]!))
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
    tokens.color.chart.categorical.dark.forEach((hex, i) => expect(dark[`--color-chart-${i + 1}`] ?? theme[`--color-chart-${i + 1}`]).toBe(lc(hex)))
    expect(theme['--color-chart-grid']).toBe(lc(tokens.color.chart.grid.light!))
    expect(dark['--color-chart-grid']).toBe(lc(tokens.color.chart.grid.dark!))
  })

  it('type scale, radii and motion', () => {
    for (const [k, v] of Object.entries(tokens.typeScale)) {
      if (!Array.isArray(v)) continue
      expect(theme[`--text-${k}`], k).toBe(`${v[0]}px`)
      expect(theme[`--text-${k}--line-height`], k).toBe(`${v[1]}px`)
    }
    for (const [k, v] of Object.entries(tokens.radius)) {
      if (typeof v !== 'number' || k === 'full') continue
      expect(theme[`--radius-${k}`], k).toBe(`${v}px`)
    }
    for (const [k, v] of Object.entries(tokens.motion.duration)) expect(root[`--dur-${k}`], k).toBe(`${v}ms`)
    for (const [k, v] of Object.entries(tokens.motion.easing)) expect(theme[`--ease-${k}`], k).toBe(v)
  })
})
