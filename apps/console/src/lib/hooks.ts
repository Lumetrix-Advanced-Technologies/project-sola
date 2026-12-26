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

/** The current time in ms, refreshed every `everyMs` while `active`, so render never calls Date.now() itself. */
export function useNow(everyMs: number, active = true): number {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (!active) return
    const t = setInterval(() => setNow(Date.now()), everyMs)
    return () => clearInterval(t)
  }, [everyMs, active])
  return now
}

/**
 * URL search params as filter state, so filters survive a reload and can be shared. Setting "" removes the
 * key. Replaces the history entry so typing in a search box does not flood Back.
 */
export function useFilterParams(): [URLSearchParams, (patch: Record<string, string | null | undefined>) => void] {
  const [params, setParams] = useSearchParams()
  const set = (patch: Record<string, string | null | undefined>) =>
    setParams(
      (prev) => {
        const next = new URLSearchParams(prev)
        for (const [k, v] of Object.entries(patch)) {
          if (v) next.set(k, v)
          else next.delete(k)
        }
        return next
      },
      { replace: true },
    )
  return [params, set]
}

/** One URL search param as state. */
export function useParamState(key: string, fallback = ''): [string, (v: string) => void] {
  const [params, set] = useFilterParams()
  return [params.get(key) ?? fallback, (v: string) => set({ [key]: v })]
}

/** A search box bound to a URL param: typing is instant, the URL (and the query) follow after a pause. */
export function useSearchBox(key = 'q', ms = 300): { value: string; setValue: (v: string) => void; committed: string } {
  const [committed, setCommitted] = useParamState(key)
  const [value, setValue] = useState(committed)
  const [seen, setSeen] = useState(committed)
  const debounced = useDebounced(value.trim(), ms)
  // Back/forward or "Clear filters" changed the URL under the box: follow it (state adjusted while rendering).
  if (committed !== seen) {
    setSeen(committed)
    if (committed !== value.trim()) setValue(committed)
  }
  useEffect(() => {
    if (debounced !== committed) setCommitted(debounced)
    // eslint-disable-next-line react-hooks/exhaustive-deps -- push the debounced box into the URL only
  }, [debounced])
  return { value, setValue, committed }
}
