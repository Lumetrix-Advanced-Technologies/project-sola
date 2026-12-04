import { readFileSync, readdirSync, statSync } from 'node:fs'
import { join, relative, resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import { merchantOf } from '../checkout/merchantOf'
import { SHARED } from './copy'
import { initialsOf, merchantAccent, merchantFavicon, merchantVars } from './merchant'

describe('the merchant is the brand (D-587)', () => {
  it('uses the shop colour for buttons when a label reaches AA, with the better label', () => {
    expect(merchantAccent('#0E2E32')).toEqual({ color: '#0E2E32', fill: '#0E2E32', on: 'white' })
    expect(merchantAccent('#FCBF5A')).toEqual({ color: '#FCBF5A', fill: '#FCBF5A', on: 'ink' })
    // a mid-tone that neither label can sit on: the colour stays for graphics, the button turns ink
    expect(merchantAccent('#E0457B')).toEqual({ color: '#E0457B', fill: null, on: null })
    expect(merchantAccent('E0457B').color).toBe('#E0457B')
  })

  it('falls back to neutral ink, never owl teal, without a usable colour', () => {
    for (const c of [undefined, null, '', 'teal', '#12']) {
      const v = merchantVars(c) as Record<string, string>
      expect(v['--color-accent']).toBe('var(--color-fg)')
      expect(v['--color-accent-fill']).toBe('var(--color-inverse)')
      expect(v['--color-on-accent']).toBe('var(--color-on-inverse)')
      expect(JSON.stringify(v)).not.toMatch(/239588|--color-owl|--color-teal/i)
    }
  })

  it('re-points every accent token at the shop, keeping text-coloured accents neutral', () => {
    const v = merchantVars('#7C3AED') as Record<string, string>
    expect(v['--color-accent']).toBe('#7C3AED')
    expect(v['--color-accent-fill']).toBe('#7C3AED')
    expect(v['--color-on-accent']).toBe('#FFFFFF')
    expect(v['--color-product']).toBe('#7C3AED')
    expect(v['--merchant']).toBe('#7C3AED')
    expect(v['--color-accent-strong']).toBe('var(--color-fg)')
  })

  it('draws the tab icon from the shop, escaping anything that is not a letter or digit', () => {
    const icon = decodeURIComponent(merchantFavicon('Rina’s Closet', undefined, '#7C3AED'))
    expect(icon).toMatch(/^data:image\/svg\+xml,/)
    expect(icon).toContain('fill="#7C3AED"')
    expect(icon).toContain('>RC</text>')
    const nasty = decodeURIComponent(merchantFavicon('x', '<s', null))
    expect(nasty).not.toContain('<s<')
    expect(nasty).toContain('fill="#0E2E32"')
    expect(initialsOf('রিনা ক্লোজেট')).toBe('রক')
  })

  it('shows "Powered by owletly" unless the shop turned it off', () => {
    const base = { name: 'Dhaka Threads', initials: 'DT', logo_color: '#239588' }
    expect(merchantOf({ ...base, show_powered_by: true }).poweredBy).toBe(true)
    expect(merchantOf({ ...base, show_powered_by: false }).poweredBy).toBe(false)
    expect(merchantOf(base).poweredBy).toBe(true) // absent = default on
    expect(SHARED.en.poweredBefore).toBe('Powered by')
    expect(SHARED.bn.poweredAfter).toBe('দ্বারা চালিত')
  })
})

/**
 * Shopper pages never carry owletly's mascot, burst, loader or colour, and never name the old brand. The only owletly
 * mark allowed is the small wordmark in components/PoweredBy.tsx, rendered when the shop allows it.
 */
describe('no owletly branding on shopper pages beyond the optional footer', () => {
  const SRC = resolve(__dirname, '..')
  const files: string[] = []
  const walk = (d: string) => {
    for (const n of readdirSync(d)) {
      const p = join(d, n)
      if (statSync(p).isDirectory()) walk(p)
      else if (/\.tsx?$/.test(n) && !/\.test\.tsx?$/.test(n)) files.push(p)
    }
  }
  walk(SRC)
  const read = (f: string) => readFileSync(f, 'utf8')

  it('imports no mascot component from @owletly/ui', () => {
    const offenders = files.filter((f) => /import\s*\{[^}]*\b(OwlMark|OwlLoader|SuccessBurst|EmptyState|OwlDot|SidebarBrand|AuthLayout)\b[^}]*\}\s*from\s*'@owletly\/ui'/s.test(read(f)))
    expect(offenders.map((f) => relative(SRC, f))).toEqual([])
  })

  it('keeps the wordmark to the optional footer', () => {
    const users = files.filter((f) => /\bWordmark\b/.test(read(f))).map((f) => relative(SRC, f))
    expect(users).toEqual(['components/PoweredBy.tsx'])
  })

  it('uses no owletly product colour as a fallback accent', () => {
    const offenders = files.filter((f) => /--color-(?:owl|teal|dot|p-(?:play|try|shield|keeper|xr|erp|platform))\b/.test(read(f))).map((f) => relative(SRC, f))
    expect(offenders).toEqual([])
  })

  it('never says Owletly to a shopper', () => {
    const offenders = files.filter((f) => /['"`][^'"`\n]*\bS[o]la\b[^'"`\n]*['"`]/.test(read(f))).map((f) => relative(SRC, f))
    expect(offenders).toEqual([])
  })
})
