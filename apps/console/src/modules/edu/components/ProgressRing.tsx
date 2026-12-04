import type { CSSProperties, ReactNode } from 'react'
import { cn } from '@owletly/ui'
import { ring } from '../lib/progress'

export interface ProgressRingProps {
  /** 0–100. */
  percent: number
  /** Outer size in px. Default 44. */
  size?: number
  /** Stroke width in px. Default size / 9. */
  stroke?: number
  /** Arc colour (a CSS colour or variable). Default the section's product colour. */
  color?: string
  /** Accessible sentence, e.g. "2 of 4 lessons done". */
  label: string
  /** Centre content (a number, a tick). */
  children?: ReactNode
  className?: string
}

/**
 * Course progress as a ring. Static on purpose: progress is data people read (motion.md §5), so the arc is drawn
 * where it is and simply redraws when the number changes. The track uses the hairline colour; the arc the product.
 */
export function ProgressRing({ percent, size = 44, stroke, color = 'var(--product, var(--color-accent))', label, children, className }: ProgressRingProps) {
  const sw = stroke ?? Math.max(3, Math.round(size / 9))
  const r = (size - sw) / 2
  const { circumference, offset } = ring(percent, r)
  const done = percent >= 100
  return (
    <span
      role="img"
      aria-label={label}
      className={cn('relative inline-flex shrink-0 items-center justify-center', className)}
      style={{ width: size, height: size } as CSSProperties}
    >
      <svg width={size} height={size} viewBox={`0 0 ${size} ${size}`} aria-hidden="true" className="-rotate-90">
        <circle cx={size / 2} cy={size / 2} r={r} fill="none" stroke="var(--color-line)" strokeWidth={sw} />
        {percent > 0 ? (
          <circle
            cx={size / 2}
            cy={size / 2}
            r={r}
            fill={done ? color : 'none'}
            fillOpacity={done ? 0.12 : undefined}
            stroke={color}
            strokeWidth={sw}
            strokeLinecap="round"
            strokeDasharray={circumference}
            strokeDashoffset={offset}
          />
        ) : null}
      </svg>
      {children ? <span className="absolute inset-0 flex items-center justify-center text-fg">{children}</span> : null}
    </span>
  )
}
