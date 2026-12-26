import { describe, expect, it } from 'vitest'
import type { Category, PriceEvent } from '@owletly/sdk/modules/stock'
import { eventsForProduct } from './PricePreview'

const event = (code: string, patch: Partial<PriceEvent>): PriceEvent => ({
  id: code, code, name: code, name_bn: '', kind: 'flash', starts_at: '2026-12-26T00:00:00Z', ends_at: '2026-12-27T00:00:00Z',
  price_minor: null, percent_off_bps: 1000, currency: 'BDT', scope: 'all', product_id: null, category_id: null, priority: 0,
  branch_ids: [], version: 1, created_at: '2026-12-25T00:00:00Z', updated_at: '2026-12-25T00:00:00Z', archived_at: null, ...patch,
})

const winter: Category = { id: 'cat-winter', parent_id: null, code: 'winter', name: 'Winter', name_bn: '', created_at: '', updated_at: '', archived_at: null }

describe('eventsForProduct', () => {
  it('lists the events of the workspace quote and leaves out the promotions limited to branches (BUG-1361)', () => {
    const events = [
      event('store', {}),
      event('mine', { scope: 'product', product_id: 'p1' }),
      event('template', { scope: 'product', product_id: 'tpl' }),
      event('winter', { scope: 'category', category_id: 'cat-winter' }),
      event('ctg_store', { branch_ids: ['b-ctg'] }),
      event('ctg_mine', { scope: 'product', product_id: 'p1', branch_ids: ['b-ctg'] }),
      event('other', { scope: 'product', product_id: 'p2' }),
      event('gone', { archived_at: '2026-12-25T01:00:00Z' }),
    ]
    const got = eventsForProduct(events, { id: 'p1', parent_id: 'tpl', category_id: 'cat-winter' }, new Map([[winter.id, winter]]))
    expect(got.map((e) => e.code)).toEqual(['store', 'mine', 'template', 'winter'])
  })
})
