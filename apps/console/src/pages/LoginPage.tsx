import { useState, type FormEvent, type ReactNode } from 'react'
import { Link, Navigate, useLocation, useNavigate } from 'react-router'
import { Eye, EyeOff, Info, LockKeyhole, TriangleAlert } from 'lucide-react'
import { ProblemError, describeError, identity, needsSecondStep, suspendedSignIn, type AuthResult, type SuspendedSignIn } from '@owletly/sdk'
import { useAuthStore, useOwletlyClient, useSession, useOwletlyMutation } from '@owletly/sdk/react'
import { AuthLayout, Button, Field, IconButton, Input, NewPasswordForm, OwlMark, TwoStepCodeForm } from '@owletly/ui'
import { ALPHA, SUPPORT_EMAIL, testerAgreementUrl } from '../app/alpha'
import { takeSignOutReason } from '../app/signout'
import { SuspendedWorkspacePanel } from '../shell/SuspendedWorkspace'
import { emailFrom } from './ForgotPage'

/**
 * Seeded dev account (services/core seed; the password is OWLETLY_SEED_PASSWORD in .env.example). Rendered only in
 * `vite dev`, never in a build.
 */
const DEMO = { email: 'owner@dhakathreads.test', password: 'owletly-dev-password' }

function safeFrom(state: unknown): string {
  const from = (state as { from?: unknown } | null)?.from
  // Only same-app paths: never bounce to another origin after sign-in.
  return typeof from === 'string' && from.startsWith('/') && !from.startsWith('//') && !from.startsWith('/login') ? from : '/'
}

/**
 * What a sign-in problem means for the person (A-14: the alpha admits only allow-listed testers; two-step login;
 * rate limits). Exported for the tests.
 */
export function signInMessage(err: unknown): ReactNode {
  if (!(err instanceof ProblemError)) return err ? describeError(err) : null
  if (err.code === 'access_not_allowlisted') return null // the invite-only panel says it
  if (err.code === 'email_unverified') return null // the verify page says it (beta E1)
  if (suspendedSignIn(err)) return null // the suspended-workspace panel says it
  if (err.status === 401 && err.code === 'invalid_code') return 'That code did not work. Use the newest code in the app, and check that your phone’s clock is right.'
  if (err.status === 401) return 'That email and password do not match. Check both and try again.'
  if (err.status === 429 && err.code === 'account_locked')
    return `Too many wrong passwords: sign-in to this account is paused${pausedFor(err)}. Reset your password from “Forgot your password?” to get back in sooner.`
  if (err.status === 429 && err.code === 'two_step_locked')
    return `Too many wrong codes: sign-in to this account is paused${pausedFor(err)}. If this was not you, change your password as soon as you are back in.`
  if (err.status === 429) return 'Too many attempts. Wait a minute, then try again.'
  if (err.status === 0) return 'Could not reach Owletly. Check your connection, then try again.'
  if (err.status >= 500) return 'Owletly is not answering right now. Try again in a minute.'
  return describeError(err)
}

const isNotAllowlisted = (err: unknown) => err instanceof ProblemError && err.code === 'access_not_allowlisted'

/** " for 15 minutes" from a lock's retry_after (beta E6: account_locked, two_step_locked); "" when the answer has none. */
function pausedFor(err: ProblemError): string {
  const secs = Number(err.problem.retry_after)
  if (!Number.isFinite(secs) || secs <= 0) return ''
  const mins = Math.ceil(secs / 60)
  if (mins < 60) return ` for ${mins} minute${mins === 1 ? '' : 's'}`
  const hours = Math.round(mins / 60)
  return ` for about ${hours} hour${hours === 1 ? '' : 's'}`
}

