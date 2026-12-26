import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { ChartTable, ChartToggle, useChartWidth, type ChartWidthOptions } from './chart'

// The chart frame of checkout, pulse, shield and billing (compaction R3, kb/architecture/compaction.md §16).

type Fire = (width: number) => void
const observed: { el: Element; fire: Fire }[] = []
class StubObserver {
  constructor(private cb: ResizeObserverCallback) {}
  observe(el: Element) {
    observed.push({ el, fire: (width) => this.cb([{ contentRect: { width } } as ResizeObserverEntry], this as unknown as ResizeObserver) })
  }
  disconnect() {}
  unobserve() {}
}
afterEach(() => {
  observed.length = 0
  vi.unstubAllGlobals()
})

function Probe({ min, opts }: { min: number; opts?: ChartWidthOptions }) {
  const [ref, width] = useChartWidth(min, opts)
  return (
    <div ref={ref} data-testid="box">
      {width}
    </div>
  )
}

describe('useChartWidth', () => {
  it('starts at its initial width and follows the observed width, never below min', () => {
    vi.stubGlobal('ResizeObserver', StubObserver)
    render(<Probe min={280} />)
    expect(screen.getByTestId('box')).toHaveTextContent('640')
    act(() => observed[0]!.fire(900.4))
    expect(screen.getByTestId('box')).toHaveTextContent('900')
    act(() => observed[0]!.fire(100))
    expect(screen.getByTestId('box')).toHaveTextContent('280')
  })

  it('measures on mount when asked (pulse), from the initial width given', () => {
    vi.stubGlobal('ResizeObserver', StubObserver)
    const spy = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({ width: 512.6 } as DOMRect)
    render(<Probe min={240} opts={{ measure: true, initial: 300 }} />)
    expect(screen.getByTestId('box')).toHaveTextContent('513')
    spy.mockRestore()
  })

  it('observes the new element after the table view only when `watch` follows the view (billing)', async () => {
    vi.stubGlobal('ResizeObserver', StubObserver)
    function Switching({ watch }: { watch: boolean }) {
      const [table, setTable] = useState(false)
      const [ref, width] = useChartWidth(280, watch ? { watch: table } : {})
      return (
        <>
          <button onClick={() => setTable((t) => !t)}>switch</button>
          {table ? <p>table</p> : <div ref={ref}>{width}</div>}
        </>
      )
    }
    const { unmount } = render(<Switching watch />)
    await userEvent.click(screen.getByText('switch'))
    await userEvent.click(screen.getByText('switch'))
    expect(observed).toHaveLength(2)
    unmount()
    observed.length = 0
    render(<Switching watch={false} />)
    await userEvent.click(screen.getByText('switch'))
    await userEvent.click(screen.getByText('switch'))
    expect(observed).toHaveLength(1)
  })

  it('keeps its initial width where there is no ResizeObserver', () => {
    vi.stubGlobal('ResizeObserver', undefined)
    render(<Probe min={280} />)
    expect(screen.getByTestId('box')).toHaveTextContent('640')
  })
})

describe('ChartToggle', () => {
  it('says which view it switches to and is pressed on the table', async () => {
    const onToggle = vi.fn()
    const { rerender } = render(<ChartToggle table={false} onToggle={onToggle} />)
    const b = screen.getByRole('button', { name: 'Show as table' })
    expect(b).toHaveAttribute('aria-pressed', 'false')
    expect(b).toHaveClass('hover:text-fg')
    expect(b).not.toHaveClass('outline-none')
    await userEvent.click(b)
    expect(onToggle).toHaveBeenCalledOnce()
    rerender(<ChartToggle table onToggle={onToggle} ring="focus-visible:ring-[var(--area-ink)]" />)
    const t = screen.getByRole('button', { name: 'Show chart' })
    expect(t).toHaveAttribute('aria-pressed', 'true')
    expect(t).toHaveClass('outline-none', 'focus-visible:ring-2', 'focus-visible:ring-[var(--area-ink)]')
  })
})

describe('ChartTable', () => {
  it('captions the table, aligns the first column left and the figures right, and scrolls within its height', () => {
    render(
      <ChartTable caption="Per day" head={['Day', 'Sent', 'Ordered']} maxHeight="max-h-80">
        <tr>
          <th scope="row">1 Dec</th>
          <td>3</td>
          <td>1</td>
        </tr>
      </ChartTable>,
    )
    const table = screen.getByRole('table', { name: 'Per day' })
    const cols = screen.getAllByRole('columnheader')
    expect(cols.map((c) => c.textContent)).toEqual(['Day', 'Sent', 'Ordered'])
    expect(cols[0]).toHaveClass('text-left')
    expect(cols[1]).toHaveClass('text-right')
    expect(cols[2]).toHaveClass('text-right')
    expect(table.parentElement).toHaveClass('max-h-80', 'overflow-auto')
    expect(screen.getByRole('rowheader', { name: '1 Dec' })).toBeInTheDocument()
  })
})
