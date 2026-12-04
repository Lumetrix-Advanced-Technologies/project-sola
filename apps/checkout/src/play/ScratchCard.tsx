import { useCallback, useEffect, useRef, useState, type PointerEvent as ReactPointerEvent, type ReactNode } from 'react'
import { cn } from '@sola/ui'
import { prefersReducedMotion } from '../lib/hooks'

const BRUSH = 46 // CSS px
const REVEAL_AT = 0.5

interface Props {
  /** What is under the foil (the prize once the server has answered). */
  face: ReactNode
  /** The server's answer is in: revealing is allowed. */
  ready: boolean
  /** Scratch the whole card by itself (the button path, keyboard users). */
  autoReveal: boolean
  disabled?: boolean
  label: string
  /** First touch on the foil: start the play request. */
  onFirstScratch: () => void
  onRevealed: () => void
}

/**
 * A scratch card. The foil is a canvas painted from the theme tokens; scratching erases it
 * (destination-out). Once half of it is gone, and the server has answered, the rest fades away.
 */
export function ScratchCard({ face, ready, autoReveal, disabled, label, onFirstScratch, onRevealed }: Props) {
  const wrap = useRef<HTMLDivElement>(null)
  const canvas = useRef<HTMLCanvasElement>(null)
  const last = useRef<[number, number] | null>(null)
  const started = useRef(false)
  const moves = useRef(0)
  const wantReveal = useRef(false)
  const done = useRef(false)
  const [revealed, setRevealed] = useState(false)

  const paint = useCallback(() => {
    const c = canvas.current
    const w = wrap.current
    if (!c || !w || done.current) return
    const dpr = Math.min(2, window.devicePixelRatio || 1)
    const { width, height } = w.getBoundingClientRect()
    c.width = Math.round(width * dpr)
    c.height = Math.round(height * dpr)
    const ctx = c.getContext('2d')
    if (!ctx) return
    const css = getComputedStyle(w)
    const tok = (name: string) => css.getPropertyValue(name).trim()
    const g = ctx.createLinearGradient(0, 0, c.width, c.height)
    g.addColorStop(0, tok('--color-line-strong'))
    g.addColorStop(0.45, tok('--color-surface-2'))
    g.addColorStop(0.55, tok('--color-surface'))
    g.addColorStop(1, tok('--color-line-strong'))
    ctx.globalCompositeOperation = 'source-over'
    ctx.fillStyle = g
    ctx.fillRect(0, 0, c.width, c.height)
    // A field of small dots in the product colour: a field of dots as foil texture.
    ctx.fillStyle = tok('--color-product') || tok('--color-accent')
    ctx.globalAlpha = 0.22
    const step = 18 * dpr
    for (let y = step / 2; y < c.height; y += step) {
      for (let x = (Math.round(y / step) % 2 ? step : step / 2); x < c.width; x += step) {
        ctx.beginPath()
        ctx.arc(x, y, 1.6 * dpr, 0, Math.PI * 2)
        ctx.fill()
      }
    }
    ctx.globalAlpha = 1
    ctx.fillStyle = tok('--color-fg-muted')
    const font = document.documentElement.lang === 'bn' ? tok('--font-bengali') : tok('--font-display')
    ctx.font = `600 ${17 * dpr}px ${font || 'sans-serif'}`
    ctx.textAlign = 'center'
    ctx.textBaseline = 'middle'
    ctx.fillText(label, c.width / 2, c.height / 2)
  }, [label])

  useEffect(() => {
    paint()
    const w = wrap.current
    if (!w || typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(() => paint())
    ro.observe(w)
    void document.fonts?.ready.then(() => paint())
    return () => ro.disconnect()
  }, [paint])

  const finish = useCallback(() => {
    if (done.current) return
    done.current = true
    setRevealed(true)
  }, [])

  const cleared = (): number => {
    const c = canvas.current
    const ctx = c?.getContext('2d')
    if (!c || !ctx || !c.width || !c.height) return 0
    const data = ctx.getImageData(0, 0, c.width, c.height).data
    let clear = 0
    let total = 0
    for (let i = 3; i < data.length; i += 4 * 24) {
      total++
      if ((data[i] ?? 255) < 32) clear++
    }
    return total ? clear / total : 0
  }

  const scratchTo = (x: number, y: number) => {
    const c = canvas.current
    const ctx = c?.getContext('2d')
    if (!c || !ctx) return
    const dpr = c.width / (c.getBoundingClientRect().width || 1)
    ctx.globalCompositeOperation = 'destination-out'
    ctx.lineCap = 'round'
    ctx.lineJoin = 'round'
    ctx.lineWidth = BRUSH * dpr
    ctx.beginPath()
    const [lx, ly] = last.current ?? [x, y]
    ctx.moveTo(lx * dpr, ly * dpr)
    ctx.lineTo(x * dpr + 0.01, y * dpr)
    ctx.stroke()
    last.current = [x, y]
  }

  const check = () => {
    if (cleared() >= REVEAL_AT) {
      if (ready) finish()
      else wantReveal.current = true
    }
  }

  const pos = (e: ReactPointerEvent<HTMLCanvasElement>): [number, number] => {
    const r = e.currentTarget.getBoundingClientRect()
    return [e.clientX - r.left, e.clientY - r.top]
  }

  // Tell the page once the foil is gone (transitionend, or a timer when no transition runs).
  const told = useRef(false)
  const tell = useCallback(() => {
    if (told.current) return
    told.current = true
    onRevealed()
  }, [onRevealed])
  useEffect(() => {
    if (!revealed) return
    const t = setTimeout(tell, 650)
    return () => clearTimeout(t)
  }, [revealed, tell])

  // The server answered after the customer had already scratched enough.
  useEffect(() => {
    if (ready && wantReveal.current) finish()
  }, [ready, finish])

  // Button path: sweep the foil away by itself, then reveal.
  useEffect(() => {
    if (!autoReveal || !ready || done.current) return
    const c = canvas.current
    if (!c || prefersReducedMotion()) {
      finish()
      return
    }
    const { width, height } = c.getBoundingClientRect()
    const rows = 4
    const pts: Array<[number, number]> = []
    for (let r = 0; r <= rows; r++) {
      const y = (height * (r + 0.5)) / (rows + 1)
      pts.push(r % 2 ? [width - 12, y] : [12, y], r % 2 ? [12, y] : [width - 12, y])
    }
    let k = 0
    last.current = null
    const id = setInterval(() => {
      const p = pts[k++]
      if (!p) {
        clearInterval(id)
        finish()
        return
      }
      scratchTo(p[0], p[1])
    }, 70)
    return () => clearInterval(id)
    // scratchTo is stable enough for this one-shot sweep
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [autoReveal, ready, finish])

  return (
    <div ref={wrap} className="relative mx-auto aspect-[16/10] w-full max-w-[360px] select-none overflow-hidden rounded-2xl border border-line bg-surface shadow-md">
      <div className="absolute inset-0 flex items-center justify-center p-5 text-center">{face}</div>
      <canvas
        ref={canvas}
        aria-hidden="true"
        className={cn(
          'absolute inset-0 size-full touch-none transition-opacity duration-500 ease-standard',
          revealed ? 'pointer-events-none opacity-0' : disabled ? 'cursor-not-allowed' : 'cursor-pointer',
        )}
        onTransitionEnd={() => revealed && tell()}
        onPointerDown={(e) => {
          if (disabled || done.current) return
          e.currentTarget.setPointerCapture(e.pointerId)
          if (!started.current) {
            started.current = true
            onFirstScratch()
          }
          last.current = null
          const [x, y] = pos(e)
          scratchTo(x, y)
        }}
        onPointerMove={(e) => {
          if (!last.current || done.current) return
          const [x, y] = pos(e)
          scratchTo(x, y)
          if (++moves.current % 6 === 0) check()
        }}
        onPointerUp={() => {
          last.current = null
          if (!done.current) check()
        }}
        onPointerCancel={() => (last.current = null)}
      />
    </div>
  )
}
