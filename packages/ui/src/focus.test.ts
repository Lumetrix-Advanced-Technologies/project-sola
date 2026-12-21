// @vitest-environment node
import { readFileSync, readdirSync } from 'node:fs'
import { describe, expect, it } from 'vitest'

/**
 * Focus indicators (WCAG 2.2 SC 2.4.7 and 1.4.11): the global `:focus-visible` outline uses `--color-focus`
 * (≥ 4.6:1 on every surface, brand guidelines §4.2). A component that removes it (`outline-none`) must draw its own
 * indicator in that colour. A translucent accent or red ring (`ring-accent/20…40`, `ring-down/15`, about 1.3:1 on white)
 * does not count: it only frames a border in the focus colour (`border-focus` + `ring-focus/20`, the Input's cue).
 */
const FAINT = /focus-(visible|within):ring-(accent|down)\/\d+/

/** Every .tsx under `dir` (tests excluded), as [path, source]. */
function sources(dir: URL, name = ''): Array<[string, string]> {
  const out: Array<[string, string]> = []
  for (const e of readdirSync(dir, { withFileTypes: true })) {
    if (e.name === 'node_modules' || e.name === 'dist') continue
    if (e.isDirectory()) out.push(...sources(new URL(`${e.name}/`, dir), `${name}${e.name}/`))
    else if (e.name.endsWith('.tsx') && !e.name.includes('.test.')) out.push([`${name}${e.name}`, readFileSync(new URL(e.name, dir), 'utf8')])
  }
  return out
}

describe('focus indicators', () => {
  // BUG-0271: the scan once covered four folders, so schema-form kept ring-accent/40 and ring-down/15; now it is all of src
  it('never use a faint translucent accent ring as the focus cue', () => {
    const faint = sources(new URL('./', import.meta.url))
      .filter(([, src]) => FAINT.test(src))
      .map(([f]) => f)
    expect(faint).toEqual([])
  })

  it('nor do the apps', () => {
    const apps = new URL('../../../apps/', import.meta.url)
    const faint = readdirSync(apps, { withFileTypes: true })
      .filter((e) => e.isDirectory())
      .flatMap((e) => {
        try {
          return sources(new URL(`${e.name}/src/`, apps), `apps/${e.name}/src/`)
        } catch {
          return [] // an app without src (fixtures only)
        }
      })
      .filter(([, src]) => FAINT.test(src))
      .map(([f]) => f)
    expect(faint).toEqual([])
  })

  it('an invalid field keeps a solid focus cue round its red border', () => {
    const form = readFileSync(new URL('./components/form.tsx', import.meta.url), 'utf8')
    const tags = readFileSync(new URL('./schema-form/TagInput.tsx', import.meta.url), 'utf8')
    expect(form).toMatch(/aria-invalid:focus-visible:ring-2 aria-invalid:focus-visible:ring-down /)
    expect(tags).toMatch(/'border-down focus-within:ring-2 focus-within:ring-down'/)
  })

  // BUG-1051: aria-invalid:border-down sorts after focus-visible:border-*, so an invalid field loses its focus-colour
  // border; the stock pickers were left with a faint arbitrary-value ring and the line-discount input with nothing.
  // Every class string that paints the red border must also draw the solid red focus ring, here and in every app.
  it('every red invalid border carries a solid red focus ring, in the design system and the apps', () => {
    const apps = new URL('../../../apps/', import.meta.url)
    const all = [
      ...sources(new URL('./', import.meta.url), 'packages/ui/src/'),
      ...readdirSync(apps, { withFileTypes: true })
        .filter((e) => e.isDirectory())
        .flatMap((e) => {
          try {
            return sources(new URL(`${e.name}/src/`, apps), `apps/${e.name}/src/`)
          } catch {
            return []
          }
        }),
    ]
    const red = all.flatMap(([f, src]) => (src.match(/'[^'\n]*'|"[^"\n]*"|`[^`]*`/g) ?? []).filter((s) => s.includes('aria-invalid:border-down')).map((s) => [f, s] as const))
    expect(red.length).toBeGreaterThan(0) // the scan still sees form.tsx's CONTROL
    const bare = red.filter(([, s]) => !/aria-invalid:focus-visible:ring-down|focus-within:ring-down/.test(s)).map(([f]) => f)
    expect(bare).toEqual([])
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
