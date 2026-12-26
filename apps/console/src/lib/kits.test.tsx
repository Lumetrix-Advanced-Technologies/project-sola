import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, render, renderHook, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { Input } from '@owletly/ui'
import { useNow } from './hooks'
import { BackLink } from '../shell/AreaFrame'
import { FilterCell } from '../modules/books/components/controls'

// The console's R3 kits (kb/architecture/compaction.md §16) that replaced copies no test covered.
afterEach(() => vi.useRealTimers())

describe('useNow (six copies: closer, connect, live, shield, stock, settings)', () => {
  it('ticks every interval while active, and holds still while not', () => {
    vi.useFakeTimers({ now: 1_000 })
    const { result, rerender } = renderHook(({ active }) => useNow(1_000, active), { initialProps: { active: true } })
    expect(result.current).toBe(1_000)
    act(() => void vi.advanceTimersByTime(1_000))
    expect(result.current).toBe(2_000)
    rerender({ active: false })
    act(() => void vi.advanceTimersByTime(5_000))
    expect(result.current).toBe(2_000)
  })
})

it('BackLink keeps each of its three looks', () => {
  render(
    <MemoryRouter>
      <BackLink to="/billing">Billing</BackLink>
      <BackLink to="/apps" look="quiet">Apps & channels</BackLink>
      <BackLink to="/crm" look="record">Contacts</BackLink>
    </MemoryRouter>,
  )
  expect(screen.getByRole('link', { name: 'Billing' })).toHaveAttribute('href', '/billing')
  expect(screen.getByRole('link', { name: 'Apps & channels' })).toHaveClass('text-fg-subtle', 'focus-visible:rounded-xs')
  expect(screen.getByRole('link', { name: 'Contacts' })).toHaveClass('gap-1.5', 'rounded-sm')
})

it("FilterCell's label names its control", () => {
  render(
    <FilterCell id="q" label="Search" className="w-40">
      <Input id="q" />
    </FilterCell>,
  )
  expect(screen.getByLabelText('Search').parentElement).toHaveClass('w-40')
})
