import { describe, expect, it } from 'vitest'
import { hasPermission } from './me'

// The cases each module's own copy was tested with (stock, shield, pulse, payments, connect, crm, books) before the
// copies became this one function (kb/architecture/compaction.md §8.6).
describe('hasPermission', () => {
  it.each([
    [['*'], 'stock.move.manage', true],
    [['*'], 'sales.order.manage', true],
    [['stock.*'], 'stock.move.manage', true],
    [['try.*'], 'try.link.manage', true],
    [['payments.*'], 'payments.refund', true],
    [['connect.*'], 'connect.manage', true],
    [['shield.*'], 'shield.dispatch.manage', true],
    [['shield.dispatch.*'], 'shield.dispatch.manage', true],
    [['shield.dispatch.*'], 'shield.override', false],
    [['stock.read'], 'stock.move.manage', false],
    [['pulse.read'], 'try.read', false],
    [['connect.read'], 'connect.manage', false],
    [['*.read'], 'stock.read', true],
    [['*.read'], 'payments.read', true],
    [['*.read'], 'connect.read', true],
    [['*.read'], 'pulse.read', true],
    [['*.read'], 'shield.read', true],
    [['*.read'], 'payments.refund', false],
    [['*.read'], 'pulse.settings.manage', false],
    [[], 'shield.read', false],
    [undefined, 'stock.read', false],
  ] as const)('%j grants %s: %s', (perms, permission, want) => {
    expect(hasPermission(perms, permission)).toBe(want)
  })

  it('leaves `*.read` out where the screens never honoured it (sales, crm, closer, books)', () => {
    expect(hasPermission(['*.read'], 'crm.read', false)).toBe(false)
    expect(hasPermission(['*'], 'sales.order.manage', false)).toBe(true)
    expect(hasPermission(['crm.*'], 'crm.deal.manage', false)).toBe(true)
    expect(hasPermission(['crm.read'], 'crm.deal.manage', false)).toBe(false)
    expect(hasPermission(['books.*'], 'books.period.lock', false)).toBe(true)
    expect(hasPermission(['books.read'], 'books.journal.post', false)).toBe(false)
    expect(hasPermission(['*'], 'books.period.lock', false)).toBe(true)
    expect(hasPermission(undefined, 'books.read', false)).toBe(false)
  })
})
