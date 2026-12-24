import { describe, expect, it, vi } from 'vitest'
import { EscPos, kickBytes, pair, printable, receiptBytes, toAscii, wrap, type Rasterize } from './escpos'
import { POS_COPY } from './i18n'
import { priceCart } from './pricing'
import { receiptFromCart } from './receipt'
import { BRANCH, PRICING, REGISTER } from '../test/fixtures'

const text = (b: Uint8Array) => new TextDecoder('latin1').decode(b)
const has = (b: Uint8Array, seq: number[]) => {
  for (let i = 0; i <= b.length - seq.length; i++) if (seq.every((x, j) => b[i + j] === x)) return true
  return false
}

const receipt = (over: Partial<Parameters<typeof receiptFromCart>[0]> = {}) =>
  receiptFromCart({
    number: 'MIR-1-PGGGG-00001',
    soldAt: '2026-12-25T05:00:00Z',
    register: REGISTER,
    branch: BRANCH,
    sellerName: 'Dhaka Threads Ltd.',
    cashier: 'Rahim',
    customer: '',
    currency: 'BDT',
    vatInclusive: true,
    pricing: priceCart([{ productId: 'pnj', qty: '1', unitPriceMinor: 115_000, discountMinor: 0, taxRateBp: 1500 }], 0, PRICING),
    info: [{ productId: 'pnj', name: 'Eid Panjabi', sku: 'PNJ-40' }],
    payments: [{ method: 'cash', amount_minor: 200_000 }],
    applied: [115_000],
    tenderedMinor: 200_000,
    changeMinor: 85_000,
    ...over,
  })

describe('ESC/POS for the receipt printer (B4 second step)', () => {
  it('speaks the commands every thermal printer takes: reset, align, bold, cut and the drawer kick', () => {
    const b = new EscPos().init().align('center').bold(true).line('Hi').bold(false).feed(2).cut().kick(5).bytes()
    expect([...b]).toEqual([0x1b, 0x40, 0x1b, 0x74, 0, 0x1b, 0x61, 1, 0x1b, 0x45, 1, 0x48, 0x69, 0x0a, 0x1b, 0x45, 0, 0x1b, 0x64, 2, 0x1d, 0x56, 66, 0, 0x1b, 0x70, 1, 25, 250])
    expect([...kickBytes()]).toEqual([0x1b, 0x40, 0x1b, 0x74, 0, 0x1b, 0x70, 0, 25, 250]) // pin 2, 50 ms on, 500 ms off
  })

  it('sends images as GS v 0 in bands of at most 255 rows', () => {
    const b = new EscPos().raster({ width: 16, height: 300, bits: new Uint8Array(2 * 300).fill(0xff) }).bytes()
    expect([...b.slice(0, 8)]).toEqual([0x1d, 0x76, 0x30, 0, 2, 0, 255, 0])
    expect([...b.slice(8 + 510, 8 + 510 + 8)]).toEqual([0x1d, 0x76, 0x30, 0, 2, 0, 45, 0])
    expect(b.length).toBe(8 + 510 + 8 + 90)
  })

  it('writes text as ASCII, with the taka and the typographic marks spelt out', () => {
    expect(toAscii('৳1,150.00 − ’ok’ · 2×')).toBe("Tk 1,150.00 - 'ok' - 2x")
    expect(toAscii('ঈদ')).toBe('??')
    expect(printable('VAT 15% ৳150')).toBe(true)
    expect(printable('ঈদ পাঞ্জাবি')).toBe(false)
    expect(wrap('Exchange within 7 days with this receipt', 16)).toEqual(['Exchange within', '7 days with this', 'receipt'])
    expect(pair('Total', 'Tk 1,150.00', 20)).toBe('Total    Tk 1,150.00')
    expect(pair('A very long product name', '9.00', 12)).toBe('A very  9.00')
  })

  it('lays the Mushak-6.3 receipt out on the paper’s columns, the provisional number kept, no Owletly unless the footer is on', () => {
    const b = receiptBytes(receipt(), POS_COPY.en, { columns: 32 })
    const s = text(b)
    for (const t of ['Dhaka Threads Ltd.', 'BIN 004512789-0101', 'VAT invoice (Mushak-6.3)', 'Provisional no.', 'MIR-1-PGGGG-00001', 'Eid Panjabi', 'VAT 15%', 'Total', 'Change'])
      expect(s).toContain(t)
    expect(s).toContain(pair('Total', 'Tk 1,150.00', 32))
    expect(s).not.toContain('Owletly')
    // every printed line fits the 32 columns once the commands are taken out
    const commands = new RegExp(['\x1b@', '\x1bt[\\s\\S]', '\x1ba[\\s\\S]', '\x1bE[\\s\\S]', '\x1bd[\\s\\S]', '\x1dVB[\\s\\S]'].join('|'), 'g')
    for (const l of s.split('\n')) expect(l.replace(commands, '').length).toBeLessThanOrEqual(32)
    expect(has(b, [0x1d, 0x56, 66, 0])).toBe(true) // cut
    expect(has(b, [0x1b, 0x70])).toBe(false) // no kick unless asked
    const footer = receiptBytes({ ...receipt(), owletlyFooter: true }, POS_COPY.en, { columns: 48, kick: true })
    expect(text(footer)).toContain('Owletly')
    expect(has(footer, [0x1b, 0x70, 0, 25, 250])).toBe(true)
  })

  it('draws the lines it cannot write as text: a Bangla receipt, a Bangla product name', () => {
    const rasterize = vi.fn<Rasterize>((_line, width) => ({ width, height: 2, bits: new Uint8Array((width / 8) * 2) }))
    const b = receiptBytes(receipt({ info: [{ productId: 'pnj', name: 'ঈদ পাঞ্জাবি', sku: 'PNJ-40' }] }), POS_COPY.bn, { columns: 32, rasterize })
    const lines = rasterize.mock.calls.map(([l]) => l.left)
    expect(lines).toContain('ভ্যাট চালানপত্র (মূসক-৬.৩)')
    expect(lines).toContain('ঈদ পাঞ্জাবি')
    expect(rasterize.mock.calls[0]![1]).toBe(384) // 32 columns × 12 dots
    expect(has(b, [0x1d, 0x76, 0x30, 0, 48, 0, 2, 0])).toBe(true)
    // without a canvas the line still prints, as ASCII
    expect(text(receiptBytes(receipt(), POS_COPY.bn, { columns: 32 }))).toContain('MIR-1-PGGGG-00001')
  })
})
