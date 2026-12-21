import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, render, renderHook, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { OwlLoader } from './OwlLoader'
import { OwlSpinner } from './OwlSpinner'
import { SuccessBurst } from './SuccessBurst'
import { PageTransition, startViewTransition } from './PageTransition'
import { usePrefersReducedMotion } from './reducedMotion'
import { Button, Spinner } from '../components/Button'
import { EmptyState } from '../components/EmptyState'
import { Skeleton, SkeletonText } from '../components/Skeleton'
import { ToastProvider, useToast } from '../components/Toast'
import { Tabs, TabList } from '../components/Tabs'
import { Switch, Checkbox } from '../components/form'
import { AuthLayout } from '../components/AuthLayout'
import { AppShell, SidebarBrand, SidebarHeader } from '../components/AppShell'

type Listener = (e: { matches: boolean }) => void

/** A controllable prefers-reduced-motion media query. */
function mockReducedMotion(initial: boolean) {
  const original = window.matchMedia
  let matches = initial
  const listeners = new Set<Listener>()
  window.matchMedia = ((query: string) => ({
    get matches() {
      return query.includes('prefers-reduced-motion') ? matches : false
    },
    media: query,
    onchange: null,
    addListener: (l: Listener) => listeners.add(l),
    removeListener: (l: Listener) => listeners.delete(l),
    addEventListener: (_: string, l: Listener) => listeners.add(l),
    removeEventListener: (_: string, l: Listener) => listeners.delete(l),
    dispatchEvent: () => false,
  })) as unknown as typeof window.matchMedia
  return {
    set(v: boolean) {
      matches = v
      listeners.forEach((l) => l({ matches: v }))
    },
    restore() {
      window.matchMedia = original
    },
  }
}

afterEach(() => vi.useRealTimers())

describe('usePrefersReducedMotion', () => {
  it('follows the OS setting live', () => {
    const mq = mockReducedMotion(false)
    try {
      const { result } = renderHook(() => usePrefersReducedMotion())
      expect(result.current).toBe(false)
      act(() => mq.set(true))
      expect(result.current).toBe(true)
    } finally {
      mq.restore()
    }
  })
})

describe('<OwlLoader>', () => {
  it('is a busy status with a label, and waits before appearing', () => {
    render(<OwlLoader label="Loading orders" delay={200} />)
    const status = screen.getByRole('status')
    expect(status).toHaveAttribute('aria-busy', 'true')
    expect(status).toHaveTextContent('Loading orders')
    expect(status.style.animationDelay).toBe('200ms')
    expect(status.querySelector('svg.owl')).toHaveAttribute('data-owl', 'look-around')
  })

  it('page variant covers the viewport; inline sits in text; thinking mood for the AI', () => {
    const { rerender } = render(<OwlLoader variant="page" />)
    expect(screen.getByRole('status')).toHaveClass('fixed')
    rerender(<OwlLoader variant="inline" label="Composing reply" mood="thinking" />)
    expect(screen.getByRole('status')).toHaveClass('inline-flex')
    expect(screen.getByRole('status').querySelector('svg.owl')).toHaveAttribute('data-owl', 'thinking')
  })
})

describe('<OwlSpinner> and Button loading', () => {
  it('is decorative unless labelled', () => {
    const { container, rerender } = render(<OwlSpinner />)
    expect(container.querySelector('svg')).toHaveAttribute('aria-hidden', 'true')
    rerender(<OwlSpinner label="Saving" />)
    expect(screen.getByRole('img', { name: 'Saving' })).toBeInTheDocument()
  })

  it('a loading button is busy, disabled and shows the owl spinner (API unchanged)', () => {
    const { container } = render(<Button loading>Save</Button>)
    const btn = screen.getByRole('button', { name: 'Save' })
    expect(btn).toBeDisabled()
    expect(btn).toHaveAttribute('aria-busy', 'true')
    expect(btn).toHaveClass('owl-press')
    expect(container.querySelector('.owl-spinner')).toBeInTheDocument()
  })

  it('Spinner keeps its old props', () => {
    render(<Spinner className="size-5" label="Loading" />)
    expect(screen.getByRole('img', { name: 'Loading' })).toHaveClass('size-5')
  })
})

