import { describe, expect, it } from 'vitest'
import { orderSourceLabel } from './labels'

describe('crm labels', () => {
  // BUG-0651: a contact's orders tab said "owletly" for orders taken in the product; the name is "Owletly" (D-1081).
  it('names where a contact order came from', () => {
    expect(orderSourceLabel('sales')).toBe('Owletly')
    expect(orderSourceLabel('import')).toBe('Imported')
  })
})
