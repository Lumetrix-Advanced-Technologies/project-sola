import { useMemo } from 'react'
import { encode } from 'uqr'
import { cn } from '../lib/cn'

export interface QrCodeProps {
  /** What the code holds (an otpauth:// address for two-step login). */
  value: string
  /** Rendered width and height in px. Default 184. */
  size?: number
  /** Accessible name. */
  label: string
  className?: string
}

/**
 * A QR code as inline SVG (one path), so no image URL, canvas or third party is involved: it renders under every app's
 * CSP. Dark modules on white with a quiet zone, whatever the theme, so phone cameras read it in dark mode too.
 */
export function QrCode({ value, size = 184, label, className }: QrCodeProps) {
  const { d, n } = useMemo(() => {
    const qr = encode(value, { ecc: 'M', border: 0 })
    let path = ''
    qr.data.forEach((row, y) =>
      row.forEach((dark, x) => {
        if (dark) path += `M${x} ${y}h1v1h-1z`
      }),
    )
    return { d: path, n: qr.size }
  }, [value])
  const quiet = 4
  return (
    <svg
      role="img"
      aria-label={label}
      viewBox={`${-quiet} ${-quiet} ${n + 2 * quiet} ${n + 2 * quiet}`}
      width={size}
      height={size}
      shapeRendering="crispEdges"
      className={cn('shrink-0 rounded-md bg-white', className)}
    >
      <rect x={-quiet} y={-quiet} width={n + 2 * quiet} height={n + 2 * quiet} fill="#FFFFFF" />
      <path d={d} fill="#0E2E32" />
    </svg>
  )
}