function Notice({ tone = 'info', icon, children }: { tone?: 'info' | 'down'; icon?: ReactNode; children: ReactNode }) {
  return (
    <div
      role={tone === 'down' ? 'alert' : 'note'}
      className={
        tone === 'down'
          ? 'flex items-start gap-2 rounded-md border border-down/25 bg-down/8 px-3 py-2.5 text-sm text-fg'
          : 'flex items-start gap-2.5 rounded-lg border border-accent/30 bg-accent-soft/60 px-3.5 py-3 text-sm text-fg'
      }
    >
      {icon ?? (tone === 'down' ? <TriangleAlert className="mt-0.5 size-4 shrink-0 text-down" aria-hidden="true" /> : <Info className="mt-0.5 size-4 shrink-0 text-accent-strong" aria-hidden="true" />)}
      <div className="min-w-0">{children}</div>
    </div>
  )
}

/** A-14: the person is not on the testers' list. */
function InviteOnly({ email }: { email: string }) {
  return (
    <div role="alert" className="flex flex-col gap-3 rounded-xl border border-line bg-surface p-4 shadow-xs">
      <div className="flex items-center gap-3">
        <OwlMark size="md" state="wink" />
        <p className="font-display text-md font-semibold text-fg">This alpha is invite-only</p>
      </div>
      <p className="text-sm text-fg-muted">
        <span className="font-medium text-fg">{email}</span> is not on the list of testers for the Owletly alpha. If the Owletly team invited you, check
        that you used the same address they wrote to.
      </p>
      <p className="text-sm text-fg-muted">
        Want to join? Write to{' '}
        <a className="font-medium text-accent-strong underline-offset-2 hover:underline" href={`mailto:${SUPPORT_EMAIL}?subject=${encodeURIComponent('Owletly alpha access')}`}>
          {SUPPORT_EMAIL}
        </a>
        .
      </p>
    </div>
  )
}

type Step = { at: 'password' } | { at: 'two-step'; mfaToken: string } | { at: 'new-password'; session: AuthResult }

/**
 * Sign-in (founders A-14, A-13; kb/runbooks/alpha.md §4-5): email and password; the second step for an account with
 * two-step login (a code from the app or a recovery code); a new password for an account that signed in with a
 * one-time password from the Owletly team. The session is stored only after the last step.
 */
