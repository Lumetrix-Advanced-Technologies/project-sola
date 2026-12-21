import { describe, expect, it } from 'vitest'
import { render, screen } from '@testing-library/react'
import { KeyValue } from './KeyValue'

const items = [
  { label: 'Updates from Daraz', value: 'Registered 3 minutes ago' },
  { label: 'Books clearing account', value: '1150', mono: true },
  { label: 'Account id', value: 'shop-7781', mono: true, copy: 'shop-7781' },
  { label: 'Currency', value: null },
]

/** What clips a label to one line with an ellipsis (the 375 px "Books clearing a…" bug). */
const CLIPS = /(^|\s)(truncate|text-ellipsis|whitespace-nowrap|overflow-hidden|line-clamp-\d+)(\s|$)/

describe('<KeyValue>', () => {
  it('never truncates a label: long labels wrap (the connect Overview at 375 px)', () => {
    render(<KeyValue items={items} columns={2} />)
    for (const label of ['Updates from Daraz', 'Books clearing account']) {
      const dt = screen.getByText(label)
      expect(dt.tagName).toBe('DT')
      expect(dt.className).not.toMatch(CLIPS)
      expect(dt.className).toMatch(/(^|\s)break-words(\s|$)/)
    }
  })

  it('stacks the label above its value when a row is too narrow for both, side by side otherwise', () => {
    const { container } = render(<KeyValue items={items} />)
    const rows = container.querySelectorAll('dl > div')
    expect(rows).toHaveLength(items.length)
    for (const row of rows) {
      const [dt, dd] = [row.querySelector('dt')!, row.querySelector('dd')!]
      // a wrapping flex row, not a fixed two-column grid: the value moves under the label when they do not fit
      expect(row.className).toMatch(/(^|\s)flex(\s|$)/)
      expect(row.className).toMatch(/(^|\s)flex-wrap(\s|$)/)
      expect(row.className).not.toMatch(/grid-cols-/)
      // side by side: the label column is 40% of the row (at least 112 px) whatever the text, so labels align;
      // the value needs 12rem, otherwise it wraps under the label and both take the full row
      expect(dt.className).toContain('basis-[max(112px,40%)]')
      expect(dd.className).toContain('basis-48')
      expect(dt.className).toMatch(/(^|\s)grow(\s|$)/)
      expect(dd.className).toContain('grow-[999]')
      for (const el of [dt, dd]) expect(el.className).toMatch(/(^|\s)min-w-0(\s|$)/)
    }
  })

  it('keeps what other pages rely on: two columns from sm, mono values, copy buttons, a dash for no value', () => {
    const { container } = render(<KeyValue items={items} columns={2} className="mt-2" />)
    const dl = container.querySelector('dl')!
    expect(dl.className).toMatch(/(^|\s)sm:grid-cols-2(\s|$)/)
    expect(dl.className).toMatch(/(^|\s)mt-2(\s|$)/)
    expect(screen.getByText('1150').closest('dd')!.className).toMatch(/font-mono/)
    expect(screen.getByRole('button', { name: /copy/i })).toBeInTheDocument()
    expect(screen.getByText('Currency').nextElementSibling).toHaveTextContent('—')
    expect(render(<KeyValue items={items} />).container.querySelector('dl')!.className).not.toMatch(/grid-cols-2/)
  })
})
