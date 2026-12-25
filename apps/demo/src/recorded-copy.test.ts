import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import type { FixtureFile } from './fixtures'

/**
 * The recordings show the catalogue as owletly-core sells it (BUG-1317, BUG-1375): a recording made before a catalogue
 * change is refreshed with it (kb/runbooks/demo.md §5). owlERP POS shipped with the public beta's track B3: the v1 module
 * is available and switches the pos module, the v2 product is the outlet add-on "owlERP POS outlets" (coming soon,
 * selling no offline_sales apart), the ERP summary sells counter sales, and a tier quote's limits sum the outlets
 * included into pos_outlets (B9 review).
 */
const load = (app: string): FixtureFile =>
  JSON.parse(readFileSync(fileURLToPath(new URL(`../fixtures/${app}.json`, import.meta.url)), 'utf8')) as FixtureFile

type Obj = Record<string, unknown>
function each(o: unknown, visit: (o: Obj) => void) {
  if (Array.isArray(o)) o.forEach((x) => each(x, visit))
  else if (o && typeof o === 'object') {
    visit(o as Obj)
    Object.values(o).forEach((v) => each(v, visit))
  }
}

describe.each(['console', 'ops'])('the %s recording', (app) => {
  const f = load(app)
  const text = JSON.stringify(f.responses)

  it('says nothing of POS still to come', () => {
    for (const stale of ['(Phase 3)', 'POS when it ships', 'when POS ships', 'offline sales and cash sessions']) expect(text).not.toContain(stale)
  })

  it('sells the v1 POS module, the v2 outlet add-on and the ERP summary as core does', () => {
    let v1 = 0
    let v2 = 0
    each(f.responses, (o) => {
      if (o.code === 'pos' && Array.isArray(o.modules)) {
        v1++
        expect(o.availability).toBe('available')
        expect(o.modules).toEqual(['pos'])
        expect(o.description).toContain('keep selling offline')
      }
      if (o.code === 'pos' && Array.isArray(o.tiers)) {
        v2++
        expect(o.name).toBe('owlERP POS outlets')
        for (const t of o.tiers as Obj[]) expect(t.features).not.toContain('offline_sales')
      }
      if (o.code === 'erp' && Array.isArray(o.tiers)) expect(o.summary).toContain('counter sales with owlERP POS')
    })
    expect(v1).toBeGreaterThan(0)
    expect(v2).toBeGreaterThan(0)
  })

  it("shows a quote's POS outlets as pos_outlets, never a pos_outlets_included key of its own", () => {
    for (const [key, r] of Object.entries(f.responses)) {
      if (!key.startsWith('POST /v1/billing/quote')) continue
      each(r.body, (o) => {
        if (o.limits && typeof o.limits === 'object') expect(Object.keys(o.limits), key).not.toContain('pos_outlets_included')
      })
    }
  })
})
