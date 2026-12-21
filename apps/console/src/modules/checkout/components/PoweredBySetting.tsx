import { useId } from 'react'
import { Link } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { identity, identityKeys } from '@owletly/sdk'
import type { Subscription } from '@owletly/sdk/modules/billing'
import { checkout, checkoutKeys, type CheckoutMeta } from '@owletly/sdk/modules/checkout'
import { useOwletlyMutation, useOwletlyQuery, useSession } from '@owletly/sdk/react'
import { Switch } from '@owletly/ui'
import { ProblemNotice } from '../../closer/components/ProblemNotice'
import { useSubscription } from '../../billing/lib/queries'
import { canReadBilling } from '../../payments/lib/access'

/**
 * Whether the workspace is on a paid plan, as owletly-core decides it for this setting (checkout settings.go
 * `paidPlan`): an active, past-due or grace subscription with a price above zero. The free plan, a trial and the
 * internal alpha's plan are not paid. null: unknown (no permission to read billing, or not loaded yet).
 */
export function isPaidPlan(sub: Pick<Subscription, 'status' | 'amount'> | undefined | null): boolean | null {
  if (!sub) return null
  return (sub.status === 'active' || sub.status === 'past_due' || sub.status === 'grace') && sub.amount.minor > 0
}

function usePaidPlan(): { paid: boolean | null; canSeePlans: boolean } {
  const session = useSession()
  const me = useOwletlyQuery(identityKeys.me(), (c, { signal }) => identity.me(c, { signal }), { enabled: Boolean(session), staleTime: 5 * 60_000 })
  const canSeePlans = canReadBilling(me.data?.roles ?? session?.claims.roles, me.data?.permissions)
  const sub = useSubscription(canSeePlans)
  return { paid: canSeePlans ? isPaidPlan(sub.data) : null, canSeePlans }
}

/**
 * The "Powered by Owletly" line on the shop's checkout pages (D-587: a small plain-text line; the shop is always the
 * seller). Founders' B-08 (2026-12-07): it shows on every plan, and only a paid plan may turn it off (PUT
 * /v1/checkout/settings answers 403 paid_plan_required otherwise; on an unpaid plan shoppers see it whatever was saved).
 * The switch follows the request (shown in its new position while saving, back on failure).
 */
export function PoweredBySetting({ on, canChange }: { on: boolean; canChange: boolean }) {
  const qc = useQueryClient()
  const id = useId()
  const { paid, canSeePlans } = usePaidPlan()
  const save = useOwletlyMutation((c, next: boolean) => checkout.updateSettings(c, { show_powered_by: next }), {
    onSuccess: (res) => {
      qc.setQueryData<CheckoutMeta>(checkoutKeys.meta(), (m) => (m ? { ...m, settings: res.settings } : m))
    },
  })
  const locked = paid === false
  // on an unpaid plan the line shows whatever was saved before (B-08)
  const shown = locked ? true : save.isPending && typeof save.variables === 'boolean' ? save.variables : on
  const needsPaid = save.error?.code === 'paid_plan_required'
  const plansLink = canSeePlans ? (
    <Link to="/billing/modules" className="font-medium text-accent-strong underline-offset-2 hover:underline">
      See plans
    </Link>
  ) : null
  return (
    <div className="flex flex-col gap-2 rounded-lg border border-line bg-surface p-3">
      <div className="flex items-start gap-3">
        <Switch
          id={id}
          checked={shown}
          onCheckedChange={(v) => save.mutate(v)}
          disabled={!canChange || locked || save.isPending}
          aria-describedby={`${id}-help`}
          className="mt-0.5"
        />
        <div className="min-w-0">
          <label htmlFor={id} className="text-sm font-medium text-fg">
            Show “Powered by Owletly” on your checkout pages
          </label>
          <p id={`${id}-help`} className="mt-0.5 text-xs text-fg-subtle">
            {locked ? (
              <>Included on the free plan, trials and the alpha. A paid plan can hide it. {plansLink}</>
            ) : shown ? (
              'A small line at the foot of the page. Your shop is always the seller.'
            ) : (
              'Off: customers see only your shop’s name and colours.'
            )}
            {canChange || locked ? '' : ' Only the owner, admins and sales staff can change this.'}
          </p>
        </div>
      </div>
      {needsPaid ? (
        <p role="alert" className="rounded-md border border-degraded/30 bg-degraded/8 px-3 py-2 text-xs text-fg">
          Hiding “Powered by Owletly” needs a paid Owletly plan. {plansLink}
        </p>
      ) : save.error ? (
        <ProblemNotice compact error={save.error} title="Could not save the setting" />
      ) : null}
    </div>
  )
}
