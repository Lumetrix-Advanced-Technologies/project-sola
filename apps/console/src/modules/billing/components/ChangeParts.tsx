import { useState, type ReactNode } from 'react'
import { CalendarClock, Check, CircleDot, Wallet } from 'lucide-react'
import { newIdempotencyKey } from '@owletly/sdk'
import type { BillingProvider } from '@owletly/sdk/modules/billing'
import { cn } from '@owletly/ui'
import type { payChoice } from '../lib/pay'

/** The parts the module picker and the plan picker share (pages/Modules.tsx, pages/Products.tsx). */

export function Callout({ icon, tone, title, children }: { icon: ReactNode; tone: 'info' | 'warn' | 'ok'; title: string; children: ReactNode }) {
  return (
    <div
      className={cn(
        'flex items-start gap-3 rounded-xl border px-4 py-3 text-sm',
        tone === 'info' && 'border-info/25 bg-info/6',
        tone === 'warn' && 'border-degraded/30 bg-degraded/6',
        tone === 'ok' && 'border-ok/25 bg-ok/6',
      )}
    >
      <span className={cn('mt-0.5 shrink-0 [&_svg]:size-4', tone === 'warn' ? 'text-degraded' : tone === 'ok' ? 'text-ok' : 'text-info')} aria-hidden="true">
        {icon}
      </span>
      <div className="min-w-0">
        <p className="font-medium text-fg">{title}</p>
        <p className="text-fg-muted">{children}</p>
      </div>
    </div>
  )
}

type When = 'now' | 'later' | 'money' | 'none'

function WhenIcon({ when }: { when: When }) {
  const cls = 'mt-0.5 size-4 shrink-0'
  if (when === 'later') return <CalendarClock className={cn(cls, 'text-fg-subtle')} aria-label="Later" />
  if (when === 'money') return <Wallet className={cn(cls, 'text-accent-strong')} aria-label="Charge" />
  if (when === 'now') return <Check className={cn(cls, 'text-ok')} aria-label="Now" />
  return <CircleDot className={cn(cls, 'text-fg-subtle')} aria-hidden="true" />
}

/** What a change does now, later and to the bill, one line each. */
export function WhenList({ title, lines }: { title: string; lines: readonly { when: When; text: string }[] }) {
  return (
    <div className="rounded-lg bg-surface-2 px-3.5 py-3">
      <h3 className="mb-2 text-xs font-medium uppercase tracking-wide text-fg-subtle">{title}</h3>
      <ul className="flex flex-col gap-2 text-sm">
        {lines.map((l, i) => (
          <li key={i} className="flex items-start gap-2">
            <WhenIcon when={l.when} />
            <span className="text-fg">{l.text}</span>
          </li>
        ))}
      </ul>
    </div>
  )
}

/**
 * Bangladesh: the wallet an invoice paid now is paid with (bKash or Nagad), a choice only when there are two, and a
 * note for the ones that cannot take it now.
 */
export function WalletChoice({ wallets, chosen, onChoose, name }: { wallets: ReturnType<typeof payChoice> | null; chosen: BillingProvider | undefined; onChoose: (p: BillingProvider | undefined) => void; name: string }) {
  return (
    <>
      {wallets && wallets.options.length > 1 ? (
        <fieldset className="flex flex-col gap-1.5">
          <legend className="mb-1 text-xs text-fg-subtle">Pay with</legend>
          <div className="grid grid-cols-2 gap-2">
            {wallets.options.map((o) => (
              <label
                key={o.provider}
                className={cn(
                  'flex cursor-pointer items-center gap-2 rounded-lg border px-3 py-2 text-sm text-fg has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-focus',
                  chosen === o.provider ? 'border-fg bg-surface-2' : 'border-line hover:border-line-strong',
                )}
              >
                <input type="radio" name={name} checked={chosen === o.provider} onChange={() => onChoose(o.provider)} className="accent-[var(--color-fg)]" />
                {o.name}
              </label>
            ))}
          </div>
        </fieldset>
      ) : null}
      {wallets?.unavailable.length ? <p className="text-xs text-fg-subtle">{wallets.unavailable.map((u) => `${u.name} is ${u.reason}.`).join(' ')}</p> : null}
    </>
  )
}

/** Under a pay button: where the owner comes back to, or that the provider is the simulator. */
export function PayModeNote({ mode }: { mode: string | undefined }) {
  return (
    <p className="text-xs text-fg-subtle">
      {mode === 'live' ? 'You come back here when the payment is done.' : 'Test mode: the payment page is a simulation and no real money moves.'}
    </p>
  )
}

/** An idempotency key per selection: a new selection is a new request (the server voids the old one's open invoice). */
export function useSelectionKey(selection: string): string {
  const [keyed, setKeyed] = useState(() => ({ sig: selection, key: newIdempotencyKey() }))
  if (keyed.sig !== selection) setKeyed({ sig: selection, key: newIdempotencyKey() })
  return keyed.key
}
