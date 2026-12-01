/**
 * Local fixture for the checkout skeleton. The real page will GET /public/v1/checkout/{token}
 * (signed, expiring link — contract §13); until then every token renders this order.
 * Amounts are BDT minor units (paisa).
 */
export interface CheckoutLine {
  id: string
  name: { en: string; bn: string }
  variant: { en: string; bn: string }
  unitMinor: number
  qty: number
  maxQty: number
  /** Swatch colour standing in for the product photo. */
  swatch: string
}

export interface CheckoutOrder {
  token: string
  merchant: { name: string; initials: string }
  customer: { name: string; phone: string }
  lines: CheckoutLine[]
  delivery: { insideDhakaMinor: number; outsideDhakaMinor: number }
  /** Discount for paying in advance (bKash / Nagad). 0 disables the option's saving line. */
  advanceDiscountMinor: number
  expiresAt: string
}

export function fixtureOrder(token: string): CheckoutOrder {
  return {
    token,
    merchant: { name: 'Dhaka Threads', initials: 'DT' },
    customer: { name: 'Nusrat Jahan', phone: '' },
    lines: [
      { id: 'l1', name: { en: 'Jamdani saree', bn: 'জামদানি শাড়ি' }, variant: { en: 'Maroon, half-silk', bn: 'মেরুন, হাফ-সিল্ক' }, unitMinor: 450000, qty: 1, maxQty: 3, swatch: '#7F1D1D' },
      { id: 'l2', name: { en: 'Cotton panjabi', bn: 'সুতি পাঞ্জাবি' }, variant: { en: 'Off-white, size 40', bn: 'অফ-হোয়াইট, সাইজ ৪০' }, unitMinor: 165000, qty: 2, maxQty: 5, swatch: '#E7E1D3' },
      { id: 'l3', name: { en: 'Block-print orna', bn: 'ব্লক-প্রিন্ট ওড়না' }, variant: { en: 'Indigo', bn: 'নীল' }, unitMinor: 68000, qty: 1, maxQty: 4, swatch: '#1E3A8A' },
    ],
    delivery: { insideDhakaMinor: 7000, outsideDhakaMinor: 13000 },
    advanceDiscountMinor: 5000,
    expiresAt: new Date(Date.now() + 36 * 3600_000).toISOString(),
  }
}
