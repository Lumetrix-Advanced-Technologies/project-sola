import type { Connection, PlatformView } from '@owletly/sdk/modules/connect'

/** What every tab of a connection gets. */
export interface DetailProps {
  connection: Connection
  /** The platform's profile (capabilities, settings specs, gate); undefined while it loads. */
  platform: PlatformView | undefined
  canManage: boolean
  /** Jump to another tab ("See all runs"). */
  onTab: (tab: string) => void
}
