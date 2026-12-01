import { lazy } from 'react'

/**
 * The status and advance-payment screens are a separate chunk: a shopper filling the form downloads only the
 * form. The chunk is requested the moment "Place order" is pressed, in parallel with the order request, so the
 * status screen is ready when the answer arrives.
 */
const loadStatus = () => import('./StatusScreen')
const loadAdvance = () => import('./AdvanceScreen')

export function preloadStatus(): void {
  void loadStatus()
}

export const StatusScreen = lazy(() => loadStatus().then((m) => ({ default: m.StatusScreen })))
export const AdvanceScreen = lazy(() => loadAdvance().then((m) => ({ default: m.AdvanceScreen })))
