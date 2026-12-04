import type { SVGProps } from 'react'
import type { CloserChannel } from '@owletly/sdk/modules/closer'
import { cn } from '@owletly/ui'
import { CHANNEL_LABEL } from '../lib/labels'

/**
 * Monochrome channel marks drawn in the lucide grid (24 px, 1.75 stroke, currentColor) so they sit beside
 * lucide icons. Deliberately not the platforms' brand colours: one product accent per screen.
 */
export function ChannelGlyph({ channel, className, ...rest }: { channel: CloserChannel | string } & SVGProps<SVGSVGElement>) {
  const common = {
    viewBox: '0 0 24 24',
    fill: 'none',
    stroke: 'currentColor',
    strokeWidth: 1.75,
    strokeLinecap: 'round' as const,
    strokeLinejoin: 'round' as const,
    className: cn('size-4 shrink-0', className),
    'aria-hidden': true,
    ...rest,
  }
  if (channel === 'instagram')
    return (
      <svg {...common}>
        <rect x="3.5" y="3.5" width="17" height="17" rx="5" />
        <circle cx="12" cy="12" r="3.75" />
        <circle cx="17" cy="7" r="0.6" fill="currentColor" stroke="none" />
      </svg>
    )
  if (channel === 'whatsapp')
    return (
      <svg {...common}>
        <path d="M4.2 19.8l1.1-3.9A8.5 8.5 0 1 1 8.4 19l-4.2.8z" />
        <path d="M9.2 8.6c.2-.4.5-.5.8-.5h.4c.2 0 .4.1.5.4l.6 1.4c.1.2 0 .5-.1.6l-.5.6c.6 1.1 1.5 2 2.6 2.6l.6-.5c.2-.2.4-.2.6-.1l1.4.6c.3.1.4.3.4.5v.4c0 .3-.2.6-.5.8-.6.4-1.4.5-2.1.2a8.4 8.4 0 0 1-4.4-4.4c-.3-.7-.2-1.5.2-2.1z" />
      </svg>
    )
  // messenger (and anything unknown): speech bubble with the lightning stroke
  return (
    <svg {...common}>
      <path d="M12 3.5c-4.8 0-8.5 3.5-8.5 8 0 2.4 1 4.5 2.8 5.9v3.1l2.9-1.6c.9.3 1.8.4 2.8.4 4.8 0 8.5-3.5 8.5-8s-3.7-7.8-8.5-7.8z" />
      <path d="M7.5 13.6l3-3.2 2 1.8 3.9-2.6-3 3.3-2-1.8z" />
    </svg>
  )
}

/** Glyph + name, for places with room (thread header, filters). */
export function ChannelName({ channel, className }: { channel: CloserChannel; className?: string }) {
  return (
    <span className={cn('inline-flex items-center gap-1.5 text-fg-muted', className)}>
      <ChannelGlyph channel={channel} />
      <span>{CHANNEL_LABEL[channel] ?? channel}</span>
    </span>
  )
}
