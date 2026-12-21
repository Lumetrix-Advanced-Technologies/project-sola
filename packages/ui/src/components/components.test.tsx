import { describe, expect, it, vi } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { DataTable, type Column } from './DataTable'
import { ConfirmDialog } from './Dialog'
import { Money } from './Money'
import { scoreCommand } from './CommandPalette'
import { StatusPill, OrderStatusPill } from './Badge'
import { Menu } from './Menu'
import { Avatar, initials } from './misc'
import { PageHeader } from './PageHeader'

interface Row {
  id: string
  name: string
  total: number | null
}
const rows: Row[] = [
  { id: 'a', name: 'Rahim', total: 300 },
  { id: 'b', name: 'Karim', total: null },
  { id: 'c', name: 'Nadia', total: 1200 },
]
const columns: Column<Row>[] = [
  { id: 'name', header: 'Customer', accessor: (r) => r.name, sortable: true },
  { id: 'total', header: 'Total', accessor: (r) => r.total, sortable: true, align: 'right' },
]

describe('<DataTable>', () => {
  it('positions its scroller so sr-only header text is clipped by it, not by the page (no sideways scroll on phones)', () => {
    const withActions: Column<Row>[] = [...columns, { id: 'act', header: <span className="sr-only">Actions</span>, cell: () => null }]
    render(<DataTable columns={withActions} rows={rows} getRowId={(r) => r.id} />)
    const scroller = screen.getByRole('table').parentElement!
    expect(scroller).toHaveClass('owletly-scroll', 'overflow-x-auto', 'relative')
    // the absolutely positioned sr-only header's nearest positioned ancestor is that scroller
    expect(screen.getByText('Actions').closest('.relative')).toBe(scroller)
  })

  it('sorts asc → desc → off and keeps missing values last in both directions', async () => {
    const user = userEvent.setup()
    render(<DataTable columns={columns} rows={rows} getRowId={(r) => r.id} />)
    const names = () => screen.getAllByRole('row').slice(1).map((r) => within(r).getAllByRole('cell')[0]!.textContent)
    const totalBtn = screen.getByRole('button', { name: 'Total' })
    await user.click(totalBtn)
    expect(names()).toEqual(['Rahim', 'Nadia', 'Karim'])
    expect(screen.getByRole('columnheader', { name: 'Total' })).toHaveAttribute('aria-sort', 'ascending')
    await user.click(totalBtn)
    expect(names()).toEqual(['Nadia', 'Rahim', 'Karim'])
    await user.click(totalBtn)
    expect(names()).toEqual(['Rahim', 'Karim', 'Nadia'])
  })

  it('row click + keyboard, empty state, skeleton and load more', async () => {
    const user = userEvent.setup()
    const onRowClick = vi.fn()
    const onLoadMore = vi.fn()
    const { rerender } = render(
      <DataTable columns={columns} rows={rows} getRowId={(r) => r.id} onRowClick={onRowClick} hasMore onLoadMore={onLoadMore} />,
    )
    await user.click(screen.getByText('Nadia'))
    expect(onRowClick).toHaveBeenLastCalledWith(rows[2])
    screen.getByText('Rahim').closest('tr')!.focus()
    await user.keyboard('{Enter}')
    expect(onRowClick).toHaveBeenLastCalledWith(rows[0])
    await user.click(screen.getByRole('button', { name: 'Load more' }))
    expect(onLoadMore).toHaveBeenCalled()

    rerender(<DataTable columns={columns} rows={[]} getRowId={(r) => r.id} empty={<p>No orders yet</p>} />)
    expect(screen.getByText('No orders yet')).toBeInTheDocument()
    rerender(<DataTable columns={columns} rows={undefined} loading getRowId={(r) => r.id} />)
    expect(screen.getAllByRole('row')).toHaveLength(7) // header + 6 skeleton rows
  })
})

