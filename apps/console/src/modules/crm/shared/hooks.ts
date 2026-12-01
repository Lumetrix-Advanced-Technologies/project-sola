import { useEffect, useState } from 'react'
import { useSearchParams } from 'react-router'

/** The value after it has stopped changing for `ms` (search boxes). */
export function useDebounced<T>(value: T, ms = 250): T {
  const [v, setV] = useState(value)
  useEffect(() => {
    const t = setTimeout(() => setV(value), ms)
    return () => clearTimeout(t)
  }, [value, ms])
  return v
}

/**
 * One URL search param as state (filters survive reloads and are shareable). Setting "" removes it.
 * Replaces the history entry so typing in a search box does not flood Back.
 */
export function useParamState(key: string, fallback = ''): [string, (v: string) => void] {
  const [params, setParams] = useSearchParams()
  const value = params.get(key) ?? fallback
  const set = (v: string) =>
    setParams(
      (prev) => {
        const next = new URLSearchParams(prev)
        if (v) next.set(key, v)
        else next.delete(key)
        return next
      },
      { replace: true },
    )
  return [value, set]
}
