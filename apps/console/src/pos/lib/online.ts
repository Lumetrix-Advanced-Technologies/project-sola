import { useSyncExternalStore } from 'react'

/** navigator.onLine as React state: a hint only (a captive Wi-Fi is "online"); the queue's sends are the truth. */
export function useOnline(): boolean {
  return useSyncExternalStore(
    (l) => {
      window.addEventListener('online', l)
      window.addEventListener('offline', l)
      return () => {
        window.removeEventListener('online', l)
        window.removeEventListener('offline', l)
      }
    },
    () => navigator.onLine,
    () => true,
  )
}
