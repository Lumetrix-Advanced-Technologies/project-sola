import { RefreshCw } from 'lucide-react'
import { Button, DateTime, Tooltip } from '@owletly/ui'

/**
 * The visible "Refresh" of a read that does not poll. An audited read (lib/audited.ts) happens only on an operator
 * action, never on a timer: this button is how the operator reads again, and when it was last read is on screen.
 */
export function RefreshRead({
  onRefresh,
  refreshing,
  readAt,
  audited = true,
  label = 'Refresh',
}: {
  onRefresh: () => unknown
  refreshing: boolean
  /** When the data on screen was read (React Query's dataUpdatedAt; 0 = not yet). */
  readAt?: number
  /** Whether pressing it is an audited read: says so in the tooltip. */
  audited?: boolean
  /** The accessible name, when a page has more than one (e.g. "Refresh billing"). */
  label?: string
}) {
  return (
    <span className="inline-flex items-center gap-2">
      {readAt ? (
        <span className="hidden text-xs text-fg-subtle sm:inline">
          Read <DateTime value={readAt} format="time" />
        </span>
      ) : null}
      <Tooltip content={audited ? 'Read it again now. Recorded in this tenant’s audit log with your access reason.' : 'Read it again now.'}>
        <Button size="sm" icon={<RefreshCw />} loading={refreshing} aria-label={label === 'Refresh' ? undefined : label} onClick={() => void onRefresh()}>
          Refresh
        </Button>
      </Tooltip>
    </span>
  )
}
