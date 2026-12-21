import { useState, type FormEvent } from 'react'
import { Navigate, useLocation, useNavigate } from 'react-router'
import { Eye, EyeOff, TriangleAlert } from 'lucide-react'
import { ProblemError, identity, needsSecondStep, type AuthResult } from '@owletly/sdk'
import { useAuthStore, useOwletlyClient, useSession } from '@owletly/sdk/react'
import { AuthLayout, Button, Field, IconButton, Input, NewPasswordForm, TwoStepCodeForm } from '@owletly/ui'
import { isOperatorToken, needsEnrolment, opsSignInMessage, withToken } from '../app/auth'
import { TwoStepEnrol } from './TwoStepEnrol'

/**
 * Seeded platform admin (services/core identity seed: PlatformAdminEmail, OWLETLY_SEED_PASSWORD's dev default).
 * Rendered only in `vite dev`.
 */
const DEMO = { email: 'ops@owletly.local', password: 'owletly-dev-password' }

const NOT_ADMIN = 'This account is not a platform admin. Sign in with an operator account, or use the merchant console.'

function safeFrom(state: unknown): string {
  const from = (state as { from?: unknown } | null)?.from
  return typeof from === 'string' && from.startsWith('/') && !from.startsWith('//') && !from.startsWith('/login') ? from : '/'
}

type Step =
  | { at: 'password' }
  | { at: 'two-step'; mfaToken: string }
  | { at: 'new-password'; token: string }
  | { at: 'enrol'; token: string; password: string }

function Alert({ children }: { children: string }) {
  return (
    <p role="alert" className="flex items-start gap-2 rounded-md border border-down/25 bg-down/8 px-3 py-2.5 text-sm text-fg">
      <TriangleAlert className="mt-0.5 size-4 shrink-0 text-down" aria-hidden="true" />
      {children}
    </p>
  )
}

/**
 * Operator sign-in (A-13, kb/runbooks/alpha.md §4): password → the code from the app (or a recovery code) → for a
 * one-time password, a new password → for an operator without two-step login yet, its set-up. Nothing is stored in
 * the ops origin before the last step, and never a merchant's token.
 */
export function LoginPage() {
  const session = useSession()
  const auth = useAuthStore()
  const c = useOwletlyClient()
  const navigate = useNavigate()
  const location = useLocation()
  const from = safeFrom(location.state)
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [reveal, setReveal] = useState(false)
  const [step, setStep] = useState<Step>({ at: 'password' })
  const [pending, setPending] = useState(false)
  const [error, setError] = useState<string | null>((location.state as { denied?: boolean } | null)?.denied ? NOT_ADMIN : null)

  const enter = (token: string) => {
    auth.setToken(token)
    navigate(from, { replace: true })
  }

  /** After a session exists: an operator? a one-time password? two-step login still to set up? */
  const proceed = async (res: { token: string; user?: Pick<AuthResult['user'], 'password_change_required'> | null }, pw: string) => {
    if (!isOperatorToken(res.token)) {
      setError(NOT_ADMIN)
      setStep({ at: 'password' })
      return
    }
    if (res.user?.password_change_required) {
      setStep({ at: 'new-password', token: res.token })
      return
    }
    if (await needsEnrolment(c, res.token)) {
      setStep({ at: 'enrol', token: res.token, password: pw })
      return
    }
    enter(res.token)
  }

  const run = async (work: () => Promise<void>) => {
    setPending(true)
    setError(null)
    try {
      await work()
    } catch (e) {
      if (e instanceof ProblemError && e.code === 'mfa_challenge_expired') {
        setStep({ at: 'password' })
        setPassword('')
      }
      setError(opsSignInMessage(e))
    } finally {
      setPending(false)
    }
  }

  if (session?.claims.pa && !pending && step.at === 'password') return <Navigate to={from} replace />

  const onSubmit = (e: FormEvent) => {
    e.preventDefault()
    void run(async () => {
      const res = await identity.login(c, { email: email.trim(), password })
      if (needsSecondStep(res)) setStep({ at: 'two-step', mfaToken: res.mfa_token ?? '' })
      else await proceed(res, password)
    })
  }

  if (step.at === 'enrol') {
    return (
      <TwoStepEnrol
        token={step.token}
        password={step.password}
        onEnabled={enter}
        onCancel={() => {
          setStep({ at: 'password' })
          setPassword('')
        }}
      />
    )
  }

  return (
    <AuthLayout
      product="ops"
      tone="ink"
      statement="The owl keeps watch over every shop. You keep watch over the owl."
      showFamily
      footer="Platform admins only. Every sign-in and change is audited."
    >
      {step.at === 'two-step' ? (
        <>
          <h1 className="font-display text-2xl font-semibold text-fg">Two-step login</h1>
          <p className="mt-1.5 text-base text-fg-muted">
            The code from your authenticator app for <span className="font-medium text-fg">{email.trim()}</span>.
          </p>
          <div className="mt-8">
            <TwoStepCodeForm
              pending={pending}
              error={error}
              onSubmit={(v) => void run(async () => proceed(await identity.loginMfa(c, { mfa_token: step.mfaToken, ...v }), password))}
              onCancel={() => {
                setStep({ at: 'password' })
                setPassword('')
                setError(null)
              }}
              cancelLabel="Use another account"
            />
          </div>
        </>
      ) : step.at === 'new-password' ? (
        <>
          <h1 className="font-display text-2xl font-semibold text-fg">Choose your own password</h1>
          <p className="mt-1.5 text-base text-fg-muted">You signed in with a one-time password. Choose one only you know; two-step login comes next.</p>
          <div className="mt-8">
            <NewPasswordForm
              submit={async (next) => {
                await identity.changePassword(c, { current_password: password, new_password: next }, withToken(step.token))
                setPassword(next)
                await proceed({ token: step.token }, next)
              }}
              describeError={(e) => {
                const f = e instanceof ProblemError ? e.errors.find((x) => x.field === 'new_password') : undefined
                return f ? { message: f.message, field: true } : { message: opsSignInMessage(e) ?? 'Could not save the password.' }
              }}
            />
          </div>
        </>
      ) : (
        <>
          <h1 className="font-display text-2xl font-semibold text-fg">Sign in to Owletly ops</h1>
          <p className="mt-1.5 text-base text-fg-muted">Operator accounts only. Two-step login is required.</p>

          <form onSubmit={onSubmit} className="mt-8 flex flex-col gap-4" noValidate>
            <Field label="Email" required>
              <Input type="email" size="lg" autoComplete="username" autoFocus value={email} onChange={(e) => setEmail(e.target.value)} />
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
            {error ? <Alert>{error}</Alert> : null}
            <Button type="submit" variant="accent" size="lg" fullWidth loading={pending} disabled={!email || !password} className="mt-2">
              Sign in
            </Button>
          </form>

          {import.meta.env.DEV ? (
            <div className="mt-8 rounded-lg border border-dashed border-line-strong bg-surface-2/60 p-4 text-sm">
              <p className="font-medium text-fg">Local platform admin</p>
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
                Fill in admin account
              </Button>
            </div>
          ) : null}
        </>
      )}
    </AuthLayout>
  )
}
