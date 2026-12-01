import { useMemo, type CSSProperties } from 'react'

/** One burst of paper in the prize colours, from the middle of the game. Decorative; skipped for reduced motion. */
export function Confetti({ colors, pieces = 36 }: { colors: string[]; pieces?: number }) {
  const bits = useMemo(
    () =>
      Array.from({ length: pieces }, (_, i) => {
        const angle = (i / pieces) * Math.PI * 2 + Math.random() * 0.4
        const dist = 110 + Math.random() * 150
        return {
          dx: Math.cos(angle) * dist,
          dy: Math.sin(angle) * dist * 0.8 + 120,
          r: Math.round(Math.random() * 720 - 360),
          c: colors[i % Math.max(1, colors.length)] ?? 'var(--color-product)',
          w: 6 + Math.round(Math.random() * 4),
          round: i % 3 === 0,
          delay: Math.round(Math.random() * 120),
        }
      }),
    [colors, pieces],
  )
  return (
    <div aria-hidden="true" className="pointer-events-none absolute left-1/2 top-1/2 z-20 size-0 motion-reduce:hidden">
      {bits.map((b, i) => (
        <span
          key={i}
          className="sola-confetti absolute block"
          style={
            {
              '--dx': `${b.dx}px`,
              '--dy': `${b.dy}px`,
              '--r': `${b.r}deg`,
              width: b.w,
              height: b.round ? b.w : b.w * 0.45,
              background: b.c,
              borderRadius: b.round ? 999 : 1,
              animationDelay: `${b.delay}ms`,
            } as CSSProperties
          }
        />
      ))}
    </div>
  )
}
