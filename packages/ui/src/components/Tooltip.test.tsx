import { describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen } from '@testing-library/react'
import { Tooltip } from './Tooltip'

describe('<Tooltip>', () => {
  it('appears after the delay, describes its trigger, and hides on leave or Escape', () => {
    vi.useFakeTimers()
    try {
      const onEnter = vi.fn()
      render(
        <Tooltip content="Collapse sidebar" delay={200}>
          <button type="button" onMouseEnter={onEnter}>
            Toggle
          </button>
        </Tooltip>,
      )
      const btn = screen.getByRole('button', { name: 'Toggle' })
      fireEvent.mouseEnter(btn)
      expect(onEnter).toHaveBeenCalledOnce() // the child's own handler still runs
      act(() => vi.advanceTimersByTime(150))
      expect(screen.queryByRole('tooltip')).toBeNull()
      act(() => vi.advanceTimersByTime(60))
      expect(screen.getByRole('tooltip')).toHaveTextContent('Collapse sidebar')
      expect(btn).toHaveAttribute('aria-describedby', screen.getByRole('tooltip').id)

      fireEvent.mouseLeave(btn)
      expect(screen.queryByRole('tooltip')).toBeNull()

      fireEvent.focus(btn)
      act(() => vi.advanceTimersByTime(250))
      expect(screen.getByRole('tooltip')).toBeInTheDocument()
      fireEvent.keyDown(btn, { key: 'Escape' })
      expect(screen.queryByRole('tooltip')).toBeNull()
    } finally {
      vi.useRealTimers()
    }
  })

  it('cancels a pending tooltip when the pointer leaves before the delay', () => {
    vi.useFakeTimers()
    try {
      render(
        <Tooltip content="Hint" delay={200}>
          <button type="button">Target</button>
        </Tooltip>,
      )
      const btn = screen.getByRole('button')
      fireEvent.mouseEnter(btn)
      act(() => vi.advanceTimersByTime(100))
      fireEvent.mouseLeave(btn)
      act(() => vi.advanceTimersByTime(500))
      expect(screen.queryByRole('tooltip')).toBeNull()
    } finally {
      vi.useRealTimers()
    }
  })
})
