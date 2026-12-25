/**
 * ESC/POS for the till's receipt printer (track B4, second step after the system print dialog; D-1680). The commands
 * every 58/80 mm thermal printer takes (Epson's set, which the Xprinter, Rongta, Gprinter and Sewoo printers sold in
 * Bangladesh follow): initialise, align, bold, text, feed, cut, the cash-drawer kick (ESC p, through the printer's
 * RJ-11 drawer port) and raster images (GS v 0).
 *
 * Text goes as ASCII (code page 437, the printer's default). A line in Bangla, or with any other character a printer's
 * code pages cannot hold, is drawn instead (`Rasterize`: the till renders it with the Bengali font onto a canvas and
 * sends the dots), so a Bangla receipt and a Bangla product name print as they look on the screen. Without a canvas
 * (tests) such a line falls back to ASCII with '?' for what it cannot hold.
 *
 * Pure: the bytes are built here, sent by printer.ts (WebUSB or Web Bluetooth), and checked by escpos.test.ts.
 */
import { formatDateTime, formatMoney } from '@owletly/ui'
import type { PosCopy } from './i18n'
import { rateLabel } from './pricing'
import type { LocalReceipt } from './receipt'

const ESC = 0x1b
const GS = 0x1d
const LF = 0x0a

/** A 1-bit image, rows of `width` dots packed 8 to a byte (MSB first, 1 = black); width is a multiple of 8. */
export interface Raster {
  width: number
  height: number
  bits: Uint8Array
}

export type Align = 'left' | 'center' | 'right'

/** Draws one receipt line (a left and an optional right part) as dots `width` wide, or null when it cannot. */
export type Rasterize = (line: { left: string; right?: string; align: Align; bold?: boolean }, width: number) => Raster | null

/** Characters a receipt uses that have an ASCII spelling. */
const ASCII: Record<string, string> = {
  '৳': 'Tk ',
  '−': '-',
  '–': '-',
  '—': '-',
  '·': '-',
  '’': "'",
  '‘': "'",
  '“': '"',
  '”': '"',
  '…': '...',
  '×': 'x',
  ' ': ' ',
  ' ': ' ',
}

/** The ASCII spelling of s ('?' for what has none). */
export function toAscii(s: string): string {
  let out = ''
  for (const ch of s.normalize('NFC')) {
    const c = ch.codePointAt(0)!
    if (c >= 0x20 && c < 0x7f) out += ch
    else out += ASCII[ch] ?? (ch === '\n' ? '\n' : '?')
  }
  return out
}

/** Whether s prints as text (every character has an ASCII spelling). */
export function printable(s: string): boolean {
  for (const ch of s) {
    const c = ch.codePointAt(0)!
    if (!(c >= 0x20 && c < 0x7f) && ASCII[ch] === undefined) return false
  }
  return true
}

/** An ESC/POS command stream. */
export class EscPos {
  private readonly out: number[] = []

  private push(...b: number[]) {
    this.out.push(...b)
    return this
  }

  /** ESC @ (reset), then code page 437 (ESC t 0). */
  init() {
    return this.push(ESC, 0x40, ESC, 0x74, 0)
  }

  align(a: Align) {
    return this.push(ESC, 0x61, a === 'left' ? 0 : a === 'center' ? 1 : 2)
  }

  bold(on: boolean) {
    return this.push(ESC, 0x45, on ? 1 : 0)
  }

  /** Text as ASCII (no line feed). */
  text(s: string) {
    for (const ch of toAscii(s)) this.out.push(ch.charCodeAt(0))
    return this
  }

  line(s = '') {
    return this.text(s).push(LF)
  }

  /** Feeds n lines (ESC d n). */
  feed(n: number) {
    return this.push(ESC, 0x64, Math.max(0, Math.min(255, n)))
  }

  /** Feeds to the cutter and cuts, leaving a hinge (GS V 66 0); a printer without a cutter ignores it. */
  cut() {
    return this.push(GS, 0x56, 66, 0)
  }

  /**
   * Opens the cash drawer plugged into the printer (ESC p m t1 t2): a pulse on pin 2 (m = 0) or pin 5 (m = 1), on for
   * 50 ms, off for 500 ms (t × 2 ms).
   */
  kick(pin: 2 | 5 = 2) {
    return this.push(ESC, 0x70, pin === 2 ? 0 : 1, 25, 250)
  }

  /** A raster image (GS v 0, normal density), in bands of at most 255 rows (what every printer's buffer takes). */
  raster(img: Raster) {
    const bytesPerRow = img.width / 8
    for (let y = 0; y < img.height; y += 255) {
      const rows = Math.min(255, img.height - y)
      this.push(GS, 0x76, 0x30, 0, bytesPerRow & 0xff, bytesPerRow >> 8, rows & 0xff, rows >> 8)
      for (let i = y * bytesPerRow; i < (y + rows) * bytesPerRow; i++) this.out.push(img.bits[i] ?? 0)
    }
    return this
  }

