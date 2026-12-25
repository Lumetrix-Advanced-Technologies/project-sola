import { describe, expect, it } from 'vitest'
import { BarcodeFormat, QRCodeWriter } from '@zxing/library'
import { cameraReader } from './barcode'
import { decodeLuminance, toLuminance, zxingReader } from './zxing'

/** An EAN-13's bars (95 modules: guards, the left half by the first digit's parity, the right half). */
function ean13Modules(code: string): number[] {
  const L = ['0001101', '0011001', '0010011', '0111101', '0100011', '0110001', '0101111', '0111011', '0110111', '0001011']
  const G = ['0100111', '0110011', '0011011', '0100001', '0011101', '0111001', '0000101', '0010001', '0001001', '0010111']
  const R = ['1110010', '1100110', '1101100', '1000010', '1011100', '1001110', '1010000', '1000100', '1001000', '1110100']
  const PARITY = ['LLLLLL', 'LLGLGG', 'LLGGLG', 'LLGGGL', 'LGLLGG', 'LGGLLG', 'LGGGLL', 'LGLGLG', 'LGLGGL', 'LGGLGL']
  const d = [...code].map(Number)
  let bits = '101'
  for (let i = 1; i <= 6; i++) bits += (PARITY[d[0]!]![i - 1] === 'L' ? L : G)[d[i]!]!
  bits += '01010'
  for (let i = 7; i <= 12; i++) bits += R[d[i]!]!
  bits += '101'
  return [...bits].map(Number)
}

function ean13(twelve: string): string {
  const sum = [...twelve].reduce((n, ch, i) => n + Number(ch) * (i % 2 ? 3 : 1), 0)
  return twelve + String((10 - (sum % 10)) % 10)
}

/** A grey frame (luminance) with the modules drawn `scale` pixels wide and a quiet zone around. */
function frame(modules: number[], scale = 3, height = 60): { lum: Uint8ClampedArray; w: number; h: number } {
  const quiet = 12 * scale
  const w = modules.length * scale + 2 * quiet
  const lum = new Uint8ClampedArray(w * height).fill(255)
  for (let y = 0; y < height; y++) modules.forEach((m, i) => m && lum.fill(0, y * w + quiet + i * scale, y * w + quiet + (i + 1) * scale))
  return { lum, w, h: height }
}

describe('the zxing fallback of the camera (B4: BarcodeDetector with a zxing fallback)', () => {
  it('reads a retail EAN-13 from a frame', () => {
    const code = ean13('894100000001')
    const { lum, w, h } = frame(ean13Modules(code))
    expect(decodeLuminance(zxingReader(['ean_13', 'code_128']), lum, w, h)).toEqual({ rawValue: code, format: 'ean_13' })
  })

  it('reads the merchant’s bKash QR (register setup) and nothing from an empty frame', () => {
    const payload = '00020101021126360014bd.com.bkash0114017123456785204599953030505802BD'
    const m = new QRCodeWriter().encode(payload, BarcodeFormat.QR_CODE, 240, 240, new Map())
    const lum = new Uint8ClampedArray(m.getWidth() * m.getHeight())
    for (let y = 0; y < m.getHeight(); y++) for (let x = 0; x < m.getWidth(); x++) lum[y * m.getWidth() + x] = m.get(x, y) ? 0 : 255
    expect(decodeLuminance(zxingReader(['qr_code']), lum, m.getWidth(), m.getHeight())).toEqual({ rawValue: payload, format: 'qr_code' })
    expect(decodeLuminance(zxingReader(['qr_code']), new Uint8ClampedArray(100 * 100).fill(255), 100, 100)).toBeNull()
  })

  it('turns RGBA into luminance as zxing’s canvas source does', () => {
    expect([...toLuminance(Uint8ClampedArray.from([255, 255, 255, 255, 0, 0, 0, 255, 255, 0, 0, 255]), 3, 1)]).toEqual([255, 0, 76])
  })

  it('uses the browser’s BarcodeDetector where it reads the formats, zxing where there is none or it reads nothing', async () => {
    const g = globalThis as { BarcodeDetector?: unknown }
    const nav = navigator as { mediaDevices?: unknown }
    const had = nav.mediaDevices
    Object.defineProperty(navigator, 'mediaDevices', { value: { getUserMedia: async () => ({}) }, configurable: true })
    const zxing = class {
      detect = async () => []
    }
    const load = async () => ({ ZxingDetector: zxing })
    try {
      g.BarcodeDetector = undefined
      expect((await cameraReader(['ean_13'], load)).kind).toBe('zxing') // Firefox, Safari, Chrome on Windows
      let supported: string[] = []
      g.BarcodeDetector = class {
        static getSupportedFormats = async () => supported
        detect = async () => []
      }
      expect((await cameraReader(['ean_13'], load)).kind).toBe('zxing') // the API without a reader behind it (desktop Chrome)
      supported = ['ean_13', 'qr_code']
      expect((await cameraReader(['ean_13'], load)).kind).toBe('native') // Chrome on Android
    } finally {
      delete g.BarcodeDetector
      Object.defineProperty(navigator, 'mediaDevices', { value: had, configurable: true })
    }
  })
})
