import { describe, expect, it, vi } from 'vitest'
import { render } from '@testing-library/react'
import { ToastProvider, useToast, useToastClearance } from './Toast'

function SaveBar({ active }: { active: boolean }) {
  const bar = useToastClearance(active)
  return <div ref={bar}>Save changes</div>
}

function Toaster() {
  const { toast } = useToast()
  return (
    <button type="button" onClick={() => toast({ title: 'Settings saved' })}>
      save
    </button>
  )
}

const lift = () => document.documentElement.style.getPropertyValue('--owletly-toast-lift')

describe('toasts and sticky action bars (BUG-0734)', () => {
  it('lifts the toast stack by the bar’s height while the bar is shown, and drops the lift after', () => {
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({ height: 56.4 } as DOMRect)
    const { rerender, unmount, getByRole } = render(
      <ToastProvider>
        <Toaster />
        <SaveBar active={false} />
      </ToastProvider>,
    )
    expect(lift()).toBe('')
    rerender(
      <ToastProvider>
        <Toaster />
        <SaveBar active />
      </ToastProvider>,
    )
    expect(lift()).toBe('57px')
    getByRole('button', { name: 'save' }).click()
    const region = document.querySelector<HTMLElement>('[aria-live="polite"][popover]')!
    expect(region.style.inset).toContain('var(--owletly-toast-lift, 0px)')
    unmount()
    expect(lift()).toBe('')
    vi.restoreAllMocks()
  })
})
