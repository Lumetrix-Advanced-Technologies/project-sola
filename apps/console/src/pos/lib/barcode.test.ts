import { describe, expect, it } from 'vitest'
import { WedgeDetector, barcodeDetector } from './barcode'

describe('keyboard-wedge barcode scanners (B4: the scanner first)', () => {
  const feed = (d: WedgeDetector, keys: string[], gap: number, start = 1000) => {
    let out: string | null = null
    keys.forEach((k, i) => {
      out = d.key(k, start + i * gap) ?? out
    })
    return out
  }

  it('takes a fast burst ended by Enter as a scan', () => {
    expect(feed(new WedgeDetector(), [...'8941000000017', 'Enter'], 8)).toBe('8941000000017')
    expect(feed(new WedgeDetector(), ['Shift', 'P', 'N', 'J', '-', '4', '0', 'Enter'], 5)).toBe('PNJ-40') // Shift for capitals
  })

  it('leaves typing alone: slow keys, short codes, another key in the middle', () => {
    expect(feed(new WedgeDetector(), [...'8941', 'Enter'], 150)).toBeNull()
    expect(feed(new WedgeDetector(), [...'894', 'Enter'], 5)).toBeNull()
    expect(feed(new WedgeDetector(), [...'8941', 'ArrowLeft', '0', 'Enter'], 5)).toBeNull()
    // a person typed "4" a while ago; the scan that follows is read alone
    const d = new WedgeDetector()
    d.key('4', 0)
    expect(feed(d, [...'12345678', 'Enter'], 5, 5000)).toBe('12345678')
  })

  it('offers the camera only where the browser has BarcodeDetector', () => {
    expect(barcodeDetector()).toBeNull()
  })
})
