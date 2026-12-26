import { useEffect, useRef, useState, type ReactNode } from 'react'

// The frame the console's charts share (compaction R3, kb/architecture/compaction.md §16): the width a chart draws at
// (in real pixels, so its text never scales), the "Show as table" switch and the table that carries the same numbers.

export interface ChartWidthOptions {
  /** The width before the first measurement. Default 640. */
  initial?: number
  /** Measure once on mount, before the first resize is observed (pulse's charts). */
  measure?: boolean
  /** Observe again when this changes: the element is a new one after the table view (every chart passes its table switch). */
  watch?: unknown
}

/** The width of the element the ref is on, at least `min`, tracked with a ResizeObserver from mount. */
export function useChartWidth<T extends HTMLElement = HTMLDivElement>(min: number, { initial = 640, measure = false, watch }: ChartWidthOptions = {}) {
  const ref = useRef<T>(null)
  const [width, setWidth] = useState(initial)
  useEffect(() => {
    const el = ref.current
    if (!el || typeof ResizeObserver === 'undefined') return
    if (measure) setWidth(Math.max(min, Math.round(el.getBoundingClientRect().width)))
    const ro = new ResizeObserver(([e]) => e && setWidth(Math.max(min, Math.round(e.contentRect.width))))
    ro.observe(el)
    return () => ro.disconnect()
  }, [min, measure, watch])
  return [ref, width] as const
}

/** The switch between a chart and its table; `ring` is the focus ring's colour (the area's ink), when it has one. */
export function ChartToggle({ table, onToggle, ring }: { table: boolean; onToggle: () => void; ring?: string }) {
  return (
    <button
      type="button"
      onClick={onToggle}
      aria-pressed={table}
      className={`rounded-sm text-xs text-fg-muted underline decoration-line-strong underline-offset-4 ${ring ? `outline-none hover:text-fg focus-visible:ring-2 ${ring}` : 'hover:text-fg'}`}
    >
      {table ? 'Show chart' : 'Show as table'}
    </button>
  )
}

/**
 * A chart's table view: scrolls within `maxHeight` with its header row in view, the caption for screen readers. `head`
 * names the columns: the first (the row's own header: the day, the week) left-aligned, the figures right-aligned.
 */
export function ChartTable({ caption, head, children, maxHeight = 'max-h-72' }: { caption: ReactNode; head: ReactNode[]; children: ReactNode; maxHeight?: string }) {
  return (
    <div className={`owletly-scroll relative ${maxHeight} overflow-auto rounded-md border border-line`}>
      <table className="w-full text-sm">
        <caption className="sr-only">{caption}</caption>
        <thead className="sticky top-0 bg-surface-2 text-xs text-fg-subtle">
          <tr>
            {head.map((h, i) => (
              <th key={i} scope="col" className={`px-3 py-1.5 ${i ? 'text-right' : 'text-left'} font-medium`}>
                {h}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>{children}</tbody>
      </table>
    </div>
  )
}