describe('<SuccessBurst>', () => {
  it('hops once with six particles and reports when done', () => {
    vi.useFakeTimers()
    const onDone = vi.fn()
    const { container } = render(<SuccessBurst label="Order confirmed" onDone={onDone} />)
    expect(container.querySelector('svg.owl')).toHaveAttribute('data-owl', 'happy-hop')
    expect(container.querySelectorAll('.owl-particle')).toHaveLength(6)
    expect(screen.getByRole('status')).toHaveTextContent('Order confirmed')
    act(() => void vi.advanceTimersByTime(700))
    expect(onDone).toHaveBeenCalledTimes(1)
  })

  it('reduced motion: no particles, a still owl, done at once', () => {
    vi.useFakeTimers()
    const mq = mockReducedMotion(true)
    try {
      const onDone = vi.fn()
      const { container } = render(<SuccessBurst onDone={onDone} />)
      expect(container.querySelectorAll('.owl-particle')).toHaveLength(0)
      expect(container.querySelector('svg.owl')).toHaveAttribute('data-owl', 'static')
      act(() => void vi.advanceTimersByTime(1))
      expect(onDone).toHaveBeenCalledTimes(1)
    } finally {
      mq.restore()
    }
  })
})

describe('page transitions', () => {
  it('remounts its children with the entrance class when the key changes', () => {
    function Page({ k }: { k: string }) {
      return (
        <PageTransition transitionKey={k}>
          <Counter />
        </PageTransition>
      )
    }
    function Counter() {
      const [n] = useState(() => Math.random())
      return <span data-testid="n">{n}</span>
    }
    const { rerender, container } = render(<Page k="/a" />)
    const first = screen.getByTestId('n').textContent
    expect(container.firstElementChild).toHaveClass('owl-page')
    rerender(<Page k="/a" />)
    expect(screen.getByTestId('n').textContent).toBe(first)
    rerender(<Page k="/b" />)
    expect(screen.getByTestId('n').textContent).not.toBe(first)
  })

  it('startViewTransition uses the browser API when present, and degrades to a plain update', () => {
    const update = vi.fn()
    startViewTransition(update) // jsdom has no view transitions
    expect(update).toHaveBeenCalledTimes(1)
    const doc = document as unknown as { startViewTransition?: (cb: () => void) => unknown }
    doc.startViewTransition = vi.fn((cb: () => void) => {
      cb()
      return { finished: Promise.resolve() }
    })
    try {
      startViewTransition(update)
      expect(doc.startViewTransition).toHaveBeenCalledTimes(1)
      expect(update).toHaveBeenCalledTimes(2)
      const mq = mockReducedMotion(true)
      startViewTransition(update)
      mq.restore()
      expect(doc.startViewTransition).toHaveBeenCalledTimes(1) // reduced motion skips it
      expect(update).toHaveBeenCalledTimes(3)
    } finally {
      delete doc.startViewTransition
    }
  })
})

