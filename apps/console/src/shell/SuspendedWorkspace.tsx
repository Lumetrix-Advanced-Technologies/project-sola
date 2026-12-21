import { useState } from 'react'
import { useNavigate } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { Lock, LogIn, TriangleAlert, X } from 'lucide-react'
import { describeError, identity, identityKeys, suspendedSignIn, type SuspendedSignIn, type TenantMembership } from '@owletly/sdk'
import { useAuthStore, useOwletlyClient, useOwletlyMutation, useOwletlyQuery, useSession } from '@owletly/sdk/react'
import { Button, Dialog, IconButton, Money, buttonClass, useToast } from '@owletly/ui'
import { SUPPORT_EMAIL } from '../app/alpha'
import { setSignOutReason } from '../app/signout'

const PAY_LABEL: Record<string, string> = { pay_link: 'Pay the invoice', confirm_card: 'Confirm the card payment', card_portal: 'Update your card' }

/**
 * BUG-0438: what a suspended workspace's owner can do about it. When it is an unpaid Owletly invoice, the refusal links
 * what the suspension notice links; without a link (the Owletly team suspended it, or billing could not say how to pay)
 * it points to support. `then` ends the sentence after paying ("then sign in again.").
 */
export function SuspendedPayment({ s, then }: { s: SuspendedSignIn; then: string }) {
  if (!s.pay_url) {
    return (
      <p className="text-sm text-fg-muted">
        Write to{' '}
        <a className="font-medium text-accent-strong underline-offset-2 hover:underline" href={`mailto:${SUPPORT_EMAIL}?subject=${encodeURIComponent('Suspended workspace')}`}>
          {SUPPORT_EMAIL}
        </a>{' '}
        to find out why and how to reactivate it.
      </p>
    )
  }
  return (
    <>
      <p className="text-sm text-fg-muted">
        {s.invoice_number ? (
          <>
            Owletly invoice <span className="font-medium text-fg">{s.invoice_number}</span>
            {s.amount ? (
              <>
                {' '}
                (<Money minor={s.amount.minor} currency={s.amount.currency} fraction="auto" />)
              </>
            ) : null}
          </>
        ) : (
          'Your Owletly invoice'
        )}{' '}
        is unpaid. Paying it reactivates the workspace at once; {then}
      </p>
      <a className={buttonClass({ variant: 'primary', fullWidth: true })} href={s.pay_url} rel="noopener noreferrer">
        {PAY_LABEL[s.pay_via ?? ''] ?? 'Pay the invoice'}
      </a>
    </>
  )
}

/** The sign-in's panel for a refused owner of a suspended workspace (no session: every page of it would be refused). */
export function SuspendedWorkspacePanel({ s }: { s: SuspendedSignIn }) {
  return (
    <div role="alert" className="flex flex-col gap-3 rounded-xl border border-down/25 bg-down/8 p-4">
      <div className="flex items-center gap-2">
        <TriangleAlert className="size-4 shrink-0 text-down" aria-hidden="true" />
        <p className="font-display text-md font-semibold text-fg">This workspace is suspended</p>
      </div>
      <SuspendedPayment s={s} then="then sign in again." />
    </div>
  )
}

/**
 * BUG-0438: a session that was open when billing suspended its workspace reaches nothing any more (every /v1 route of
 * it answers 403 tenant_suspended: billing, /me and switch-tenant too), and nothing it cached may know the pay link (a
 * reload, a new tab). Only a new sign-in tells the owner where to pay, and lands anyone else in another active
 * workspace. Ends this session and opens the sign-in, which says why.
 */
export function useSignInAgain() {
  const client = useOwletlyClient()
  const auth = useAuthStore()
  const qc = useQueryClient()
  const navigate = useNavigate()
  return () => {
    // best effort, as the menu's Sign out: tokens are stateless and the local session is cleared regardless
    void identity.logout(client).catch(() => undefined)
    setSignOutReason('tenant_suspended')
    auth.clear()
    qc.clear()
    navigate('/login', { replace: true })
  }
}

/**
 * Switches the session to another workspace: the token is exchanged for one scoped to it (the tenant always comes from
 * the credential, contract §10) and every cached query dropped. A suspended workspace is refused (BUG-0438); for its
 * owner the refusal carries where to pay, which `dialog` (render it once) then shows instead of an error toast. When it
 * is this session's own workspace that was suspended (a workspace list cached from before), the platform guard refuses
 * every switch: the dialog then offers a new sign-in.
 */
