import { useId } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { checkout, checkoutKeys, type CheckoutMeta } from '@owletly/sdk/modules/checkout'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { Switch } from '@owletly/ui'
import { ProblemNotice } from '../../closer/components/ProblemNotice'

/**
 * The "Powered by owletly" line on the shop's checkout pages (D-587): a merchant setting, on by default, that the
 * merchant turns off here (PUT /v1/checkout/settings, checkout.settings.manage). With it off, shoppers see only the
 * shop's own brand. The switch follows the request (shown in its new position while saving, back on failure).
 */
export function PoweredBySetting({ on, canChange }: { on: boolean; canChange: boolean }) {
  const qc = useQueryClient()
  const id = useId()
  const save = useOwletlyMutation((c, next: boolean) => checkout.updateSettings(c, { show_powered_by: next }), {
    onSuccess: (res) => {
      qc.setQueryData<CheckoutMeta>(checkoutKeys.meta(), (m) => (m ? { ...m, settings: res.settings } : m))
    },
  })
  const checked = save.isPending && typeof save.variables === 'boolean' ? save.variables : on
  return (
    <div className="flex flex-col gap-2 rounded-lg border border-line bg-surface p-3">
      <div className="flex items-start gap-3">
        <Switch
          id={id}
          checked={checked}
          onCheckedChange={(v) => save.mutate(v)}
          disabled={!canChange || save.isPending}
          aria-describedby={`${id}-help`}
          className="mt-0.5"
        />
        <div className="min-w-0">
          <label htmlFor={id} className="text-sm font-medium text-fg">
            Show “Powered by owletly” on your checkout pages
          </label>
          <p id={`${id}-help`} className="mt-0.5 text-xs text-fg-subtle">
            {checked
              ? 'A small line at the foot of the page. Your shop is always the seller.'
              : 'Off: customers see only your shop’s name and colours.'}
            {canChange ? '' : ' Only the owner, admins and sales staff can change this.'}
          </p>
        </div>
      </div>
      {save.error ? <ProblemNotice compact error={save.error} title="Could not save the setting" /> : null}
    </div>
  )
}
