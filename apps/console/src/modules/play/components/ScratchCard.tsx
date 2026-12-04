import { useCallback, useEffect, useRef, useState } from 'react'
import { cn } from '@owletly/ui'

/**
 * A scratch card preview: the prize sits under a foil the viewer rubs off with a finger or the mouse. Past 45%
 * cleared the foil falls away. `revealed` reveals it at once (the keyboard path); remount the card (React `key`)
 * for a fresh foil.
 */
export function ScratchCard({
  children,
  foil,
  revealed,
  onReveal,
  label,
  className,
}: {
  children: React.ReactNode
  /** Foil colour (the theme's secondary colour, or a neutral). */
  foil: string
  revealed: boolean
  onReveal: () => void
  label: string
  className?: string
}) {
  const canvas = useRef<HTMLCanvasElement>(null)
  const drawing = useRef(false)
  const moves = useRef(0)
  const [cleared, setCleared] = useState(false)

  const paint = useCallback(() => {
    const el = canvas.current
    if (!el) return
    const rect = el.getBoundingClientRect()
    const dpr = Math.min(2, window.devicePixelRatio || 1)
    el.width = Math.max(1, Math.round(rect.width * dpr))
    el.height = Math.max(1, Math.round(rect.height * dpr))
    const ctx = el.getContext('2d')
    if (!ctx) return
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
    ctx.globalCompositeOperation = 'source-over'
    // a CSS variable (the neutral foil) has to be resolved: canvas only takes concrete colours
    const varName = /^var\((--[\w-]+)\)$/.exec(foil)?.[1]
    ctx.fillStyle = varName ? getComputedStyle(el).getPropertyValue(varName).trim() || 'gray' : foil
    ctx.fillRect(0, 0, rect.width, rect.height)
    // a fine diagonal grain so it reads as foil, not as a flat button
    ctx.strokeStyle = 'rgba(255,255,255,0.14)'
    ctx.lineWidth = 1
    for (let x = -rect.height; x < rect.width; x += 6) {
      ctx.beginPath()
      ctx.moveTo(x, rect.height)
      ctx.lineTo(x + rect.height, 0)
      ctx.stroke()
    }
    ctx.fillStyle = 'rgba(255,255,255,0.92)'
    ctx.font = '600 15px Inter, system-ui, sans-serif'
    ctx.textAlign = 'center'
    ctx.textBaseline = 'middle'
    ctx.fillText(label, rect.width / 2, rect.height / 2)
  }, [foil, label])

  // paint once per mount; the parent remounts the card (key) for a fresh foil
  useEffect(() => paint(), [paint])
  const gone = cleared || revealed

  function scratch(e: React.PointerEvent<HTMLCanvasElement>) {
    const el = canvas.current
    const ctx = el?.getContext('2d')
    if (!el || !ctx) return
    const rect = el.getBoundingClientRect()
    ctx.globalCompositeOperation = 'destination-out'
    ctx.beginPath()
    ctx.arc(e.clientX - rect.left, e.clientY - rect.top, 18, 0, Math.PI * 2)
    ctx.fill()
    if (++moves.current % 8 === 0) {
      const { data } = ctx.getImageData(0, 0, el.width, el.height)
      let clear = 0
      for (let i = 3; i < data.length; i += 64) if (data[i] === 0) clear++
      if (clear / (data.length / 64) > 0.45) {
        setCleared(true)
        onReveal()
      }
    }
  }

  return (
    <div className={cn('relative overflow-hidden rounded-xl', className)}>
      <div className="flex min-h-36 items-center justify-center px-4 py-6 text-center">{children}</div>
      <canvas
        ref={canvas}
        aria-hidden="true"
        className={cn('absolute inset-0 size-full touch-none cursor-crosshair transition-opacity duration-500 motion-reduce:transition-none', gone && 'pointer-events-none opacity-0')}
        onPointerDown={(e) => {
          drawing.current = true
          e.currentTarget.setPointerCapture(e.pointerId)
          scratch(e)
        }}
        onPointerMove={(e) => drawing.current && scratch(e)}
        onPointerUp={() => (drawing.current = false)}
        onPointerCancel={() => (drawing.current = false)}
      />
    </div>
  )
}
