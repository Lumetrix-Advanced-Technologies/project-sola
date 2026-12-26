import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, render, screen } from '@testing-library/react'
import { Wordmark } from './Wordmark'
import { OwlDot, OwlMark, type OwlState } from './OwlMark'
import { ProductBadge, ProductMark } from './ProductIcon'
import { MODULE_PRODUCT, PRODUCTS, PRODUCT_ORDER, isProductId, markColor, productOf } from './products'

/** Make matchMedia report prefers-reduced-motion: reduce until restored. */
function mockReducedMotion(matches: boolean) {
  const original = window.matchMedia
  window.matchMedia = ((query: string) => ({
    matches: query.includes('prefers-reduced-motion') ? matches : false,
    media: query,
    onchange: null,
    addListener: () => {},
    removeListener: () => {},
    addEventListener: () => {},
    removeEventListener: () => {},
    dispatchEvent: () => false,
  })) as unknown as typeof window.matchMedia
  return () => {
    window.matchMedia = original
  }
}

afterEach(() => vi.useRealTimers())

describe('products (D-662 product map)', () => {
  it('maps every module to its Owletly family product', () => {
    const expected: Record<string, string> = {
      books: 'erp', stock: 'erp', shield: 'erp', pulse: 'erp', pos: 'erp',
      crm: 'keeper', sales: 'keeper', closer: 'keeper', checkout: 'keeper', play: 'keeper', pilot: 'keeper',
      live: 'live', try: 'xr', edu: 'edu',
      identity: 'platform', payments: 'platform', billing: 'platform', ops: 'ops',
    }
    expect(MODULE_PRODUCT).toEqual(expected)
    expect(productOf('closer').name).toBe('owlKEEPER')
    expect(productOf('unknown-module').id).toBe('platform')
    expect(PRODUCT_ORDER).toEqual(['erp', 'keeper', 'live', 'edu', 'xr'])
  })

  it('keeps the pre-rebrand ids as aliases of the family product', () => {
    expect(PRODUCTS.books).toBe(PRODUCTS.erp)
    expect(PRODUCTS.closer.name).toBe('owlKEEPER')
    expect(PRODUCTS.try.color).toBe('#7A3EDB') // owlXR violet (founders B-06, 2026-12-07)
    expect(isProductId('shield')).toBe(true)
    expect(isProductId('toString')).toBe(false)
    expect(PRODUCTS.play.id).toBe('keeper')
    expect(markColor('books')).toBe('var(--color-p-erp-mark, #228041)')
    expect(markColor('ops')).toContain('--color-owl')
  })
})

describe('<Wordmark>', () => {
  it('renders Owletly with the owl as its "o" and letters in currentColor', () => {
    const { container } = render(<Wordmark />)
    const svg = screen.getByRole('img', { name: 'Owletly' })
    expect(svg).toHaveAttribute('data-owl', 'static')
    expect(container.querySelector('.owl-face')).toHaveAttribute('fill', 'var(--color-owl, #239588)')
    expect(container.querySelectorAll('path[fill="currentColor"]')).toHaveLength(1)
    expect(container.querySelectorAll('.owl-ear')).toHaveLength(0)
  })

  it('renders the product family and resolves pre-rebrand ids', () => {
    render(
      <>
        <Wordmark product="erp" />
        <Wordmark product="books" />
        <Wordmark product="closer" />
        <Wordmark product="xr" />
        <Wordmark product="ops" />
      </>,
    )
    expect(screen.getAllByRole('img', { name: 'owlERP' })).toHaveLength(2)
    expect(screen.getByRole('img', { name: 'owlKEEPER' })).toBeInTheDocument()
    expect(screen.getByRole('img', { name: 'owlXR' })).toBeInTheDocument()
    expect(screen.getByRole('img', { name: 'Owletly ops' })).toBeInTheDocument()
  })

  it('colours the product owl and suffix with the theme-aware product mark colour', () => {
    const { container } = render(<Wordmark product="live" />)
    const coloured = container.querySelectorAll('[fill="var(--color-p-live-mark, #2450D3)"]')
    expect(coloured.length).toBeGreaterThanOrEqual(2) // face + suffix
  })

  it('adds the ear tufts for the parent mark and can bring the owl to life', () => {
    const { container } = render(<Wordmark ears owl="idle-blink" />)
    expect(container.querySelectorAll('.owl-ear')).toHaveLength(2)
    expect(container.querySelector('svg')).toHaveAttribute('data-owl', 'idle-blink')
  })

  it('sizes by the height of the "l"', () => {
    const { container } = render(<Wordmark size={20} box="tight" />)
    const svg = container.querySelector('svg')!
    // tight box = 740 (l) + 10 units → 20 px × 750 / 740
    expect(Number(svg.getAttribute('height'))).toBeCloseTo((20 * 750) / 740, 1)
  })

})

