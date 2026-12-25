/**
 * The camera's barcode reader where the browser has no BarcodeDetector (track B4: "BarcodeDetector with a zxing
 * fallback"): Chrome on a desktop or a Windows tablet, Firefox, Safari. @zxing/library (Apache-2.0, pure JavaScript,
 * no WASM and no network: it runs under the console's CSP and offline) decodes a frame of the camera drawn onto a
 * canvas. Loaded only when it is needed (a dynamic import of barcode.ts) and precached with the POS shell
 * (precache.ts follows a POS chunk's dynamic imports).
 */
import { BarcodeFormat, BinaryBitmap, DecodeHintType, HybridBinarizer, MultiFormatReader, RGBLuminanceSource } from '@zxing/library'
import type { BarcodeDetectorLike, DetectedBarcode } from './barcode'

/** The BarcodeDetector names of the formats a till reads, as zxing knows them. */
const FORMATS: Record<string, BarcodeFormat> = {
  ean_13: BarcodeFormat.EAN_13,
  ean_8: BarcodeFormat.EAN_8,
  upc_a: BarcodeFormat.UPC_A,
  upc_e: BarcodeFormat.UPC_E,
  code_128: BarcodeFormat.CODE_128,
  code_39: BarcodeFormat.CODE_39,
  itf: BarcodeFormat.ITF,
  qr_code: BarcodeFormat.QR_CODE,
}
const NAMES = new Map(Object.entries(FORMATS).map(([name, f]) => [f, name]))

/** The widest frame decoded: a phone's camera gives 1920 px; a code fills enough of 800 of them, and 800 decode fast. */
const MAX_WIDTH = 800

/** A zxing reader for these formats (BarcodeDetector's names), trying hard: a till scans a crumpled label at an angle. */
export function zxingReader(formats: readonly string[]): MultiFormatReader {
  const want = formats.map((f) => FORMATS[f]).filter((f): f is BarcodeFormat => f !== undefined)
  const reader = new MultiFormatReader()
  const hints = new Map<DecodeHintType, unknown>([
    [DecodeHintType.POSSIBLE_FORMATS, want.length ? want : Object.values(FORMATS)],
    [DecodeHintType.TRY_HARDER, true],
  ])
  reader.setHints(hints)
  return reader
}

/** The luminance of RGBA pixels (ITU-R BT.601, as zxing's own canvas source computes it). */
export function toLuminance(rgba: Uint8ClampedArray, width: number, height: number): Uint8ClampedArray {
  const out = new Uint8ClampedArray(width * height)
  for (let i = 0, p = 0; i < out.length; i++, p += 4) out[i] = (rgba[p]! * 306 + rgba[p + 1]! * 601 + rgba[p + 2]! * 117) >> 10
  return out
}

/** Decodes one frame's luminance; null when it holds no code zxing can read. */
export function decodeLuminance(reader: MultiFormatReader, luminance: Uint8ClampedArray, width: number, height: number): DetectedBarcode | null {
  try {
    const r = reader.decodeWithState(new BinaryBitmap(new HybridBinarizer(new RGBLuminanceSource(luminance, width, height))))
    return { rawValue: r.getText(), format: NAMES.get(r.getBarcodeFormat()) ?? 'unknown' }
  } catch {
    return null // NotFoundException (no code in the frame), or a checksum or format error: the next frame tries again
  } finally {
    reader.reset()
  }
}

/** A BarcodeDetector made of zxing: detect() draws the frame onto a canvas and decodes it. */
export class ZxingDetector implements BarcodeDetectorLike {
  private readonly reader: MultiFormatReader
  private canvas: HTMLCanvasElement | null = null

  constructor(opts: { formats?: string[] } = {}) {
    this.reader = zxingReader(opts.formats ?? Object.keys(FORMATS))
  }

  async detect(source: CanvasImageSource): Promise<DetectedBarcode[]> {
    const v = source as Partial<HTMLVideoElement & HTMLCanvasElement & HTMLImageElement>
    const w0 = v.videoWidth || v.naturalWidth || v.width || 0
    const h0 = v.videoHeight || v.naturalHeight || v.height || 0
    if (!w0 || !h0) return []
    const scale = Math.min(1, MAX_WIDTH / w0)
    const w = Math.round(w0 * scale)
    const h = Math.round(h0 * scale)
    this.canvas ??= document.createElement('canvas')
    this.canvas.width = w
    this.canvas.height = h
    const ctx = this.canvas.getContext('2d', { willReadFrequently: true })
    if (!ctx) return []
    ctx.drawImage(source, 0, 0, w, h)
    const found = decodeLuminance(this.reader, toLuminance(ctx.getImageData(0, 0, w, h).data, w, h), w, h)
    return found ? [found] : []
  }
}