describe('<ConfirmDialog>', () => {
  it('requires typing the confirmation text for dangerous actions', async () => {
    const user = userEvent.setup()
    const onConfirm = vi.fn()
    const onClose = vi.fn()
    render(
      <ConfirmDialog open onClose={onClose} onConfirm={onConfirm} tone="danger" title="Engage kill switch" requireText="shield" confirmLabel="Engage" />,
    )
    const confirm = screen.getByRole('button', { name: 'Engage' })
    expect(confirm).toBeDisabled()
    await user.type(screen.getByLabelText(/to confirm/), 'shiel')
    expect(confirm).toBeDisabled()
    await user.type(screen.getByLabelText(/to confirm/), 'd')
    expect(confirm).toBeEnabled()
    await user.click(confirm)
    expect(onConfirm).toHaveBeenCalledTimes(1)
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('shows the error and stays open when onConfirm rejects', async () => {
    const user = userEvent.setup()
    const onClose = vi.fn()
    render(<ConfirmDialog open onClose={onClose} onConfirm={() => Promise.reject(new Error('module_killed'))} title="Retry job" />)
    await user.click(screen.getByRole('button', { name: 'Confirm' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('module_killed')
    expect(onClose).not.toHaveBeenCalled()
  })
})

describe('<Money>', () => {
  it('renders minor units and degrades on bad data instead of throwing', () => {
    render(
      <>
        <Money minor={12345678} data-testid="m1" />
        <Money minor="9007199254740993" data-testid="m2" />
        <Money minor="12.5" data-testid="m3" />
        <Money minor={42000000} compact data-testid="m4" />
      </>,
    )
    expect(screen.getByTestId('m1')).toHaveTextContent('৳1,23,456.78')
    expect(screen.getByTestId('m2')).toHaveTextContent('৳9,00,71,99,25,47,409.93')
    expect(screen.getByTestId('m3')).toHaveTextContent('—')
    expect(screen.getByTestId('m4')).toHaveTextContent('৳4.2 lakh')
    expect(screen.getByTestId('m4')).toHaveAttribute('title', '৳4,20,000.00')
  })
})

describe('status pills', () => {
  it('always pair colour with an icon and words', () => {
    render(
      <>
        <StatusPill status="degraded" />
        <OrderStatusPill status="advance_required" />
        <OrderStatusPill status="some_future_status" />
      </>,
    )
    expect(screen.getByText('Degraded')).toBeInTheDocument()
    expect(screen.getByText('Advance required')).toBeInTheDocument()
    expect(screen.getByText('some future status')).toBeInTheDocument()
  })
})

describe('scoreCommand', () => {
  it('prefers prefix, then word, then substring, then subsequence', () => {
    const s = (label: string, q: string) => scoreCommand({ label }, q)
    expect(s('Stock › Products', 'stock')).toBeGreaterThan(s('Restock rules', 'stock'))
    expect(s('Books › Journals', 'jour')).toBe(60)
    expect(s('Restock rules', 'stock')).toBe(40)
    expect(s('Stock', 'stk')).toBe(10)
    expect(s('Books', 'zz')).toBe(0)
  })
})

describe('<Menu>', () => {
  it('keeps its popup absolutely positioned even inside frames that position every scroller', async () => {
    const user = userEvent.setup()
    render(
      <div className="[&_.owletly-scroll]:relative">
        <Menu items={[{ id: 'a', label: 'Pause syncing', onSelect: () => {} }]} trigger={(p) => <button {...p}>More</button>} />
      </div>,
    )
    await user.click(screen.getByRole('button', { name: 'More' }))
    // `absolute!` (important) beats the frame's `.x .owletly-scroll { position: relative }`, which has higher specificity
    expect(screen.getByRole('menu')).toHaveClass('absolute!')
    expect(screen.getByRole('menu')).not.toHaveClass('absolute')
  })
})

describe('<PageHeader>', () => {
  // BUG-0244: a shrink-0 wrapper kept its max-content width, so two long actions pushed a 375 px page sideways
  it('lets its actions wrap on a narrow screen instead of widening the page', () => {
    render(
      <PageHeader
        title="T"
        actions={
          <>
            <button>One long action</button>
            <button>Another long action</button>
          </>
        }
      />,
    )
    const wrapper = screen.getByRole('button', { name: 'One long action' }).parentElement!
    expect(wrapper).toHaveClass('flex-wrap', 'min-w-0', 'max-w-full')
    expect(wrapper).not.toHaveClass('shrink-0')
    // the row it sits in wraps too, so the actions move under the title when both do not fit on one line
    expect(wrapper.parentElement).toHaveClass('flex-wrap')
  })
})

describe('initials', () => {
  // BUG-0301: "Shuvo (prank orders)" showed the avatar "S("
  it('initials ignore punctuation and parentheticals', () => {
    expect(initials('Shuvo (prank orders)')).toBe('S')
    expect(initials('Shuvo (prank')).toBe('S')
    expect(initials('Rahim Uddin')).toBe('RU')
    expect(initials('  rahim   uddin  ')).toBe('RU')
    expect(initials('a.b@x.example')).toBe('AB')
    expect(initials('"Karim" & Sons')).toBe('KS')
    expect(initials("O'Brien Pat")).toBe('OP')
    expect(initials('Mary-Jane Watson')).toBe('MJ')
    // Bengali: the vowel signs and the hasanta are marks inside the word, not separators
    expect(initials('রহিম উদ্দিন')).toBe('রউ')
    expect(initials('রিনা’স ক্লোজেট')).toBe('রক')
    // …and so are the zero-width joiner and non-joiner Bengali spells inside a word (র‍্য is র + ZWJ + ্ + য), the
    // soft hyphen and the word joiner; splitting on them took a letter from the middle of the first word
    expect(initials('ব্র\u200D্যাক ব্যাংক')).toBe('বব')
    expect(initials('র\u200D্যাংগস ইলেকট্রনিক্স')).toBe('রই')
    expect(initials('র\u200D্যাব')).toBe('র')
    expect(initials('শ্রী\u200Cকান্ত দাস')).toBe('শদ')
    expect(initials('Donau\u00ADdampf Shop')).toBe('DS')
    expect(initials('Nord\u2060Wind Traders')).toBe('NT')
    expect(initials('Rina\u200BCloset')).toBe('RC') // a zero-width space still separates
    expect(initials('(x)')).toBe('·')
    expect(initials('')).toBe('·')
  })
  it('the avatar shows them', () => {
    const { container } = render(<Avatar name="Shuvo (prank orders)" />)
    expect(container).toHaveTextContent(/^S$/)
  })
})
