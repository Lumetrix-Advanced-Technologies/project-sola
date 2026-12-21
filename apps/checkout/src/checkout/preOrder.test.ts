import { describe, expect, it } from 'vitest'
import type { PaymentOption, PublicLine, PublicLink } from '@owletly/sdk/modules/checkout'
import { cartHasPreOrder, choiceAfterBlock, payFirstBlocked, payOptionsFor } from './preOrder'
import type { LineState } from './form'
import copyEn from './copy.en'
import copyBn from './copy.bn'

function line(over: Partial<PublicLine>): PublicLine {
  return {
    product_id: 'p', name: 'Three-Piece', qty: '1', max_qty: '10', editable: true, currency: 'BDT', unit_price_minor: 325000,
    list_price_minor: 325000, line_total_minor: 325000, available: true, pre_order: false, ...over,
  }
}

const cod: PaymentOption = { method: 'cod', kind: 'cod', label: 'Cash on delivery', label_bn: 'ক্যাশ অন ডেলিভারি' }
const bkash: PaymentOption = { method: 'online:bkash', kind: 'online', label: 'Pay now with bKash', label_bn: 'এখনই বিকাশে পেমেন্ট করুন', provider: 'bkash', channel: 'bkash' }

function link(lines: PublicLine[], blocked = true): Pick<PublicLink, 'lines' | 'payment'> {
  return { lines, payment: { default: 'cod', options: [cod, bkash], online_blocked_for_pre_order: blocked } }
}

const ls = (key: string, over: Partial<LineState> = {}): LineState => ({ key, qty: 1, removed: false, variantId: '', ...over })

// BUG-1012: Bangladesh allows only a small advance for goods not ready to ship (DCOG 2021 ৩.২.১০); a cart with a
// pre-order line was still offered "Pay now", which took the whole price in advance.
describe('pre-order carts are not paid first (BUG-1012)', () => {
  const ready = line({ product_id: 'ready' })
  const pre = line({ product_id: 'pre', pre_order: true })
  const kurti = line({
    product_id: 'tpl', variant_required: true, available: false,
    variants: [
      { product_id: 'v-s', sku: 'K-S', name: 'Kurti S', available: true },
      { product_id: 'v-m', sku: 'K-M', name: 'Kurti M', available: true, pre_order: true },
    ],
  })

  it('finds a pre-order line, or a pre-order size picked for a line, among the lines being ordered', () => {
    expect(cartHasPreOrder({ lines: [ls('ready'), ls('pre')] }, link([ready, pre]))).toBe(true)
    expect(cartHasPreOrder({ lines: [ls('ready'), ls('pre', { removed: true })] }, link([ready, pre]))).toBe(false)
    expect(cartHasPreOrder({ lines: [ls('tpl')] }, link([kurti]))).toBe(false) // no size picked yet
    expect(cartHasPreOrder({ lines: [ls('tpl', { variantId: 'v-s' })] }, link([kurti]))).toBe(false)
    expect(cartHasPreOrder({ lines: [ls('tpl', { variantId: 'v-m' })] }, link([kurti]))).toBe(true)
  })

  it('blocks paying first only where the server says the rule applies', () => {
    const s = { lines: [ls('pre')] }
    expect(payFirstBlocked(s, link([pre]))).toBe(true)
    expect(payFirstBlocked(s, link([pre], false))).toBe(false) // another country
    expect(payFirstBlocked({ lines: [ls('ready')] }, link([ready]))).toBe(false)
  })

  it('hides the pay-now choices and moves a pay-now choice to cash on delivery', () => {
    expect(payOptionsFor([cod, bkash], true).map((o) => o.method)).toEqual(['cod'])
    expect(payOptionsFor([cod, bkash], false).map((o) => o.method)).toEqual(['cod', 'online:bkash'])
    expect(choiceAfterBlock('online:bkash', [cod])).toBe('cod')
    expect(choiceAfterBlock('cod', [cod])).toBe('cod')
    expect(choiceAfterBlock('online:bkash', [cod, bkash])).toBe('online:bkash')
    // a shop without cash on delivery: nothing left to choose, so the page places nothing (the submit is disabled)
    expect(payOptionsFor([bkash], true)).toEqual([])
    expect(choiceAfterBlock('online:bkash', [])).toBe('')
  })

  it('explains it in both languages, and the server refusal too', () => {
    for (const t of [copyEn, copyBn]) {
      expect(t.preOrderPayOnDelivery).toBeTruthy()
      expect(t.preOrderNoWayToPay).toBeTruthy()
      expect(t.problem.prepayment_not_for_pre_order).toBeTruthy()
    }
  })
})