// every OwlState (the list the kit exported as OWL_STATES until R4, which no app read)
const OWL_STATES: readonly OwlState[] = ['idle-blink', 'look-around', 'follow-pointer', 'thinking', 'happy-hop', 'sleepy-awake', 'wink', 'shy', 'static']

describe('<OwlMark>', () => {
  it('supports every state and is decorative without a title', () => {
    for (const state of OWL_STATES) {
      const { container, unmount } = render(<OwlMark state={state} />)
      const svg = container.querySelector('svg')!
      expect(svg).toHaveAttribute('data-owl', state)
      expect(svg).toHaveAttribute('aria-hidden', 'true')
      unmount()
    }
  })

  it('has an accessible name when titled, ears by default, and wings only for happy-hop', () => {
    const { container, rerender } = render(<OwlMark title="owletly" />)
    expect(screen.getByRole('img', { name: 'owletly' })).toBeInTheDocument()
    expect(container.querySelectorAll('.owl-ear')).toHaveLength(2)
    expect(container.querySelector('.owl-wing')).toBeNull()
    rerender(<OwlMark state="happy-hop" ears={false} />)
    expect(container.querySelectorAll('.owl-wing')).toHaveLength(2)
    expect(container.querySelector('.owl-ear')).toBeNull()
  })

  it('gives every owl its own clip paths and blink phase', () => {
    const { container } = render(
      <>
        <OwlMark />
        <OwlMark />
      </>,
    )
    const ids = Array.from(container.querySelectorAll('clipPath')).map((c) => c.id)
    expect(new Set(ids).size).toBe(8)
    const phases = Array.from(container.querySelectorAll('svg')).map((s) => s.style.getPropertyValue('--owl-phase'))
    expect(phases[0]).toMatch(/^-?\d+ms$/)
  })

  it('takes its colour from a product', () => {
    const { container } = render(<OwlMark product="edu" />)
    expect(container.querySelector('.owl-face')).toHaveAttribute('fill', 'var(--color-p-edu-mark, #1D85C4)')
  })

  it('holds still under prefers-reduced-motion', () => {
    const restore = mockReducedMotion(true)
    try {
      const { container } = render(<OwlMark state="look-around" />)
      expect(container.querySelector('svg')).toHaveAttribute('data-owl', 'static')
    } finally {
      restore()
    }
  })

  it('follows the pointer with its pupils (transform only) and lets go on unmount', async () => {
    const { container, unmount } = render(<OwlMark state="follow-pointer" size={100} />)
    const svg = container.querySelector('svg')!
    svg.getBoundingClientRect = () => ({ left: 0, top: 0, width: 88, height: 100, right: 88, bottom: 100, x: 0, y: 0, toJSON: () => ({}) })
    const look = container.querySelector<SVGGElement>('.owl-look')!
    await act(async () => {
      window.dispatchEvent(new MouseEvent('pointermove', { clientX: 900, clientY: 62 }) as PointerEvent)
      await new Promise((r) => setTimeout(r, 120))
    })
    const m = /translate\(([-\d.]+)px/.exec(look.style.transform)
    expect(m).not.toBeNull()
    expect(Number(m![1])).toBeGreaterThan(0) // looking right
    expect(Number(m![1])).toBeLessThanOrEqual(6)
    unmount()
  })
})

describe('product marks', () => {
  it('ProductMark is the product owl with the product name', () => {
    render(<ProductMark product="stock" />)
    expect(screen.getByRole('img', { name: 'owlERP' })).toBeInTheDocument()
  })

  it('ProductBadge pairs the owl with the name in text', () => {
    render(<ProductBadge product="keeper" />)
    expect(screen.getByText('owlKEEPER')).toBeInTheDocument()
  })

  it('OwlDot breathes on request', () => {
    const { container } = render(<OwlDot pulse product="xr" />)
    expect(container.querySelector('svg')).toHaveClass('owl-breathe')
  })

  // BUG-0619: the sidebar wordmark kept data-owl="idle-blink" under reduced motion (only CSS stopped the loop)
  it('Wordmark and OwlDot hold still under prefers-reduced-motion', () => {
    const restore = mockReducedMotion(true)
    try {
      const { container } = render(
        <>
          <Wordmark owl="idle-blink" />
          <OwlDot blink />
        </>,
      )
      const [word, dot] = Array.from(container.querySelectorAll('svg.owl'))
      expect(word).toHaveAttribute('data-owl', 'static')
      expect(dot).toHaveAttribute('data-owl', 'static')
    } finally {
      restore()
    }
    const { container } = render(
      <>
        <Wordmark owl="idle-blink" />
        <OwlDot blink />
      </>,
    )
    for (const svg of Array.from(container.querySelectorAll('svg.owl'))) expect(svg).toHaveAttribute('data-owl', 'idle-blink')
  })
})
