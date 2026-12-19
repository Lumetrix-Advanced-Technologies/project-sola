import { Fragment, lazy, Suspense, useId, useState } from 'react'
import type { PolicyKind, PublicSite } from '@owletly/sdk/modules/checkout'
import { Checkbox, cn } from '@owletly/ui'
import type { Lang } from '../lib/lang'
import { SITE } from '../lib/siteCopy'
import { consentPolicies } from './consent'

const PolicySheet = lazy(() => import('../components/PolicySheet'))

/**
 * The UNCHECKED box before paying online (BUG-0600): "I have read and agree to the shop's terms and conditions, refund
 * and return policy and privacy policy", each policy opening over the page. The words around the policies are the
 * box's label (a tap there ticks it); its accessible name is the whole sentence. Renders nothing when the shop
 * published none of them.
 */
export function ConsentBox({
  site,
  token,
  lang,
  checked,
  onChange,
  error,
  className,
}: {
  site: Pick<PublicSite, 'policies' | 'consent_policies'> | undefined
  /** The link token the policies are read with. */
  token: string
  lang: Lang
  checked: boolean
  onChange: (v: boolean) => void
  /**
   * The shopper tried to pay without ticking it; `failed`: the agreement could not be saved; `changed`: the shop
   * published other versions since the page loaded (unticked again, the page shows the current ones).
   */
  error?: 'required' | 'failed' | 'changed' | null
  className?: string
}) {
  const s = SITE[lang]
  const id = useId()
  const [open, setOpen] = useState<PolicyKind | null>(null)
  const kinds = consentPolicies(site)
  if (!kinds.length) return null
  return (
    <div className={cn('flex items-start gap-3', className)}>
      <Checkbox
        id={id}
        name="accept_terms"
        checked={checked}
        onChange={(e) => onChange(e.currentTarget.checked)}
        aria-labelledby={`${id}-text`}
        aria-invalid={error ? true : undefined}
        aria-describedby={error ? `${id}-error` : undefined}
        className="mt-0.5"
      />
      <div className="min-w-0">
        <p id={`${id}-text`} className="text-sm leading-6 text-fg">
          <label htmlFor={id} className="cursor-pointer">
            {s.consentBefore}
          </label>
          {kinds.map((k, i) => (
            <Fragment key={k}>
              {i === 0 ? null : i === kinds.length - 1 ? s.listAnd : ', '}
              <button type="button" onClick={() => setOpen(k)} className="font-medium underline decoration-line-strong underline-offset-4 hover:decoration-fg">
                {s.policyInSentence[k]}
              </button>
            </Fragment>
          ))}
          <label htmlFor={id} className="cursor-pointer">
            {s.consentAfter}
          </label>
        </p>
        {error ? (
          <p id={`${id}-error`} role="alert" className="mt-1.5 text-sm font-medium text-down">
            {error === 'failed' ? s.consentFailed : error === 'changed' ? s.consentChanged : s.consentRequired}
          </p>
        ) : null}
      </div>
      {open ? (
        <Suspense fallback={null}>
          <PolicySheet token={token} kind={open} version={site?.policies.find((p) => p.kind === open)?.version} lang={lang} onClose={() => setOpen(null)} />
        </Suspense>
      ) : null}
    </div>
  )
}