export function LoginPage() {
  const session = useSession()
  const auth = useAuthStore()
  const navigate = useNavigate()
  const location = useLocation()
  const from = safeFrom(location.state)
  const [email, setEmail] = useState(() => emailFrom(location.state)) // handed over by the forgot, reset and verify pages
  const [password, setPassword] = useState('')
  const [reveal, setReveal] = useState(false)
  const [step, setStep] = useState<Step>({ at: 'password' })
  const [expired, setExpired] = useState(false)
  const [signedOut] = useState(takeSignOutReason)
  // a suspended workspace refused after the two-step step (shown back on the password step)
  const [suspendedLater, setSuspendedLater] = useState<SuspendedSignIn | null>(null)

  const finish = (res: AuthResult) => {
    if (res.user?.password_change_required) {
      setStep({ at: 'new-password', session: res })
      return
    }
    auth.setToken(res.token)
    navigate(from, { replace: true })
  }

  const login = useOwletlyMutation((c, input: { email: string; password: string }) => identity.login(c, input), {
    onSuccess: (res) => {
      setExpired(false)
      if (needsSecondStep(res)) setStep({ at: 'two-step', mfaToken: res.mfa_token ?? '' })
      else finish(res)
    },
    onError: (err) => {
      // beta E1: the password was right but the address is not confirmed yet; the verify page offers the link again
      if (err.code === 'email_unverified') navigate('/verify', { state: { email: email.trim(), reason: 'sign-in' } })
    },
  })

  const second = useOwletlyMutation((c, v: { code?: string; recovery_code?: string }) => identity.loginMfa(c, { mfa_token: step.at === 'two-step' ? step.mfaToken : '', ...v }), {
    onSuccess: finish,
    onError: (err) => {
      const suspended = suspendedSignIn(err)
      if (err.code === 'mfa_challenge_expired' || suspended) {
        setExpired(!suspended)
        setSuspendedLater(suspended)
        setStep({ at: 'password' })
        setPassword('')
      }
    },
  })

  if (session && !login.isPending && step.at === 'password') return <Navigate to={from} replace />

  const onSubmit = (e: FormEvent) => {
    e.preventDefault()
    setSuspendedLater(null)
    login.mutate({ email: email.trim(), password })
  }

  const message = signInMessage(login.error)
  const suspended = suspendedSignIn(login.error) ?? suspendedLater

  return (
    // The brand panel's owl follows the pointer and politely closes its eyes while the password field has focus.
    <AuthLayout
      product="platform"
      showFamily
      statement={
        <>
          Your AI shopkeeper that never sleeps.
          <span lang="bn" className="mt-3 block font-bengali text-lg font-normal leading-7 tracking-normal text-fg-muted">
            আপনার এআই দোকানদার, যে কখনো ঘুমায় না।
          </span>
        </>
      }
      footer={
        ALPHA ? (
          <>
            Testing Owletly? Read the{' '}
            <a className="underline underline-offset-2 hover:text-fg" href={testerAgreementUrl()}>
              tester agreement
            </a>
            . Trouble signing in? Write to {SUPPORT_EMAIL}.
          </>
        ) : (
          'Trouble signing in? Ask your workspace owner to resend your invite.'
        )
      }
    >
      {step.at === 'two-step' ? (
        <>
          <h1 className="font-display text-2xl font-semibold text-fg">Two-step login</h1>
          <p className="mt-1.5 text-base text-fg-muted">
            Enter the code from your authenticator app for <span className="font-medium text-fg">{email.trim()}</span>.
          </p>
          <div className="mt-8">
            <TwoStepCodeForm
              onSubmit={(v) => second.mutate(v)}
              pending={second.isPending}
              error={second.error && second.error.code !== 'mfa_challenge_expired' ? (signInMessage(second.error) as string) : null}
              onCancel={() => {
                setStep({ at: 'password' })
                setPassword('')
                second.reset()
              }}
              cancelLabel="Use another account"
            />
          </div>
        </>
      ) : step.at === 'new-password' ? (
        <NewPassword
          currentPassword={password}
          session={step.session}
          onDone={() => {
            auth.setToken(step.session.token)
            navigate(from, { replace: true })
          }}
        />
      ) : (
        <>
          <h1 className="font-display text-2xl font-semibold text-fg">Sign in to Owletly</h1>
          <p className="mt-1.5 text-base text-fg-muted">Welcome back. Your shop kept going while you were away.</p>

          <div className="mt-6 flex flex-col gap-3">
            {signedOut === 'access_not_allowlisted' ? (
              <Notice tone="down">Your access to the Owletly alpha has ended or is paused, so you were signed out. If this is unexpected, write to {SUPPORT_EMAIL}.</Notice>
            ) : null}
            {signedOut === 'tenant_suspended' && !suspended ? (
              // BUG-0438: signed out from a workspace suspended while signed in (the billing notice's "Sign in again to pay")
              <Notice>Your workspace is suspended, so you were signed out. Sign in again: if you own it, you will see how to pay and reactivate it.</Notice>
            ) : null}
            {signedOut === 'till_session_expired' ? (
              // BUG-1333: a till whose sign-in ran out; its queue is in the browser and leaves once signed in
              <Notice>Your sign-in on this till has expired. Sign in again to send the sales waiting on it: they are kept on the till.</Notice>
            ) : null}
            {expired ? <Notice tone="down">The sign-in took longer than 5 minutes. Enter your password again.</Notice> : null}
            {ALPHA && !isNotAllowlisted(login.error) ? (
              <Notice icon={<LockKeyhole className="mt-0.5 size-4 shrink-0 text-accent-strong" aria-hidden="true" />}>
                <span className="font-medium">Owletly is in a private alpha.</span> Only invited testers can sign in; your login comes from the Owletly team.
              </Notice>
            ) : null}
          </div>

          <form onSubmit={onSubmit} className="mt-6 flex flex-col gap-4" noValidate>
            <Field label="Work email" required>
              <Input
                type="email"
                size="lg"
                autoComplete="username"
                inputMode="email"
                autoFocus
                value={email}
                onChange={(e) => setEmail(e.target.value)}
                placeholder="you@example.com"
              />
            </Field>
            <Field label="Password" required>
              <Input
                type={reveal ? 'text' : 'password'}
                size="lg"
                autoComplete="current-password"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                trailing={
                  <IconButton size="sm" aria-label={reveal ? 'Hide password' : 'Show password'} onClick={() => setReveal((r) => !r)}>
                    {reveal ? <EyeOff /> : <Eye />}
                  </IconButton>
                }
              />
            </Field>
            <p className="-mt-1 text-right text-sm">
              <Link to="/forgot" state={{ email: email.trim() }} className="font-medium text-accent-strong underline-offset-2 hover:underline">
                Forgot your password?
              </Link>
            </p>

            {isNotAllowlisted(login.error) ? <InviteOnly email={email.trim()} /> : null}
            {suspended ? <SuspendedWorkspacePanel s={suspended} /> : null}
            {message ? <Notice tone="down">{message}</Notice> : null}

            <Button type="submit" variant="primary" size="lg" fullWidth loading={login.isPending} disabled={!email || !password} className="mt-2">
              Sign in
            </Button>
          </form>
          {/* beta E3: the sign-up page says itself whether Owletly is open or taking a waiting list */}
          <p className="mt-6 text-sm text-fg-muted">
            New to Owletly?{' '}
            <Link to="/signup" className="font-medium text-accent-strong underline-offset-2 hover:underline">
              Create your workspace
            </Link>
          </p>

          {import.meta.env.DEV ? (
            <div className="mt-8 rounded-lg border border-dashed border-line-strong bg-surface-2/60 p-4 text-sm">
              <p className="font-medium text-fg">Local demo workspace</p>
              <p className="mt-1 text-fg-muted">
                Dhaka Threads, seeded by <code className="font-mono text-xs">make seed</code>.
              </p>
              <dl className="mt-3 grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 text-xs">
                <dt className="text-fg-subtle">Email</dt>
                <dd className="font-mono text-fg">{DEMO.email}</dd>
                <dt className="text-fg-subtle">Password</dt>
                <dd className="font-mono text-fg">{DEMO.password}</dd>
              </dl>
              <Button
                size="sm"
                className="mt-3"
                onClick={() => {
                  setEmail(DEMO.email)
                  setPassword(DEMO.password)
                }}
              >
                Fill in demo account
              </Button>
            </div>
          ) : null}
        </>
      )}
    </AuthLayout>
  )
}

