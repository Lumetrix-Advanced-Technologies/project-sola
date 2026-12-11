import type { ReactNode } from 'react'
import type { Message, TurnResult } from '@owletly/sdk/modules/closer'
import { Badge, cn } from '@owletly/ui'
import { HANDOFF_LABEL, flagLabel, intentLabel, languageLabel, skippedLabel } from '../lib/labels'
import { formatBdPhone, langOf } from '../lib/text'

type Entities = Record<string, unknown>

/** Entity chips worth showing (skip blanks and bookkeeping keys). */
function entityChips(e: Entities | null | undefined): Array<{ k: string; v: string }> {
  if (!e) return []
  const out: Array<{ k: string; v: string }> = []
  const codes = e.product_codes
  if (Array.isArray(codes) && codes.length) out.push({ k: 'Product', v: codes.join(', ') })
  const add = (k: string, key: string, fmt?: (v: string) => string) => {
    const v = e[key]
    if (v === null || v === undefined || v === '') return
    out.push({ k, v: fmt ? fmt(String(v)) : String(v) })
  }
  add('Size', 'size')
  add('Colour', 'color')
  add('Quantity', 'quantity')
  add('Mobile', 'phone', formatBdPhone)
  add('Address', 'address')
  add('District', 'district')
  return out
}

function Confidence({ value }: { value: number | null | undefined }) {
  if (typeof value !== 'number') return null
  const pct = Math.round(value * 100)
  const low = pct < 45
  return (
    <span className="inline-flex items-center gap-2">
      <span className="relative h-1.5 w-20 overflow-hidden rounded-full bg-fg/10" role="meter" aria-valuemin={0} aria-valuemax={100} aria-valuenow={pct} aria-label="Confidence">
        <span className={cn('absolute inset-y-0 left-0 rounded-full transition-[width] duration-500 motion-reduce:transition-none', low ? 'bg-down' : 'bg-inverse')} style={{ width: `${pct}%` }} />
      </span>
      <span className={cn('text-xs tabular-nums', low ? 'font-medium text-down' : 'text-fg-muted')}>{pct}%</span>
    </span>
  )
}

function Line({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="grid grid-cols-[92px_1fr] items-baseline gap-3 py-1.5 text-sm">
      <dt className="text-xs text-fg-subtle">{label}</dt>
      <dd className="min-w-0 text-fg">{children}</dd>
    </div>
  )
}

/** "What the agent understood": the newest customer message in detail, the earlier ones as a trail. */
export function TurnTrace({ messages, last }: { messages: Message[]; last: TurnResult | null }) {
  const inbound = messages.filter((m) => m.direction === 'in')
  const latest = inbound[inbound.length - 1]
  if (!latest) return null
  const isLastTurn = last?.inbound.id === latest.id
  const u = isLastTurn ? last?.understanding : undefined
  const replies = messages.filter((m) => m.reply_to_message_id === latest.id)
  const replyFlags = replies.flatMap((r) => r.flags ?? [])
  const engine = u?.provider ?? (latest.entities?.provider as string | undefined) ?? replies[0]?.provider ?? undefined
  const sentiment = u?.sentiment?.label ?? (latest.entities?.sentiment as string | undefined)
  const chips = entityChips(latest.entities)
  const earlier = inbound.slice(0, -1).slice(-5).reverse()
  return (
    <div className="flex flex-col gap-4">
      <div className="rounded-lg border border-line bg-surface">
        <p lang={langOf(latest.body)} className={cn('border-b border-line px-4 py-2.5 text-sm text-fg', langOf(latest.body) ? 'leading-[1.65]' : '')}>
          <span className="mr-1.5 text-xs text-fg-subtle">You wrote</span>“{latest.body || (latest.attachments?.length ? 'a photo' : '…')}”
        </p>
        <dl className="px-4 py-1.5">
          <Line label="Language">
            {languageLabel(latest.language)}
            {replies[0]?.language && replies[0].language !== latest.language ? <span className="text-fg-subtle">, replied in {languageLabel(replies[0].language)}</span> : null}
          </Line>
          <Line label="Intent">
            <span className="flex flex-wrap items-center gap-x-3 gap-y-1">
              <span className="font-medium">{intentLabel(latest.intent)}</span>
              <Confidence value={latest.confidence} />
            </span>
          </Line>
          <Line label="Picked up">
            {chips.length ? (
              <span className="flex flex-wrap gap-1">
                {chips.map((c) => (
                  <Badge key={c.k} lang={langOf(c.v)}>
                    <span className="text-fg-subtle">{c.k}</span> {c.v}
                  </Badge>
                ))}
              </span>
            ) : (
              <span className="text-fg-subtle">Nothing specific</span>
            )}
          </Line>
          {sentiment ? <Line label="Tone">{sentiment.charAt(0).toUpperCase() + sentiment.slice(1)}</Line> : null}
          {latest.flags?.length || replyFlags.length ? (
            <Line label="Notes">
              <span className="flex flex-wrap gap-1">
                {[...new Set([...(latest.flags ?? []), ...replyFlags])].map((f) => (
                  <Badge key={f} tone="degraded">
                    {flagLabel(f)}
                  </Badge>
                ))}
              </span>
            </Line>
          ) : null}
          {engine ? <Line label="Engine">{engine === 'owletly-brain' ? 'Owletly AI' : engine === 'core-heuristic' ? 'Built-in fallback' : engine}</Line> : null}
        </dl>
        {isLastTurn && (last?.skipped || last?.handoff_reason) ? (
          <p className="border-t border-line bg-degraded/8 px-4 py-2.5 text-sm text-fg">
            {last?.handoff_reason ? `Handed to your team: ${HANDOFF_LABEL[last.handoff_reason] ?? last.handoff_reason}.` : skippedLabel(last!.skipped!)}
          </p>
        ) : null}
      </div>
      {earlier.length ? (
        <div>
          <h4 className="mb-1.5 text-xs font-medium text-fg-subtle">Earlier messages</h4>
          <ol className="flex flex-col">
            {earlier.map((m) => (
              <li key={m.id} className="flex items-baseline gap-3 border-b border-line py-1.5 text-xs last:border-0">
                <span lang={langOf(m.body)} className="min-w-0 flex-1 truncate text-fg-muted">
                  {m.body || 'Photo'}
                </span>
                <span className="shrink-0 text-fg">{intentLabel(m.intent)}</span>
                <span className="w-16 shrink-0 text-right text-fg-subtle">{languageLabel(m.language)}</span>
              </li>
            ))}
          </ol>
        </div>
      ) : null}
    </div>
  )
}
