import type { HTMLAttributes } from 'react'
import { formatDateTime, formatRelative, toDate, type DateStyle } from '../lib/format'

export interface DateTimeProps extends Omit<HTMLAttributes<HTMLTimeElement>, 'children'> {
  value: Date | string | number | null | undefined
  /** Default "datetime". All formats render in Asia/Dhaka. */
  format?: DateStyle
}

/** <time> in Asia/Dhaka; the exact timestamp is always available on hover. */
export function DateTime({ value, format = 'datetime', ...rest }: DateTimeProps) {
  if (value === null || value === undefined || value === '') return <span className="text-fg-faint">—</span>
  const d = toDate(value)
  if (Number.isNaN(d.getTime())) return <span className="text-fg-faint">—</span>
  const text = format === 'relative' ? formatRelative(d) : formatDateTime(d, format)
  return (
    <time dateTime={d.toISOString()} title={`${formatDateTime(d, 'datetime')} (Dhaka)`} className="whitespace-nowrap" {...rest}>
      {text}
    </time>
  )
}