  bytes(): Uint8Array {
    return Uint8Array.from(this.out)
  }
}

/** The bytes that open the drawer, alone (the manager's "Open the drawer", a cash sale). */
export function kickBytes(pin: 2 | 5 = 2): Uint8Array {
  return new EscPos().init().kick(pin).bytes()
}

/** Splits text into lines of at most `cols` characters, at spaces where it can. */
export function wrap(text: string, cols: number): string[] {
  const out: string[] = []
  for (const para of text.split('\n')) {
    let cur = ''
    for (const word of para.split(/\s+/).filter(Boolean)) {
      if (!cur) cur = word
      else if (cur.length + 1 + word.length <= cols) cur += ` ${word}`
      else {
        out.push(cur)
        cur = word
      }
      while (cur.length > cols) {
        out.push(cur.slice(0, cols))
        cur = cur.slice(cols)
      }
    }
    out.push(cur)
  }
  return out
}

/** left … right on one line of `cols` characters (left cut short when both do not fit). */
export function pair(left: string, right: string, cols: number): string {
  const room = cols - right.length - 1
  const l = left.length > room ? left.slice(0, Math.max(0, room)) : left
  return l + ' '.repeat(Math.max(1, cols - l.length - right.length)) + right
}

export interface ReceiptPrintOptions {
  /** Characters per line in the printer's font A: 32 on 58 mm paper, 48 on 80 mm (42 on some 80 mm printers). */
  columns: number
  /** Opens the drawer once the receipt is out. */
  kick?: boolean
  rasterize?: Rasterize
}

/** The dots across the paper for a number of font-A columns (12 dots each). */
export const dotsFor = (columns: number) => Math.ceil((columns * 12) / 8) * 8

/**
 * The receipt as ESC/POS: the same fields as ReceiptView (a Mushak-6.3 VAT invoice when the branch has a BIN, a cash
 * memo otherwise; "Owletly" only as the register's optional footer, D-1081), laid out for the paper's columns, in the
 * till's language.
 */
export function receiptBytes(r: LocalReceipt, copy: PosCopy, opts: ReceiptPrintOptions): Uint8Array {
  const t = copy.receipt
  const cols = opts.columns
  const p = new EscPos().init()
  const moneyText = (minor: number) => formatMoney(minor, { currency: r.currency })

  /** One logical line: text when it can be, dots when it holds Bangla (and a rasterizer is at hand). */
  const emit = (left: string, right: string | undefined, align: Align, bold = false) => {
    const plain = printable(left) && (right === undefined || printable(right))
    const img = plain ? null : (opts.rasterize?.({ left, right, align, bold }, dotsFor(cols)) ?? null)
    if (img) {
      p.align('left').raster(img)
      return
    }
    p.align(align).bold(bold)
    const l = toAscii(left)
    const rt = right === undefined ? undefined : toAscii(right)
    if (rt === undefined) for (const x of wrap(l, cols)) p.line(x)
    else if (l.length + 1 + rt.length <= cols) p.line(pair(l, rt, cols))
    else {
      // too long for one line: the label, then the value at the right edge
      for (const x of wrap(l, cols)) p.line(x)
      p.line(rt.padStart(cols))
    }
    if (bold) p.bold(false)
  }
  const center = (s: string, bold = false) => s && emit(s, undefined, 'center', bold)
  const row = (left: string, right: string, bold = false) => emit(left, right, 'left', bold)
  const rule = () => p.align('left').line('-'.repeat(cols))

  for (const l of r.header.split('\n').filter(Boolean)) center(l)
  center(r.seller.name, true)
  center(r.seller.branch)
  for (const l of r.seller.address) center(l)
  if (r.seller.phone) center(`${t.phone} ${r.seller.phone}`)
  if (r.seller.bin) center(`${t.bin} ${r.seller.bin}`)
  if (r.seller.tradeLicence) center(`${t.licence} ${r.seller.tradeLicence}`)
  p.feed(1)
  center(r.mushak ? t.vatInvoice : t.cashMemo, true)
  rule()
  row(r.provisional ? t.provisionalNo : t.no, r.number)
  if (r.replaces) row(t.provisionalNo, r.replaces)
  row(t.date, formatDateTime(r.soldAt, 'datetime'))
  row(t.till, r.register)
  if (r.cashier) row(t.cashier, r.cashier)
  if (r.customer) row(t.customer, r.customer)
  if (r.provisional) emit(t.provisional, undefined, 'left')
  if (r.replaces) emit(t.replaces(r.replaces), undefined, 'left')
  rule()
  for (const l of r.lines) {
    emit(l.name, undefined, 'left', true)
    row(`  ${l.qty} x ${moneyText(l.unitPriceMinor)}`, moneyText(l.amountMinor))
    if (l.discountMinor > 0) row(`  ${t.less}`, `-${moneyText(l.discountMinor)}`)
    if (r.mushak) row(`  ${t.vat} ${rateLabel(l.taxRateBp)}`, moneyText(l.taxMinor))
  }
  rule()
  row(t.items, moneyText(r.itemsTotalMinor))
  if (r.discountMinor > 0) row(t.discount, `-${moneyText(r.discountMinor)}`)
  row(r.vatInclusive ? t.vatIncluded : t.vat, moneyText(r.taxMinor))
  row(t.total, moneyText(r.totalMinor), true)
  if (r.mushak && r.taxes.length > 0) {
    rule()
    emit(t.vatByRate, undefined, 'left', true)
    for (const x of r.taxes) row(`${rateLabel(x.rateBp)} ${t.value} ${moneyText(x.baseMinor)}`, moneyText(x.taxMinor))
  }
  rule()
  for (const pay of r.payments) {
    row(copy.method[pay.method] ?? pay.method, moneyText(pay.amountMinor))
    if (pay.reference) row(`  ${t.ref}`, pay.reference)
  }
  row(t.tendered, moneyText(r.tenderedMinor))
  row(t.change, moneyText(r.changeMinor))
  if (r.footer) {
    p.feed(1)
    for (const l of r.footer.split('\n').filter(Boolean)) center(l)
  }
  if (r.owletlyFooter) center('Owletly')
  p.feed(4).cut()
  if (opts.kick) p.kick()
  return p.bytes()
}

