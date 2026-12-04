import { useEffect, useState } from 'react'
import { DHAKA_TZ } from '@owletly/ui'

/** The current time in ms, refreshed every `everyMs`, so render never calls Date.now() itself. */
export function useNow(everyMs = 30_000): number {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), everyMs)
    return () => clearInterval(t)
  }, [everyMs])
  return now
}

/** RFC 3339 → the value of an <input type="datetime-local"> showing Dhaka wall-clock time. */
export function toDhakaInput(iso: string | null | undefined): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  const p = Object.fromEntries(
    new Intl.DateTimeFormat('en-CA', {
      timeZone: DHAKA_TZ,
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      hourCycle: 'h23',
    })
      .formatToParts(d)
      .map((x) => [x.type, x.value]),
  )
  return `${p.year}-${p.month}-${p.day}T${p.hour}:${p.minute}`
}

/** A datetime-local value read as Dhaka time (UTC+6, no DST) → RFC 3339, or null when blank/invalid. */
export function fromDhakaInput(value: string): string | null {
  if (!/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}$/.test(value)) return null
  const d = new Date(`${value}:00+06:00`)
  return Number.isNaN(d.getTime()) ? null : d.toISOString()
}

/** Today's date in Dhaka as YYYY-MM-DD. */
export function dhakaDate(now = new Date()): string {
  return new Intl.DateTimeFormat('en-CA', { timeZone: DHAKA_TZ }).format(now)
}
