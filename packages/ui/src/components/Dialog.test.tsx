import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { StrictMode, useState } from 'react'
import { Dialog } from './Dialog'

/**
 * jsdom has no showModal / close. This stand-in behaves like a browser for what useModal relies on: showModal sets
 * `open`, close() clears it and fires `close`. `esc(d, cancelable)` replays an Esc the way Chrome's CloseWatcher does:
 * a cancel event, and when that is not cancelable (a second Esc with no click in between) or not prevented, a close.
 */
const proto = HTMLDialogElement.prototype as unknown as { showModal?: () => void; close?: () => void }
let showModal: ReturnType<typeof vi.fn>

beforeEach(() => {
  showModal = vi.fn(function (this: HTMLDialogElement) {
    this.setAttribute('open', '')
  })
  proto.showModal = showModal as unknown as () => void
  proto.close = function (this: HTMLDialogElement) {
    if (!this.hasAttribute('open')) return
    this.removeAttribute('open')
    this.dispatchEvent(new Event('close'))
  }
})
afterEach(() => {
  delete proto.showModal
  delete proto.close
  vi.useRealTimers()
})

function esc(d: HTMLElement, cancelable: boolean) {
  const cancel = new Event('cancel', { cancelable })
  act(() => {
    d.dispatchEvent(cancel)
  })
  if (!cancel.defaultPrevented) act(() => (d as HTMLDialogElement).close())
}

const dialogOf = () => screen.getByRole('dialog', { hidden: true })

describe('<Dialog> and the browser closing it on its own', () => {
  it('stays shown after a second, non-cancelable Esc while the owner keeps it open (one-time secret)', () => {
    const onClose = vi.fn()
    render(
      <Dialog open onClose={onClose} title="Key created" lockedReason="Tick the box to close." dismissible={false}>
        secret
      </Dialog>,
    )
    const d = dialogOf()
    expect(d).toHaveAttribute('open')
    esc(d, true) // first Esc: prevented
    expect(d).toHaveAttribute('open')
    esc(d, false) // second Esc: Chrome closes it despite preventDefault
    expect(d).toHaveAttribute('open') // shown again
    expect(showModal).toHaveBeenCalledTimes(2)
    expect(onClose).not.toHaveBeenCalled()
    expect(screen.getByRole('alert', { hidden: true })).toHaveTextContent('Tick the box to close.')
  })

  it('closes for good when the owner accepts the Esc', () => {
    function Host() {
      const [open, setOpen] = useState(true)
      return (
        <>
          <Dialog open={open} onClose={() => setOpen(false)} title="Edit" />
          <p>{open ? 'open' : 'closed'}</p>
        </>
      )
    }
    render(<Host />)
    esc(dialogOf(), false)
    expect(screen.getByText('closed')).toBeInTheDocument()
    expect(screen.queryByRole('dialog', { hidden: true })).toBeNull()
    expect(showModal).toHaveBeenCalledTimes(1)
  })

  it('asks the owner once when something else closes it, and shows it again if the owner declines', () => {
    vi.useFakeTimers()
    const onClose = vi.fn()
    render(<Dialog open onClose={onClose} title="Busy" />)
    const d = dialogOf() as HTMLDialogElement
    act(() => d.close()) // e.g. a <form method="dialog">: no cancel event first
    expect(onClose).toHaveBeenCalledTimes(1)
    act(() => vi.runOnlyPendingTimers())
    expect(d).toHaveAttribute('open')
  })
})

describe('<Dialog> in strict mode, with the browser’s queued close event', () => {
  it('does not take the first effect run’s close (fired after the dialog was shown again) for the owner’s', () => {
    vi.useFakeTimers()
    // browsers fire `close` from a queued task, not inside close()
    proto.close = function (this: HTMLDialogElement) {
      if (!this.hasAttribute('open')) return
      this.removeAttribute('open')
      setTimeout(() => this.dispatchEvent(new Event('close')), 0)
    }
    const onClose = vi.fn()
    render(
      <StrictMode>
        <Dialog open onClose={onClose} title="Create an API key" />
      </StrictMode>,
    )
    act(() => vi.runAllTimers())
    expect(onClose).not.toHaveBeenCalled()
    expect(dialogOf()).toHaveAttribute('open')
  })
})

describe('<Dialog lockedReason>', () => {
  it('ignores the X and the backdrop while locked and says why; closes normally once unlocked', async () => {
    const user = userEvent.setup()
    const onClose = vi.fn()
    const { rerender } = render(
      <Dialog open onClose={onClose} title="Signing secret" lockedReason="Tick “I have copied it” to close: it is shown only once.">
        body
      </Dialog>,
    )
    const x = screen.getByRole('button', { name: 'Close', hidden: true })
    expect(x).toHaveAttribute('aria-disabled', 'true')
    expect(x).toHaveAttribute('title', 'Tick “I have copied it” to close: it is shown only once.')
    expect(screen.queryByRole('alert', { hidden: true })).toBeNull()
    await user.click(x)
    fireEvent.mouseDown(dialogOf())
    expect(onClose).not.toHaveBeenCalled()
    expect(screen.getByRole('alert', { hidden: true })).toHaveTextContent('shown only once')

    rerender(
      <Dialog open onClose={onClose} title="Signing secret">
        body
      </Dialog>,
    )
    expect(screen.queryByRole('alert', { hidden: true })).toBeNull()
    expect(x).not.toHaveAttribute('aria-disabled')
    await user.click(x)
    expect(onClose).toHaveBeenCalledTimes(1)
  })
})
