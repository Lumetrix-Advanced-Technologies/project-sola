import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, render, screen, within } from '@testing-library/react'
import type { Receipt } from '@owletly/sdk/modules/pos'
import { ReceiptView, printReceipt } from './ReceiptView'
import { setPosLang } from '../lib/i18n'
import { priceCart } from '../lib/pricing'
import { receiptFromCart, receiptFromServer } from '../lib/receipt'
import { BRANCH, PRICING, REGISTER } from '../test/fixtures'

const cart = () =>
  receiptFromCart({
    number: 'MIR-1-P00001',
    soldAt: '2026-12-25T05:00:00Z',
    register: REGISTER,
    branch: BRANCH,
    sellerName: 'Dhaka Threads Ltd.',
    cashier: 'Rahim',
    customer: '',
    currency: 'BDT',
    vatInclusive: true,
    pricing: priceCart(
      [
        { productId: 'pnj', qty: '1', unitPriceMinor: 115_000, discountMinor: 0, taxRateBp: 1500 },
        { productId: 'cap', qty: '2', unitPriceMinor: 15_000, discountMinor: 0, taxRateBp: 0 },
      ],
      0,
      PRICING,
    ),
    info: [
      { productId: 'pnj', name: 'Eid Panjabi', sku: 'PNJ-40' },
      { productId: 'cap', name: 'Tupi cap', sku: 'CAP-1' },
    ],
    payments: [{ method: 'cash', amount_minor: 200_000 }],
    applied: [145_000],
    tenderedMinor: 200_000,
    changeMinor: 55_000,
  })

afterEach(() => act(() => setPosLang('en')))

describe('the printable receipt (58/80 mm, Mushak-6.3, D-1689, D-1081)', () => {
  it('a VAT-registered branch prints a Mushak-6.3 VAT invoice: seller, address, BIN, each item’s VAT and the split by rate', () => {
    render(<ReceiptView r={cart()} />)
    const r = screen.getByRole('document', { name: 'Receipt MIR-1-P00001' })
    expect(r).toHaveAttribute('data-width', '80')
    for (const t of ['Dhaka Threads Ltd.', 'Dhaka Mirpur', 'House 14, Road 2', 'Mirpur 10, Dhaka 1216', 'BIN 004512789-0101', 'VAT invoice (Mushak-6.3)', 'Thank you for shopping', 'Exchange within 7 days'])
      expect(within(r).getByText(t)).toBeInTheDocument()
    expect(within(r).getByText(/PNJ-40 · ৳1,150\.00 · VAT 15% ৳150\.00/)).toBeInTheDocument()
    const split = within(r).getByRole('table', { name: 'VAT by rate' })
    expect(within(split).getAllByRole('row').map((x) => x.textContent)).toEqual(['VAT rateValueVAT', '15%৳1,000.00৳150.00', '0%৳300.00৳0.00'])
    // provisional: its number is the till's and stays with the sale (the server keeps it: provisional_number)
    expect(within(r).getByText('Provisional no.')).toBeInTheDocument()
    expect(within(r).getByText('Offline receipt: the sale is recorded when the till syncs, and keeps this provisional number.')).toBeInTheDocument()
    expect(within(r).queryByText('Owletly')).toBeNull() // the merchant's receipt, not Owletly's (D-1081)
  })

  it('an unregistered branch prints a cash memo without the VAT split; "Owletly" only as the optional footer; 58 mm', () => {
    const r = { ...cart(), mushak: false, taxes: [], seller: { ...cart().seller, bin: '' }, widthMm: 58 as const, owletlyFooter: true }
    render(<ReceiptView r={r} />)
    expect(screen.getByText('Cash memo')).toBeInTheDocument()
    expect(screen.queryByRole('table', { name: 'VAT by rate' })).toBeNull()
    expect(screen.getByText('Owletly')).toBeInTheDocument()
    expect(screen.getByRole('document')).toHaveAttribute('data-width', '58')
  })

  it('the receipt of a synced sale comes from the server’s, its number final', () => {
    const server: Receipt = {
      number: 'MIR-1-000007',
      provisional_number: '',
      order_number: 'SO-2026-000101',
      sold_at: '2026-12-25T05:00:00Z',
      header: '',
      footer: '',
      seller: { name: 'Dhaka Threads Ltd.', branch: 'Dhaka Mirpur', address: BRANCH.address, bin: '004512789-0101', trade_licence: '', phone: '' },
      register: 'Counter 1',
      cashier: 'Rahim',
      customer: 'Walk-in customer',
      currency: 'BDT',
      lines: [{ id: 'l1', position: 1, product_id: 'pnj', sku: 'PNJ-40', name: 'Eid Panjabi', qty: '1', unit_price_minor: 115_000, discount_minor: 0, line_total_minor: 100_000, tax_rate_bp: 1500, tax_minor: 15_000 }],
      subtotal_minor: 100_000,
      discount_minor: 0,
      tax_minor: 15_000,
      total_minor: 115_000,
      taxes: [{ code: 'VAT15', rate_bp: 1500, base: { minor: 100_000, currency: 'BDT' }, amount: { minor: 15_000, currency: 'BDT' } }],
      payments: [],
      tendered_minor: 115_000,
      change_minor: 0,
      mushak_6_3: true,
    }
    const r = receiptFromServer(server, REGISTER, true)
    expect(r).toMatchObject({ provisional: false, number: 'MIR-1-000007', itemsTotalMinor: 115_000, totalMinor: 115_000, mushak: true })
    expect(r.lines[0]!.amountMinor).toBe(115_000) // VAT-inclusive: what the customer paid for the line
    expect(r.taxes).toEqual([{ rateBp: 1500, baseMinor: 100_000, taxMinor: 15_000 }])

    // a sale first printed offline: the real receipt names the provisional one it replaces
    const later = receiptFromServer({ ...server, provisional_number: 'MIR-1-PGGGG-00003' }, REGISTER, true)
    expect(later.replaces).toBe('MIR-1-PGGGG-00003')
    render(<ReceiptView r={later} />)
    expect(screen.getByText('Replaces the provisional receipt MIR-1-PGGGG-00003.')).toBeInTheDocument()
    expect(screen.getByText('No.')).toBeInTheDocument()
  })

  it('prints its labels in Bangla when the till is in Bangla (মূসক-৬.৩)', () => {
    act(() => setPosLang('bn'))
    render(<ReceiptView r={cart()} />)
    const r = screen.getByRole('document', { name: 'রসিদ MIR-1-P00001' })
    for (const t of ['ভ্যাট চালানপত্র (মূসক-৬.৩)', 'অস্থায়ী নং', 'মোট', 'ফেরত']) expect(within(r).getByText(t)).toBeInTheDocument()
    expect(within(r).getByRole('table', { name: 'হার অনুযায়ী ভ্যাট' })).toBeInTheDocument()
  })

  it('prints through the system print dialog with only the receipt showing', () => {
    const print = vi.fn(() => expect(document.documentElement).toHaveClass('pos-printing'))
    const listeners: Record<string, () => void> = {}
    printReceipt({ print, addEventListener: ((t: string, l: () => void) => (listeners[t] = l)) as unknown as Window['addEventListener'] })
    expect(print).toHaveBeenCalledOnce()
    listeners.afterprint!()
    expect(document.documentElement).not.toHaveClass('pos-printing')
  })
})
