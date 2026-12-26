// @vitest-environment node
import { readFileSync, readdirSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

/**
 * Every console source file, as text (tests excluded). Read from the disk, not with import.meta.glob: knip took the
 * glob for an import of every .tsx module whole, so it never reported an unused export of the console's components
 * and pages (BUG-1534).
 */
const src = fileURLToPath(new URL('.', import.meta.url))
const sources: Record<string, string> = Object.fromEntries(
  readdirSync(src, { recursive: true, encoding: 'utf8' })
    .filter((f) => f.endsWith('.tsx') && !f.endsWith('.test.tsx'))
    .map((f) => [`./${relative(src, join(src, f))}`, readFileSync(join(src, f), 'utf8')]),
)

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
