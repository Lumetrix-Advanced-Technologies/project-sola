import { useMemo, type CSSProperties } from 'react'

/** A fixed pseudo-random value in [0, 1) per piece and channel: renders stay pure and the burst still looks random. */
function scatter(i: number, channel: number): number {
  const x = Math.sin(i * 12.9898 + channel * 78.233) * 43758.5453
  return x - Math.floor(x)
}

/** One burst of paper in the prize colours, from the middle of the game. Decorative; skipped for reduced motion. */
export function Confetti({ colors, pieces = 36 }: { colors: string[]; pieces?: number }) {
  const bits = useMemo(
    () =>
      Array.from({ length: pieces }, (_, i) => {
        const angle = (i / pieces) * Math.PI * 2 + scatter(i, 1) * 0.4
        const dist = 110 + scatter(i, 2) * 150
        return {
          dx: Math.cos(angle) * dist,
          dy: Math.sin(angle) * dist * 0.8 + 120,
          r: Math.round(scatter(i, 3) * 720 - 360),
          c: colors[i % Math.max(1, colors.length)] ?? 'var(--color-product)',
          w: 6 + Math.round(scatter(i, 4) * 4),
          round: i % 3 === 0,
          delay: Math.round(scatter(i, 5) * 120),
        }
      }),
    [colors, pieces],
  )
  return (
    <div aria-hidden="true" className="pointer-events-none absolute left-1/2 top-1/2 z-20 size-0 motion-reduce:hidden">
      {bits.map((b, i) => (
        <span
          key={i}
          className="owletly-confetti absolute block"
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
