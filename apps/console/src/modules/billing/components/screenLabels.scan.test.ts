// @vitest-environment node
import { readFileSync, readdirSync, statSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

/**
 * BUG-1056: a comment that tells the reader where a screen is (`Plan & billing → "Pay by card"`) quotes the label the
 * console renders, so a search for it finds the screen. CardPaySection's comment still said "Pay owletly by card" after its
 * heading became "Pay by card" / "Paid by card", and a triage quoted that as the screen's name. So every label quoted after
 * `Plan & billing →` in the console's sources must be a string the billing module's code renders.
 */
describe('comments that point at a Plan & billing screen quote its rendered label (BUG-1056)', () => {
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
  const billingSrc = fileURLToPath(new URL('../', import.meta.url))

  /** Comments blanked out: they are what is being checked, so they cannot vouch for a label. */
  const code = (text: string) => text.replace(/\/\*[\s\S]*?\*\/|(^|\s)\/\/.*$/gm, ' ')
  const billingCode = sources(billingSrc)
    .map((f) => code(readFileSync(f, 'utf8')))
    .join('\n')
  const escape = (s: string) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  /** The label is a string literal or JSX text somewhere in the billing module's code. */
  const rendered = (label: string) => new RegExp(`['"\`>]\\s*${escape(label)}\\s*['"\`<]`).test(billingCode)

  const pointers = sources(consoleSrc).flatMap((f) =>
    [...readFileSync(f, 'utf8').matchAll(/Plan & billing → "([^"]+)"/g)].map((m) => ({ where: relative(consoleSrc, f), label: m[1]! })),
  )

  it('knows a rendered label from a stale one', () => {
    expect(rendered('Pay by card')).toBe(true)
    expect(rendered('Paid by card')).toBe(true)
    expect(rendered('Pay owletly by card')).toBe(false)
  })

  it('finds the card section’s pointer, so the scan still looks where it should', () => {
    expect(pointers.map((p) => p.where)).toContain('modules/billing/components/CardContingency.tsx')
  })

  it('every quoted label is one the billing screens render', () => {
    const stale = pointers.filter((p) => !rendered(p.label)).map((p) => `${p.where}: "${p.label}"`)
    expect(stale).toEqual([])
  })
})
