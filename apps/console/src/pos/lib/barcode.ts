/**
 * Barcodes at the till (track B4): a keyboard-wedge scanner first — a USB or Bluetooth scanner "types" the code and
 * Enter far faster than a person — then the device camera: through BarcodeDetector where the browser has it (Chrome on
 * Android, D-1680), else through zxing (zxing.ts, loaded on demand). Without a camera the code is typed into the
 * search box.
 */
import { useEffect, useRef } from 'react'

export interface WedgeOptions {
  /** The longest gap between two keys of one scan (ms). People type 100 ms or more apart; scanners a few ms. */
  maxGapMs?: number
  /** The shortest code taken for a scan. */
  minLength?: number
}

/** Tells a scanner's burst of keys from typing (pure: the hook below feeds it the keyboard). */
export class WedgeDetector {
  private buf = ''
  private last = -Infinity
  private readonly gap: number
  private readonly min: number

  constructor(opts: WedgeOptions = {}) {
    this.gap = opts.maxGapMs ?? 40
    this.min = opts.minLength ?? 4
  }

  /** Feeds one key (KeyboardEvent.key) at a time (ms); returns the code when Enter ends a scan, else null. */
  key(k: string, at: number): string | null {
    const late = at - this.last > this.gap
    if (k === 'Enter') {
      const code = !late && this.buf.length >= this.min ? this.buf : null
      this.reset()
      return code
    }
    if (k.length !== 1) {
      if (k !== 'Shift') this.reset() // a scanner sends Shift for capitals; anything else is a person
      return null
    }
    if (late) this.buf = ''
    this.buf += k
    this.last = at
    return null
  }

  /** Whether keys are arriving as a scan right now (the caller keeps them from triggering shortcuts). */
  scanning(at: number): boolean {
    return this.buf.length > 1 && at - this.last <= this.gap
  }

  reset() {
    this.buf = ''
    this.last = -Infinity
  }
}

function editable(t: EventTarget | null): boolean {
  const el = t as HTMLElement | null
  if (!el || typeof el.tagName !== 'string') return false
  return el.isContentEditable || ['INPUT', 'TEXTAREA', 'SELECT'].includes(el.tagName)
}

/**
 * Listens for a keyboard-wedge scan anywhere on the page outside a text field (in the search box the scan is typed
 * there and its Enter adds the product). `onScan` gets the code.
 */
export function useBarcodeWedge(onScan: (code: string) => void, enabled = true) {
  const cb = useRef(onScan)
  useEffect(() => {
    cb.current = onScan
  }, [onScan])
  useEffect(() => {
    if (!enabled) return
    const det = new WedgeDetector()
    const onKey = (e: KeyboardEvent) => {
      if (editable(e.target) || e.ctrlKey || e.metaKey || e.altKey) return
      const code = det.key(e.key, e.timeStamp || performance.now())
      if (code) {
        e.preventDefault()
        cb.current(code)
      }
    }
    window.addEventListener('keydown', onKey, true)
    return () => window.removeEventListener('keydown', onKey, true)
  }, [enabled])
}

/** The Shape Detection API's barcode detector, where the browser has one (not in TypeScript's DOM types yet). */
export interface DetectedBarcode {
  rawValue: string
  format: string
}
export interface BarcodeDetectorLike {
  detect(source: CanvasImageSource): Promise<DetectedBarcode[]>
}
interface BarcodeDetectorCtor {
  new (opts?: { formats?: string[] }): BarcodeDetectorLike
  getSupportedFormats?: () => Promise<string[]>
}

/** The formats a till asks for: retail barcodes, and QR for the merchant's own bKash QR in the register settings. */
export const TILL_FORMATS = ['ean_13', 'ean_8', 'upc_a', 'upc_e', 'code_128', 'code_39', 'itf', 'qr_code']

/** The browser's BarcodeDetector, where it has one and a camera can be asked for. */
export function barcodeDetector(): BarcodeDetectorCtor | null {
  const c = (globalThis as { BarcodeDetector?: BarcodeDetectorCtor }).BarcodeDetector
  return typeof c === 'function' && cameraAvailable() ? c : null
}

/** Whether the till can scan with a camera at all (BarcodeDetector or zxing: a camera is all it takes). */
export function cameraAvailable(): boolean {
  return typeof navigator !== 'undefined' && Boolean(navigator.mediaDevices?.getUserMedia)
}

/** Which reader the camera uses: the browser's own when it reads these formats, else zxing. */
export async function cameraReader(
  formats: string[],
  load: () => Promise<{ ZxingDetector: new (opts: { formats?: string[] }) => BarcodeDetectorLike }> = () => import('./zxing'),
): Promise<{ kind: 'native' | 'zxing'; detector: BarcodeDetectorLike }> {
  const Native = barcodeDetector()
  if (Native) {
    // a desktop Chrome has the API but reads nothing (no supported formats): zxing then
    const supported = await Native.getSupportedFormats?.().catch(() => [] as string[])
    if (!supported || formats.some((f) => supported.includes(f))) return { kind: 'native', detector: new Native({ formats: supported ? formats.filter((f) => supported.includes(f)) : formats }) }
  }
  const { ZxingDetector } = await load()
  return { kind: 'zxing', detector: new ZxingDetector({ formats }) }
}
