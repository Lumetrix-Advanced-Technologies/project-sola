import { useId, useMemo, useState, type ReactNode } from 'react'
import { ArrowDownRight, ArrowUpRight, Minus } from 'lucide-react'
import { cn } from '../lib/cn'
import { formatPercent } from '../lib/format'
import { Skeleton } from './Skeleton'

export interface StatDelta {
  /** Fractional change: 0.124 = +12.4% */
  value: number
  /** Named comparison period — always say what the delta is against. */
  period: string
  /** Whether "up" is good for this metric (orders: up; refusals: down). Default up. */
  goodWhen?: 'up' | 'down'
}

export interface StatTileProps {
  /** Sentence case, no trailing colon. */
  label: ReactNode
  /** Pre-formatted value (use formatMoneyCompact / formatCompactNumber). */
  value: ReactNode
  delta?: StatDelta
  /** ~12 points, oldest first. The last point is the current period. */
  trend?: number[]
  /** Format a trend value for the hover readout. */
  formatTrend?: (v: number) => string
  /** Label each trend point for the readout (e.g. dates). */
  trendLabels?: string[]
  hint?: ReactNode
  loading?: boolean
  className?: string
}

/**
 * KPI tile: label · value · signed delta vs a named period · sparkline.
 * Delta colour = direction × whether up is good, and always carries an arrow + sign (never colour alone).
 */
export function StatTile({ label, value, delta, trend, formatTrend, trendLabels, hint, loading, className }: StatTileProps) {
  return (
    <div className={cn('flex min-w-0 flex-col gap-3 rounded-lg border border-line bg-surface p-4', className)}>
      <div className="flex items-start justify-between gap-2">
        <span className="text-sm text-fg-muted">{label}</span>
        {hint ? <span className="text-xs text-fg-faint">{hint}</span> : null}
      </div>
      {loading ? (
        <Skeleton className="h-8 w-28" />
      ) : (
        <div className="flex items-end justify-between gap-3">
          <div className="flex min-w-0 flex-col gap-1">
            <span className="truncate text-[28px] font-semibold leading-8 tracking-[-0.02em] text-fg">{value}</span>
            {delta ? <DeltaLine delta={delta} /> : null}
          </div>
          {trend && trend.length > 1 ? (
            <Sparkline data={trend} format={formatTrend} labels={trendLabels} className="mb-1 shrink-0" />
          ) : null}
        </div>
      )}
    </div>
  )
}

function DeltaLine({ delta }: { delta: StatDelta }) {
  const dir = delta.value > 0.0005 ? 'up' : delta.value < -0.0005 ? 'down' : 'flat'
  const good = dir === 'flat' ? null : dir === (delta.goodWhen ?? 'up')
  const Icon = dir === 'up' ? ArrowUpRight : dir === 'down' ? ArrowDownRight : Minus
  return (
    <span className="flex items-center gap-1 text-xs">
      <span className={cn('inline-flex items-center gap-0.5 font-medium', good === null ? 'text-fg-subtle' : good ? 'text-ok' : 'text-down')}>
        <Icon className="size-3.5" aria-hidden="true" />
        {formatPercent(delta.value, 1, true)}
      </span>
      <span className="text-fg-subtle">{delta.period}</span>
    </span>
  )
}

export interface SparklineProps {
  data: number[]
  width?: number
  height?: number
  format?: (v: number) => string
  labels?: string[]
  className?: string
}

/** 2px line in the de-emphasis ink, a 10% wash, the current point in accent. Hover shows a readout. */
export function Sparkline({ data, width = 96, height = 32, format = (v) => v.toLocaleString('en-US'), labels, className }: SparklineProps) {
  const gid = useId()
  const [hover, setHover] = useState<number | null>(null)
  const pad = 4
  const { pts, line, area } = useMemo(() => {
    const min = Math.min(...data)
    const max = Math.max(...data)
    const span = max - min || 1
    const step = (width - pad * 2) / (data.length - 1)
    const pts = data.map((v, i) => [pad + i * step, pad + (height - pad * 2) * (1 - (v - min) / span)] as const)
    const line = pts.map(([x, y], i) => `${i ? 'L' : 'M'}${x.toFixed(1)} ${y.toFixed(1)}`).join('')
    const last = pts[pts.length - 1]
    const first = pts[0]
    const area = last && first ? `${line}L${last[0].toFixed(1)} ${height}L${first[0].toFixed(1)} ${height}Z` : ''
    return { pts, line, area }
  }, [data, width, height])
  const last = pts[pts.length - 1]
  const hp = hover !== null ? pts[hover] : undefined
  const summary = `Trend: from ${format(data[0] ?? 0)} to ${format(data[data.length - 1] ?? 0)}, low ${format(Math.min(...data))}, high ${format(Math.max(...data))}`
  return (
    <div className={cn('relative', className)}>
      <svg
        width={width}
        height={height}
        viewBox={`0 0 ${width} ${height}`}
        role="img"
        aria-label={summary}
        className="overflow-visible"
        onPointerMove={(e) => {
          const r = e.currentTarget.getBoundingClientRect()
          const x = ((e.clientX - r.left) / r.width) * width
          const i = Math.round(((x - pad) / (width - pad * 2)) * (data.length - 1))
          setHover(Math.max(0, Math.min(data.length - 1, i)))
        }}
        onPointerLeave={() => setHover(null)}
      >
        <defs>
          <linearGradient id={gid} x1="0" x2="0" y1="0" y2="1">
            <stop offset="0" stopColor="var(--color-fg-faint)" stopOpacity="0.16" />
            <stop offset="1" stopColor="var(--color-fg-faint)" stopOpacity="0" />
          </linearGradient>
        </defs>
        <path d={area} fill={`url(#${gid})`} />
        <path d={line} fill="none" stroke="var(--color-fg-faint)" strokeWidth="2" strokeLinejoin="round" strokeLinecap="round" />
        {hp ? <line x1={hp[0]} x2={hp[0]} y1={0} y2={height} stroke="var(--color-line-strong)" strokeWidth="1" /> : null}
        {last ? <circle cx={last[0]} cy={last[1]} r="4" fill="var(--color-accent)" stroke="var(--color-surface)" strokeWidth="2" /> : null}
        {hp && hover !== data.length - 1 ? <circle cx={hp[0]} cy={hp[1]} r="4" fill="var(--color-fg-muted)" stroke="var(--color-surface)" strokeWidth="2" /> : null}
        {/* invisible hit area larger than the marks */}
        <rect x={0} y={-6} width={width} height={height + 12} fill="transparent" />
      </svg>
      {hover !== null ? (
        <div className="pointer-events-none absolute bottom-full right-0 mb-1.5 whitespace-nowrap rounded-md bg-inverse px-2 py-1 text-xs text-on-inverse shadow-popover">
          <span className="font-semibold">{format(data[hover] ?? 0)}</span>
          {labels?.[hover] ? <span className="ml-1.5 opacity-70">{labels[hover]}</span> : null}
        </div>
      ) : null}
    </div>
  )
}