describe('updated components keep their APIs', () => {
  it('EmptyState: the sleepy-awake owl on its branch, title, description and action', () => {
    const { container } = render(<EmptyState title="No orders yet" description="Share your checkout link." action={<button>Share link</button>} />)
    expect(screen.getByRole('heading', { name: 'No orders yet' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Share link' })).toBeInTheDocument()
    expect(container.querySelector('svg.owl')).toHaveAttribute('data-owl', 'sleepy-awake')
  })

  it('Skeleton uses the owl sheen; SkeletonText is a busy status', () => {
    const { container } = render(
      <>
        <Skeleton className="h-4" />
        <SkeletonText lines={2} />
      </>,
    )
    expect(container.querySelector('.owl-skeleton')).toHaveAttribute('aria-hidden', 'true')
    expect(screen.getByRole('status', { name: 'Loading' })).toHaveAttribute('aria-busy', 'true')
  })

  it('Toast: a calm owl for success, a hop only for rare wins, icons for errors, and toasts leave before unmounting', async () => {
    const user = userEvent.setup()
    function Fire() {
      const { toast } = useToast()
      return (
        <>
          <button onClick={() => toast({ title: 'Saved', tone: 'ok', duration: 0 })}>ok</button>
          <button onClick={() => toast({ title: 'First order', tone: 'ok', celebrate: true, duration: 0 })}>win</button>
          <button onClick={() => toast({ title: 'Failed', tone: 'down', duration: 0 })}>down</button>
        </>
      )
    }
    render(
      <ToastProvider>
        <Fire />
      </ToastProvider>,
    )
    await user.click(screen.getByRole('button', { name: 'ok' }))
    await user.click(screen.getByRole('button', { name: 'win' }))
    await user.click(screen.getByRole('button', { name: 'down' }))
    const ok = screen.getByText('Saved').closest('.owl-toast')!
    // routine success (and money moments) never hop: the owl blinks next to a success tick (motion.md §1, §5)
    expect(ok.querySelector('svg.owl')).toHaveAttribute('data-owl', 'idle-blink')
    expect(ok.querySelector('svg.lucide-circle-check')).not.toBeNull()
    const win = screen.getByText('First order').closest('.owl-toast')!
    expect(win.querySelector('svg.owl')).toHaveAttribute('data-owl', 'happy-hop')
    // the toast region is a manual popover, which jsdom never opens: query inside it directly
    const down = screen.getByText('Failed').closest('[role="alert"]')!
    expect(down.querySelector('svg.owl')).toBeNull()
    await user.click(ok.querySelector('button[aria-label="Dismiss"]')!)
    expect(ok).toHaveAttribute('data-leaving', 'true')
    await act(async () => {
      await new Promise((r) => setTimeout(r, 200))
    })
    expect(screen.queryByText('Saved')).toBeNull()
  })

  it('Tabs: one sliding indicator; keyboard changes move it instantly', async () => {
    const user = userEvent.setup()
    function T() {
      const [v, setV] = useState('a')
      return (
        <Tabs value={v} onValueChange={setV}>
          <TabList
            aria-label="Sections"
            items={[
              { value: 'a', label: 'Alpha' },
              { value: 'b', label: 'Beta' },
            ]}
          />
        </Tabs>
      )
    }
    const { container } = render(<T />)
    const bar = container.querySelector<HTMLElement>('.owl-tab-indicator')!
    expect(bar).toBeInTheDocument()
    screen.getByRole('tab', { name: 'Alpha' }).focus()
    await user.keyboard('{ArrowRight}')
    expect(screen.getByRole('tab', { name: 'Beta' })).toHaveAttribute('aria-selected', 'true')
  })

  it('Switch and Checkbox carry the spring classes and still work', async () => {
    const user = userEvent.setup()
    const onChange = vi.fn()
    const { container } = render(
      <>
        <Switch checked={false} onCheckedChange={onChange} aria-label="Auto-reply" />
        <Checkbox label="Remember me" />
      </>,
    )
    await user.click(screen.getByRole('switch', { name: 'Auto-reply' }))
    expect(onChange).toHaveBeenCalledWith(true)
    expect(container.querySelector('.owl-switch-thumb')).toBeInTheDocument()
    await user.click(screen.getByRole('checkbox', { name: 'Remember me' }))
    expect(screen.getByRole('checkbox', { name: 'Remember me' })).toBeChecked()
    expect(container.querySelector('.owl-check')).toBeInTheDocument()
  })

  it('AuthLayout: the owl follows the pointer and shuts its eyes for passwords', async () => {
    const user = userEvent.setup()
    const { container } = render(
      <AuthLayout statement="Run your shop from one place." showFamily>
        <label>
          Email <input type="email" />
        </label>
        <label>
          Password <input type="password" />
        </label>
      </AuthLayout>,
    )
    const big = () => container.querySelector('aside svg.owl[aria-hidden="true"]')
    expect(big()).toHaveAttribute('data-owl', 'follow-pointer')
    await user.click(screen.getByLabelText('Password'))
    expect(big()).toHaveAttribute('data-owl', 'shy')
    await user.click(screen.getByLabelText('Email'))
    expect(big()).toHaveAttribute('data-owl', 'follow-pointer')
    expect(screen.getByRole('list', { name: 'Owletly products' }).children).toHaveLength(5)
  })

  it('SidebarBrand: the blinking wordmark, the owl head alone in the collapsed rail', () => {
    const sidebar = (
      <SidebarHeader>
        <SidebarBrand href="/" />
      </SidebarHeader>
    )
    window.localStorage.setItem('brand-test.sidebar', 'expanded')
    const { unmount } = render(<AppShell sidebar={sidebar} storageKey="brand-test.sidebar">page</AppShell>)
    const link = screen.getByRole('link', { name: 'Owletly home' })
    expect(link).toHaveClass('owl-hover-wink')
    expect(link.querySelector('svg.owl')).toHaveAttribute('data-owl', 'idle-blink')
    expect(link.querySelector('.owl-ear')).toBeNull() // the wordmark's owl has no ear tufts
    unmount()
    window.localStorage.setItem('brand-test.sidebar', 'collapsed')
    render(<AppShell sidebar={sidebar} storageKey="brand-test.sidebar">page</AppShell>)
    const rail = screen.getByRole('link', { name: 'Owletly home' })
    expect(rail.querySelectorAll('.owl-ear')).toHaveLength(2) // the owl head
    window.localStorage.removeItem('brand-test.sidebar')
  })
})
