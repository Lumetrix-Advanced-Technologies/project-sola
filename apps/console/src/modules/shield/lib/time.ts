import { useEffect, useState } from 'react'

/** The current time, refreshed every `ms` (render-safe replacement for Date.now()). */
export function useNow(ms = 60_000): number {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), ms)
    return () => clearInterval(t)
  }, [ms])
  return now
}
