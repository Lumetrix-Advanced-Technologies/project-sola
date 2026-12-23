import { useState, type ReactNode } from 'react'
import { Link } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { FileCheck, ShieldAlert, ShieldCheck, X } from 'lucide-react'
import { identity, identityKeys, type Me } from '@owletly/sdk'
import { useOwletlyMutation, useOwletlyQuery, useSession } from '@owletly/sdk/react'
import { Button, IconButton, buttonClass } from '@owletly/ui'
import { TwoStepCard } from '../pages/settings/TwoStepCard'
import { privacyUrl, termsUrl } from '../pages/SignupPage'

/**
 * The identity policies the shell shows above every page (beta E3, E4): the terms banner after a version change and
 * the owner two-step policy — a strong prompt while it is optional (D-1682), a dated banner through the 7-day grace
 * once it is required, and a gate in place of the page once the grace is over and this session has no two-step login.
 * Everything reads GET /me (`terms`, `owner_two_step`): nothing here guesses.
 */
function useMeView() {
  const session = useSession()
  return useOwletlyQuery(identityKeys.me(), (c, { signal }) => identity.me(c, { signal }), { enabled: Boolean(session), staleTime: 5 * 60_000 })
}

function Banner({ tone, icon, children, actions }: { tone: 'info' | 'warn'; icon: ReactNode; children: ReactNode; actions?: ReactNode }) {
  return (
    <div
      role={tone === 'warn' ? 'alert' : 'status'}
      className={
        tone === 'warn'
          ? 'mb-4 flex flex-wrap items-start gap-3 rounded-xl border border-degraded/40 bg-degraded/10 px-4 py-3 text-sm text-fg'
          : 'mb-4 flex flex-wrap items-start gap-3 rounded-xl border border-accent/30 bg-accent-soft/60 px-4 py-3 text-sm text-fg'
      }
    >
      <span className={tone === 'warn' ? 'mt-0.5 shrink-0 text-degraded' : 'mt-0.5 shrink-0 text-accent-strong'} aria-hidden="true">
        {icon}
      </span>
      <div className="min-w-0 flex-1">{children}</div>
      {actions ? <div className="flex shrink-0 items-center gap-2">{actions}</div> : null}
    </div>
  )
}

/** When the grace ends, as a date in the person's locale. */
function graceDate(iso: string | undefined): string | null {
  if (!iso) return null
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? null : d.toLocaleDateString('en-GB', { day: 'numeric', month: 'long' })
}

/**
 * The first-login banner after the terms changed: the owner reads the new version and accepts it
 * (POST /v1/identity/terms/accept). Shown until GET /me says it is accepted; nothing is blocked meanwhile.
 */
export function TermsBanner() {
  const me = useMeView()
  const qc = useQueryClient()
  const accept = useOwletlyMutation((c, v: { version: string }) => identity.acceptTerms(c, v), {
    onSuccess: () => void qc.invalidateQueries({ queryKey: identityKeys.me() }),
  })
  const terms = me.data?.terms
  if (!terms?.acceptance_required) return null
  const first = !terms.accepted_version
  return (
    <Banner
      tone="info"
      icon={<FileCheck className="size-4" />}
      actions={
        <Button size="sm" variant="primary" loading={accept.isPending} onClick={() => accept.mutate({ version: terms.current_version })}>
          I accept
        </Button>
      }
    >
      <p className="font-medium">{first ? 'Please accept our terms to continue' : `Our terms were updated (version ${terms.current_version})`}</p>
      <p className="mt-0.5 text-fg-muted">
        Read the{' '}
        <a className="font-medium text-accent-strong underline-offset-2 hover:underline" href={termsUrl()} target="_blank" rel="noopener noreferrer">
          Terms of Service
        </a>{' '}
        and the{' '}
        <a className="font-medium text-accent-strong underline-offset-2 hover:underline" href={privacyUrl()} target="_blank" rel="noopener noreferrer">
          Privacy Policy
        </a>
        , then accept them for your workspace.
        {accept.error ? <span className="block text-down">Could not record it. Try again.</span> : null}
      </p>
    </Banner>
  )
}

const PROMPT_KEY = 'owletly.console.two-step-prompt'

function promptDismissed(): boolean {
  try {
    return window.sessionStorage.getItem(PROMPT_KEY) === '1'
  } catch {
    return false
  }
}

/**
 * The owner two-step policy as a banner: a strong prompt while it is optional and off (D-1682; dismissed for this tab),
 * the dated grace once it is required. The gate after the grace is OwnerTwoStepGate.
 */
export function OwnerTwoStepBanner() {
  const me = useMeView()
  const [dismissed, setDismissed] = useState(promptDismissed)
  const policy = me.data?.owner_two_step
  if (!policy) return null
  const on = me.data?.user?.two_step_enabled === true
  if (policy.required && !policy.enforced) {
    const until = graceDate(policy.grace_until)
    return (
      <Banner
        tone="warn"
        icon={<ShieldAlert className="size-4" />}
        actions={
          <Link to="/settings" className={buttonClass({ variant: 'primary', size: 'sm' })}>
            Set up two-step login
          </Link>
        }
      >
        <p className="font-medium">Two-step login is now required for the owners of this workspace</p>
        <p className="mt-0.5 text-fg-muted">
          {until ? `Set it up before ${until}: after that the console stays closed to you until it is on.` : 'Set it up now: after the grace the console stays closed to you until it is on.'}
        </p>
      </Banner>
    )
  }
  if (policy.policy === 'optional' && !on && !dismissed) {
    return (
      <Banner
        tone="info"
        icon={<ShieldCheck className="size-4" />}
        actions={
          <>
            <Link to="/settings" className={buttonClass({ variant: 'primary', size: 'sm' })}>
              Turn it on
            </Link>
            <IconButton
              size="sm"
              aria-label="Later"
              onClick={() => {
                setDismissed(true)
                try {
                  window.sessionStorage.setItem(PROMPT_KEY, '1')
                } catch {
                  // storage blocked: shown again next time
                }
              }}
            >
              <X />
            </IconButton>
          </>
        }
      >
        <p className="font-medium">Protect your workspace with two-step login</p>
        <p className="mt-0.5 text-fg-muted">You own this workspace: anyone with your password owns it too. A code from an app on your phone closes that door. It takes two minutes.</p>
      </Banner>
    )
  }
  return null
}

/**
 * Once the grace is over and this session has no two-step login, the console's pages are closed to the owner (their
 * roles are withheld by Owletly): the gate takes the page's place and holds the set-up card, after which the two-step
 * session the set-up answers opens everything again.
 */
export function OwnerTwoStepGate({ children }: { children: ReactNode }) {
  const me = useMeView()
  const policy: Me['owner_two_step'] = me.data?.owner_two_step
  if (!policy?.enforced) return children
  return (
    <div className="mx-auto flex max-w-2xl flex-col gap-6 py-6" data-testid="two-step-gate">
      <div>
        <h1 className="font-display text-2xl font-semibold text-fg">Set up two-step login to continue</h1>
        <p className="mt-1.5 text-base text-fg-muted">
          Two-step login is required for the owners of this workspace and the week to set it up has passed. Your pages are closed until it is on; set it up
          here and the console opens again at once.
        </p>
        <p lang="bn" className="mt-1 font-bengali text-base text-fg-muted">ওয়ার্কস্পেসের মালিকদের জন্য দুই-ধাপের লগইন বাধ্যতামূলক। এখানেই চালু করুন, কনসোল সঙ্গে সঙ্গে খুলে যাবে।</p>
      </div>
      <TwoStepCard />
    </div>
  )
}
