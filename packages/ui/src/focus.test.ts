// @vitest-environment node
import { readFileSync, readdirSync } from 'node:fs'
import { describe, expect, it } from 'vitest'

/**
 * Focus indicators (WCAG 2.2 SC 2.4.7 and 1.4.11): the global `:focus-visible` outline uses `--color-focus`
 * (≥ 4.6:1 on every surface, brand guidelines §4.2). A component that removes it (`outline-none`) must draw its own
 * indicator in that colour. A translucent accent ring (`ring-accent/20…40`, about 1.4:1 on white) does not count.
 */
const DIRS = ['components', 'markdown', 'brand', 'motion']

function sources(): Array<[string, string]> {
  const out: Array<[string, string]> = []
  for (const d of DIRS) {
    const dir = new URL(`./${d}/`, import.meta.url)
    for (const f of readdirSync(dir)) {
      if (f.endsWith('.tsx') && !f.includes('.test.')) out.push([`${d}/${f}`, readFileSync(new URL(f, dir), 'utf8')])
    }
  }
  return out
}

describe('focus indicators', () => {
  it('never use a faint translucent accent ring as the focus cue', () => {
    const faint = sources()
      .filter(([, src]) => /focus-visible:ring-accent\/\d+/.test(src))
      .map(([f]) => f)
    expect(faint).toEqual([])
  })

  it('switches, checkboxes, tabs and menu items draw a ring in the focus colour', () => {
    const form = readFileSync(new URL('./components/form.tsx', import.meta.url), 'utf8')
    const tabs = readFileSync(new URL('./components/Tabs.tsx', import.meta.url), 'utf8')
    const menu = readFileSync(new URL('./components/Menu.tsx', import.meta.url), 'utf8')
    expect(form.match(/owl-switch relative[\s\S]{0,400}?focus-visible:ring-focus/)).not.toBeNull()
    expect(form.match(/owl-checkbox peer[\s\S]{0,400}?focus-visible:ring-focus/)).not.toBeNull()
    expect(tabs).toMatch(/role="tab"[\s\S]*focus-visible:ring-focus/)
    expect(menu).toMatch(/focus-visible:ring-focus/)
  })
})
