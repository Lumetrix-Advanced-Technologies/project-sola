import { describe, expect, it } from 'vitest'
import { ADVANCE_MODE } from './labels'

describe('advance modes', () => {
  // BUG-0522: the SDK lacked 'prepayment', and the drawer's fallback called a prepaid order's advance a teammate's amount
  it('names a prepayment as the whole amount due, and every mode in words', () => {
    expect(ADVANCE_MODE.prepayment).toBe('the whole amount due (prepaid order)')
    expect(ADVANCE_MODE.manual).toBe('an amount set by a teammate')
    expect(Object.keys(ADVANCE_MODE).sort()).toEqual(['delivery_charge', 'manual', 'percent', 'prepayment'])
    for (const text of Object.values(ADVANCE_MODE)) expect(text.trim()).not.toBe('')
  })
})
