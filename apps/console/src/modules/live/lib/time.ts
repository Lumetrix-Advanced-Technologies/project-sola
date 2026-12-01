import { useEffect, useState } from 'react'

/** The current time, refreshed every `ms` while `active` (render-safe replacement for Date.now()). */
export function useNow(ms = 1000, active = true): number {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (!active) return
    const t = setInterval(() => setNow(Date.now()), ms)
    return () => clearInterval(t)
  }, [ms, active])
  return now
}