/** A one-line test page (the printer dialog's "Print a test"). */
export function testBytes(text: string, opts: Pick<ReceiptPrintOptions, 'columns' | 'rasterize'>): Uint8Array {
  const p = new EscPos().init().align('center')
  const img = printable(text) ? null : (opts.rasterize?.({ left: text, align: 'center' }, dotsFor(opts.columns)) ?? null)
  if (img) p.align('left').raster(img)
  else p.line(toAscii(text))
  p.line('-'.repeat(opts.columns)).line(new Date().toISOString().slice(0, 16).replace('T', ' '))
  return p.feed(4).cut().bytes()
}

/**
 * Draws a line with the page's fonts (the Bengali font of the console, --font-bengali) onto a canvas and returns its
 * dots: the browser's Rasterize. null where the page has no 2D canvas.
 */
export function canvasRasterizer(doc: Document = document): Rasterize {
  return (line, width) => {
    const canvas = doc.createElement('canvas')
    const ctx = canvas.getContext('2d')
    if (!ctx) return null
    const px = width >= 512 ? 24 : 22
    const family = getComputedStyle(doc.documentElement).getPropertyValue('--font-bengali').trim() || '"Noto Sans Bengali", sans-serif'
    const font = `${line.bold ? '700 ' : ''}${px}px ${family}`
    ctx.font = font
    // wrap the left part by the width it measures (a right part sits on the last line)
    const words = line.left.split(/\s+/).filter(Boolean)
    const lines: string[] = []
    let cur = ''
    const room = (last: boolean) => width - (last && line.right ? ctx.measureText(` ${line.right}`).width : 0)
    for (const w of words) {
      const next = cur ? `${cur} ${w}` : w
      if (ctx.measureText(next).width > room(false) && cur) {
        lines.push(cur)
        cur = w
      } else cur = next
    }
    lines.push(cur)
    const lineH = Math.round(px * 1.45)
    canvas.width = width
    canvas.height = lineH * lines.length
    ctx.fillStyle = '#fff'
    ctx.fillRect(0, 0, canvas.width, canvas.height)
    ctx.fillStyle = '#000'
    ctx.font = font
    ctx.textBaseline = 'middle'
    lines.forEach((l, i) => {
      const y = lineH * i + lineH / 2
      const w = ctx.measureText(l).width
      const x = line.align === 'center' ? (width - w) / 2 : line.align === 'right' ? width - w : 0
      ctx.fillText(l, Math.max(0, x), y)
      if (line.right && i === lines.length - 1) ctx.fillText(line.right, width - ctx.measureText(line.right).width, y)
    })
    const data = ctx.getImageData(0, 0, canvas.width, canvas.height).data
    const bits = new Uint8Array((width / 8) * canvas.height)
    for (let y = 0; y < canvas.height; y++)
      for (let x = 0; x < width; x++) {
        const i = (y * width + x) * 4
        const lum = (data[i]! * 299 + data[i + 1]! * 587 + data[i + 2]! * 114) / 1000
        if (lum < 128) bits[y * (width / 8) + (x >> 3)]! |= 0x80 >> (x & 7)
      }
    return { width, height: canvas.height, bits }
  }
}
