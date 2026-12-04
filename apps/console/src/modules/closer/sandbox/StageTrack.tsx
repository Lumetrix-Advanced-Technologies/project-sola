import { Hand } from 'lucide-react'
import type { ConversationStage } from '@owletly/sdk/modules/closer'
import { cn } from '@owletly/ui'

const STEPS = [
  { stage: 'browsing', label: 'Browsing' },
  { stage: 'quoting', label: 'Quoted a price' },
  { stage: 'collecting_details', label: 'Taking details' },
  { stage: 'checkout_sent', label: 'Checkout link sent' },
  { stage: 'ordered', label: 'Ordered' },
] as const

function indexOf(stage: ConversationStage | undefined): number {
  switch (stage) {
    case undefined:
    case 'browsing':
      return 0
    case 'quoting':
      return 1
    case 'collecting_details':
      return 2
    case 'awaiting_confirmation':
    case 'checkout_sent':
      return 3
    case 'ordered':
    case 'support':
      return 4
    case 'handoff':
      return -1
  }
}

/**
 * Where the sale is, on the agent's own stage machine. The owletly dot travels along the track as the agent
 * moves the conversation: the one moment of motion on the page, so the reader sees the sale progress.
 */
export function StageTrack({ stage, started }: { stage: ConversationStage | undefined; started: boolean }) {
  const handoff = stage === 'handoff'
  const idx = Math.max(0, indexOf(stage))
  const pct = (idx / (STEPS.length - 1)) * 100
  const label = (i: number) => (i === 3 && stage === 'awaiting_confirmation' ? 'Confirming in chat' : i === 4 && stage === 'support' ? 'Ordered, now support' : STEPS[i]!.label)
  return (
    <div className="relative">
      <ol aria-label="Sale progress" className={cn('relative grid grid-cols-5 transition-opacity duration-300', handoff && 'opacity-40')}>
        {/* track */}
        <span aria-hidden="true" className="absolute left-[10%] right-[10%] top-[9px] h-0.5 rounded-full bg-line" />
        <span
          aria-hidden="true"
          className="absolute left-[10%] top-[9px] h-0.5 rounded-full bg-inverse transition-[width] duration-700 ease-enter motion-reduce:transition-none"
          style={{ width: `${pct * 0.8}%` }}
        />
        {STEPS.map((s, i) => {
          const done = started && i < idx
          const current = started && i === idx && !handoff
          return (
            <li key={s.stage} aria-current={current ? 'step' : undefined} className="relative flex flex-col items-center gap-2 text-center">
              <span
                aria-hidden="true"
                className={cn(
                  'relative z-[1] flex size-5 items-center justify-center rounded-full border-2 transition-colors duration-500',
                  current ? 'border-accent bg-accent' : done ? 'border-inverse bg-inverse' : 'border-line-strong bg-surface',
                )}
              >
                {current ? <span className="absolute inset-[-6px] rounded-full border border-accent/40 motion-safe:animate-ping" style={{ animationIterationCount: 2 }} /> : null}
              </span>
              <span className={cn('px-0.5 text-2xs leading-tight sm:text-xs', current ? 'font-semibold text-fg' : done ? 'text-fg-muted' : 'text-fg-subtle')}>
                {label(i)}
                {current ? <span className="sr-only"> (current step)</span> : done ? <span className="sr-only"> (done)</span> : null}
              </span>
            </li>
          )
        })}
      </ol>
      {handoff ? (
        <p className="absolute inset-x-0 top-0 mx-auto flex w-fit items-center gap-1.5 rounded-full border border-degraded/40 bg-surface px-3 py-1 text-xs font-medium text-fg shadow-sm">
          <Hand className="size-3.5 text-degraded" aria-hidden="true" />
          Handed to your team
        </p>
      ) : null}
    </div>
  )
}
