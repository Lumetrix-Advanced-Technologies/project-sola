// @vitest-environment node
import { readFileSync, readdirSync, statSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

/**
 * BUG-1055 / BUG-1080 (same family as N-03 and BUG-0983): the pack-refund window is the catalogue's
 * `refunds.unused_pack_refund_business_days` (`TokensView.pack_refund_business_days` on the wire), so no text the console
 * renders may write the number itself. The refusal once said "The 3 business days …" whatever the catalogue set. So every
 * "N business day(s)" in the billing and payments modules' code must be a template over the view's days, never a digit.
 */
describe('no rendered text hard-codes the pack-refund window (BUG-1055, BUG-1080)', () => {
  const sources = (dir: string) => {
    const files: string[] = []
    const walk = (d: string) => {
      for (const f of readdirSync(d)) {
        const p = join(d, f)
        if (statSync(p).isDirectory()) walk(p)
        else if (/\.tsx?$/.test(f) && !/\.test\.tsx?$/.test(f)) files.push(p)
      }
    }
    walk(dir)
    return files
  }
  const consoleSrc = fileURLToPath(new URL('../../../', import.meta.url))
  const modules = ['modules/billing', 'modules/payments'].map((m) => join(consoleSrc, m))

  /** Comments blanked out: only what the console can render is checked. */
  const code = (text: string) => text.replace(/\/\*[\s\S]*?\*\/|(^|\s)\/\/.*$/gm, ' ')
  /** A digit (or a number word) right before "business day(s)": "3 business days", "three business days". */
  const hardCoded = /\b(\d+|one|two|three|four|five|six|seven|eight|nine|ten)\s+business\s+days?\b/gi
  const offenders = (text: string) => [...code(text).matchAll(hardCoded)].map((m) => m[0])

  it('knows a hard-coded window from a templated one', () => {
    expect(offenders(`const a = 'The 3 business days to ask have passed.'`)).toEqual(['3 business days'])
    expect(offenders(`const a = 'within three business days'`)).toEqual(['three business days'])
    expect(offenders('const a = `The ${days} business days to ask have passed.`')).toEqual([])
    expect(offenders(`// the demo catalogue says 3 business days`)).toEqual([])
  })

  it('scans the files that word the refund window', () => {
    const scanned = modules.flatMap(sources).map((f) => relative(consoleSrc, f))
    expect(scanned).toContain('modules/billing/lib/tokens.ts')
    expect(scanned).toContain('modules/payments/lib/problem.tsx')
  })

  it('every "N business days" the billing and payments modules render takes N from the catalogue', () => {
    const stale = modules
      .flatMap(sources)
      .flatMap((f) => offenders(readFileSync(f, 'utf8')).map((hit) => `${relative(consoleSrc, f)}: "${hit}"`))
    expect(stale).toEqual([])
  })
})
