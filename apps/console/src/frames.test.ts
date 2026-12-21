import { describe, expect, it } from 'vitest'

/** Every console source file, as text (tests excluded). */
const sources = import.meta.glob(['./**/*.tsx', '!./**/*.test.tsx'], { query: '?raw', import: 'default', eager: true }) as Record<string, string>

describe('page frames and scrollers (BUG-0717, BUG-0718)', () => {
  it('reads the sources', () => {
    expect(Object.keys(sources).length).toBeGreaterThan(100)
  })

  it('no page frame positions every `.owletly-scroll` descendant: that pulled Menu and picker popups into the page flow', () => {
    const offenders = Object.entries(sources)
      .filter(([, src]) => src.includes('[&_.owletly-scroll]:relative'))
      .map(([f]) => f)
    expect(offenders).toEqual([])
  })

  it('every hand-made table scroller is positioned, so sr-only header text stays clipped by it on phones', () => {
    const offenders: string[] = []
    for (const [f, src] of Object.entries(sources)) {
      for (const m of src.matchAll(/className="(owletly-scroll[^"]*\boverflow-(?:x-)?auto\b[^"]*)"\s*>\s*<table/g)) {
        if (!/\brelative\b/.test(m[1]!)) offenders.push(`${f}: ${m[1]}`)
      }
    }
    expect(offenders).toEqual([])
  })
})