export function useSwitchWorkspace() {
  const auth = useAuthStore()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const toast = useToast()
  const [refused, setRefused] = useState<{ name: string; s: SuspendedSignIn } | null>(null)
  const [stuck, setStuck] = useState(false)
  const signInAgain = useSignInAgain()
  const m = useOwletlyMutation((c, t: TenantMembership) => identity.switchTenant(c, t.id), {
    onSuccess: (res, t) => {
      auth.setToken(res.token)
      qc.clear()
      navigate('/')
      toast.toast({ tone: 'ok', title: `Switched to ${t.name}` })
    },
    onError: (err, t) => {
      const s = suspendedSignIn(err)
      // identity's refusal names the chosen workspace; the platform guard's names none: this session's own workspace
      // is the suspended one, not the chosen workspace
      if (s && !s.workspace) setStuck(true)
      else if (s) setRefused({ name: t.name, s })
      else toast.toast({ tone: 'down', title: 'Could not switch workspace', description: describeError(err) })
    },
  })
  const dialog = (
    <>
      <Dialog open={refused !== null} onClose={() => setRefused(null)} title={`${refused?.name ?? 'This workspace'} is suspended`} size="sm">
        {refused ? (
          <div className="flex flex-col gap-3 pb-2">
            <SuspendedPayment s={refused.s} then="then choose it again under Workspaces." />
          </div>
        ) : null}
      </Dialog>
      <Dialog open={stuck} onClose={() => setStuck(false)} title="This workspace is suspended" size="sm">
        <div className="flex flex-col gap-3 pb-2">
          <p className="text-sm text-fg-muted">
            It was suspended while you were signed in, so this session cannot open another workspace. Sign in again to reach your other workspaces; if
            you own this one, you will also see how to pay and reactivate it.
          </p>
          <Button variant="primary" fullWidth icon={<LogIn aria-hidden="true" />} onClick={signInAgain}>
            Sign in again
          </Button>
        </div>
      </Dialog>
    </>
  )
  return { switchTo: m.mutate, switching: m.isPending, dialog }
}

const DISMISSED = 'owletly.console.suspended-workspaces.dismissed'

function readDismissed(): string[] {
  try {
    const v: unknown = JSON.parse(window.sessionStorage.getItem(DISMISSED) ?? '[]')
    return Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : []
  } catch {
    return []
  }
}

function writeDismissed(ids: string[]) {
  try {
    window.sessionStorage.setItem(DISMISSED, JSON.stringify(ids))
  } catch {
    /* storage blocked: the notice just comes back on the next page */
  }
}

/**
 * BUG-0438: an owner who also has an active workspace signs in to that one, and no session reaches their suspended
 * workspaces, so the shell names them (GET /me `suspended_workspaces`) with a way to see how to reactivate each: the
 * switch to it is refused with where to pay. Dismissible for the browser session.
 */
export function SuspendedWorkspacesBanner() {
  const session = useSession()
  const me = useOwletlyQuery(identityKeys.me(), (c, { signal }) => identity.me(c, { signal }), { enabled: Boolean(session) })
  const { switchTo, switching, dialog } = useSwitchWorkspace()
  const [dismissed, setDismissed] = useState(readDismissed)
  const shown = (me.data?.suspended_workspaces ?? []).filter((t) => !dismissed.includes(t.id))
  if (shown.length === 0) return dialog

  const dismiss = () => {
    const ids = [...dismissed, ...shown.map((t) => t.id)]
    writeDismissed(ids)
    setDismissed(ids)
  }
  return (
    <>
      <div role="status" className="flex flex-wrap items-center gap-x-4 gap-y-2 border-b border-down/25 bg-down/8 px-4 py-2.5 text-sm sm:px-6 lg:px-8">
        <Lock className="size-4 shrink-0 text-down" aria-hidden="true" />
        <p className="min-w-0 flex-1 basis-56 text-fg">
          {shown.length === 1 ? (
            <>
              Your workspace <span className="font-medium">{shown[0]!.name}</span> is suspended.
            </>
          ) : (
            <>Your workspaces {shown.map((t) => t.name).join(', ')} are suspended.</>
          )}
        </p>
        <div className="flex shrink-0 flex-wrap items-center gap-2">
          {shown.map((t) => (
            <Button key={t.id} size="sm" variant="secondary" disabled={switching} onClick={() => switchTo(t)}>
              {shown.length === 1 ? 'How to reactivate it' : `Reactivate ${t.name}`}
            </Button>
          ))}
          <IconButton aria-label="Dismiss" size="sm" onClick={dismiss}>
            <X />
          </IconButton>
        </div>
      </div>
      {dialog}
    </>
  )
}
