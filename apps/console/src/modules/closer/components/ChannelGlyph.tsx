import type { CloserChannel } from '@owletly/sdk/modules/closer'
import { cn } from '@owletly/ui'
import { ChannelGlyph } from '../../crm/shared/ui'
import { CHANNEL_LABEL } from '../lib/labels'

/** The monochrome channel marks (crm's: Messenger's speech bubble for anything unknown). */
export { ChannelGlyph }

/** Glyph + name, for places with room (thread header, filters). */
export function ChannelName({ channel, className }: { channel: CloserChannel; className?: string }) {
  return (
    <span className={cn('inline-flex items-center gap-1.5 text-fg-muted', className)}>
      <ChannelGlyph channel={channel} />
      <span>{CHANNEL_LABEL[channel] ?? channel}</span>
    </span>
  )
}
