import { Link } from 'react-router'
import { ArrowRight, Coins } from 'lucide-react'
import { Badge, Skeleton, buttonClass } from '@owletly/ui'
import { useTokens } from '../lib/queries'
import { BALANCE_LOOK, MODE_TEXT, aiChatsText, balanceState, formatTokens } from '../lib/tokens'

/**
 * The action-token balance on the Plan & billing page (ADR-0027): what is left, what it buys, whether Owletly counts
 * yet, and the way to the tokens page and the plans. Quiet when the token API is unavailable (the page's own state
 * stays readable).
 */
export function TokenSummary() {
  const q = useTokens()
  if (q.isPending) return <Skeleton className="h-24 w-full rounded-xl" />
  if (!q.data) return null
  const v = q.data
  const state = balanceState(v.balance)
  const look = BALANCE_LOOK[state]
  return (
    <section aria-labelledby="token-summary-h" className="flex flex-wrap items-center gap-x-6 gap-y-3 rounded-xl border border-line bg-surface px-5 py-4 sm:px-6">
      <div className="flex min-w-0 flex-1 basis-64 items-start gap-3">
        <span className="mt-0.5 grid size-9 shrink-0 place-items-center rounded-lg bg-accent-soft text-accent-strong" aria-hidden="true">
          <Coins className="size-4.5" />
        </span>
        <div className="min-w-0">
          <h2 id="token-summary-h" className="text-sm text-fg-muted">
            Action tokens
          </h2>
          <p className="flex flex-wrap items-baseline gap-x-2">
            <span className="font-display text-2xl font-semibold tabular-nums text-fg">{formatTokens(v.balance.available)}</span>
            <span className="text-sm text-fg-muted">left, {aiChatsText(v.balance.available)}</span>
          </p>
        </div>
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <Badge tone={look.tone}>{look.label}</Badge>
        <Badge tone={MODE_TEXT[v.mode].tone}>{MODE_TEXT[v.mode].label}</Badge>
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <Link to="/billing/products" className={buttonClass({ variant: 'ghost', size: 'sm' })}>
          Compare plans
        </Link>
        <Link to="/billing/tokens" className={buttonClass({ variant: 'secondary', size: 'sm' })}>
          Tokens and usage <ArrowRight aria-hidden="true" />
        </Link>
      </div>
    </section>
  )
}
