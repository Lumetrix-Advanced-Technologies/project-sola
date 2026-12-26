import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { DailyChart as CheckoutDailyChart } from '../modules/checkout/components/Charts'
import { DailyChart as PulseDailyChart } from '../modules/pulse/components/charts'
import { RefusalTrend } from '../modules/shield/components/Charts'

// The daily charts of checkout, pulse and shield follow the window after "Show as table" and back (compaction R4,
// kb/architecture/compaction.md §17): the chart is a new element then, and useChartWidth observes it only when its
// `watch` follows the table switch. Before R4 these three kept the width they had until the page remounted.

const observed: { el: Element; fire: (width: number) => void }[] = []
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

const charts = {
  'checkout’s daily chart': () => <CheckoutDailyChart rows={[{ key: '2026-12-01', issued: 3, opened: 2, submitted: 1, expired: 0, revoked: 0 }]} />,
  'pulse’s daily chart': () => (
    <PulseDailyChart
      days={['2026-12-01', '2026-12-02']}
      series={[{ key: 'gmv', label: 'Sales', values: [100, 200], color: 'var(--color-chart-1)', kind: 'column' }]}
      format={String}
      formatAxis={String}
      summary="Sales per day"
      caption="Sales per day"
    />
  ),
  'shield’s refusal trend': () => <RefusalTrend points={[{ label: 'W1', finished: 10, refused: 2, rate: 0.2 }, { label: 'W2', finished: 8, refused: 1, rate: 0.125 }]} />,
}

describe('a chart after its table view', () => {
  for (const [name, chart] of Object.entries(charts)) {
    it(`${name} follows its width again`, async () => {
      vi.stubGlobal('ResizeObserver', StubObserver)
      const { container } = render(chart())
      const svg = () => container.querySelector('svg[width]')!
      act(() => observed.at(-1)!.fire(700))
      expect(svg()).toHaveAttribute('width', '700')
      await userEvent.click(screen.getByRole('button', { name: 'Show as table' }))
      await userEvent.click(screen.getByRole('button', { name: 'Show chart' }))
      // the chart drawn again is observed again, and follows a resize
      expect(observed.at(-1)!.el).toBe(svg().parentElement)
      act(() => observed.at(-1)!.fire(520))
      expect(svg()).toHaveAttribute('width', '520')
    })
  }
})
