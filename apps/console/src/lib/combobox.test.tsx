import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useCombobox } from './combobox'

const ITEMS = [{ id: 'a', name: 'Alpha' }, { id: 'b', name: 'Beta' }]

function Picker({ onPick, onOuterKey }: { onPick: (id: string) => void; onOuterKey?: (key: string) => void }) {
  const cb = useCombobox()
  const { input, option } = cb.bind(ITEMS, (it) => onPick(it.id))
  return (
    <div onKeyDown={(e) => onOuterKey?.(e.key)}>
      <input aria-label="Find" {...input} onChange={cb.typed} />
      {cb.open ? (
        <ul id={cb.listId} role="listbox">
          {ITEMS.map((it, i) => (
            <li key={it.id} {...option(it, i)}>
              {it.name}
            </li>
          ))}
        </ul>
      ) : null}
    </div>
  )
}

describe('useCombobox (live, stock and supplier pickers)', () => {
  it('opens on focus, moves with the arrows without passing the ends, picks with Enter', async () => {
    const onPick = vi.fn()
    render(<Picker onPick={onPick} />)
    await userEvent.click(screen.getByLabelText('Find'))
    expect(screen.getByRole('combobox')).toHaveAttribute('aria-expanded', 'true')
    await userEvent.keyboard('{ArrowDown}{ArrowDown}{ArrowDown}')
    expect(screen.getByRole('option', { name: 'Beta' })).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByRole('combobox').getAttribute('aria-activedescendant')).toBe(screen.getByRole('option', { name: 'Beta' }).id)
    await userEvent.keyboard('{ArrowUp}{ArrowUp}{Enter}')
    expect(onPick).toHaveBeenLastCalledWith('a')
  })

  it('closes on Escape without letting it reach a dialog around it, and picks on mouse-down', async () => {
    const onPick = vi.fn()
    const onOuterKey = vi.fn()
    render(<Picker onPick={onPick} onOuterKey={onOuterKey} />)
    await userEvent.click(screen.getByLabelText('Find'))
    fireEvent.mouseDown(screen.getByRole('option', { name: 'Beta' }))
    expect(onPick).toHaveBeenLastCalledWith('b')
    await userEvent.keyboard('{Escape}')
    expect(screen.queryByRole('listbox')).toBeNull()
    expect(onOuterKey).not.toHaveBeenCalledWith('Escape')
  })
})