/**
 * The first sign-in with a one-time password from the Owletly team (A-27): choose an own password before the console
 * opens (POST /v1/identity/auth/change-password with the new session's token, which is stored only afterwards).
 */
function NewPassword({ currentPassword, session, onDone }: { currentPassword: string; session: AuthResult; onDone: () => void }) {
  const c = useOwletlyClient()
  return (
    <>
      <h1 className="font-display text-2xl font-semibold text-fg">Choose your own password</h1>
      <p className="mt-1.5 text-base text-fg-muted">
        You signed in with a one-time password from the Owletly team. Choose one that only you know before you continue.
      </p>
      <div className="mt-8">
        <NewPasswordForm
          submit={async (next) => {
            // with the new session's token, which nothing else in the console holds yet (and a 401 here signs nobody out)
            await identity.changePassword(c, { current_password: currentPassword, new_password: next }, { auth: false, headers: { Authorization: `Bearer ${session.token}` } })
            onDone()
          }}
          describeError={passwordProblem}
        />
      </div>
    </>
  )
}

/** A refused new password: the server's own words under the field when it is about the password. */
export function passwordProblem(err: unknown): { message: string; field?: boolean } {
  const f = err instanceof ProblemError ? err.errors.find((e) => e.field === 'new_password') : undefined
  if (f) return { message: f.message, field: true }
  return { message: String(signInMessage(err) ?? 'Could not save the password.') }
}
