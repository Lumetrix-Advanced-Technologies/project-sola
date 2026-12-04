import { useState, type FormEvent } from 'react'
import { Navigate, useLocation, useNavigate } from 'react-router'
import { Eye, EyeOff, TriangleAlert } from 'lucide-react'
import { ProblemError, decodeJwt, describeError } from '@owletly/sdk'
import { useAuthStore, useSession, useOwletlyMutation } from '@owletly/sdk/react'
import { AuthLayout, Button, Field, IconButton, Input } from '@owletly/ui'
import { signIn } from '../app/auth'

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

export function LoginPage() {
  const session = useSession()
  const auth = useAuthStore()
  const navigate = useNavigate()
  const location = useLocation()
  const from = safeFrom(location.state)
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [reveal, setReveal] = useState(false)
  const [denied, setDenied] = useState(Boolean((location.state as { denied?: boolean } | null)?.denied))

  const login = useOwletlyMutation((c, input: { email: string; password: string }) => signIn(c, input), {
    onSuccess: (res) => {
      // Never store a merchant token in the ops origin: check the platform-admin claim first.
      if (!res.token || !decodeJwt(res.token)?.pa) {
        setDenied(true)
        return
      }
      auth.setToken(res.token)
      navigate(from, { replace: true })
    },
  })

  if (session?.claims.pa && !login.isPending) return <Navigate to={from} replace />

  const onSubmit = (e: FormEvent) => {
    e.preventDefault()
    setDenied(false)
    login.mutate({ email: email.trim(), password })
  }

  const err = login.error
  const message = denied
    ? NOT_ADMIN
    : err instanceof ProblemError && err.status === 401
      ? 'That email and password do not match.'
      : err instanceof ProblemError && err.status === 0
        ? 'Could not reach the owletly API on this network.'
        : err instanceof ProblemError && err.status >= 500
          ? 'The owletly API (owletly-core) is not answering (5xx). Check the API process and try again.'
          : err
            ? describeError(err)
            : null

  return (
    <AuthLayout
      product="ops"
      tone="ink"
      statement="The owl keeps watch over every shop. You keep watch over the owl."
      showFamily
      footer="Platform admins only. Every sign-in and change is audited."
    >
      <h1 className="font-display text-2xl font-semibold text-fg">Sign in to owletly ops</h1>
      <p className="mt-1.5 text-base text-fg-muted">Operator accounts only.</p>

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
        {message ? (
          <p role="alert" className="flex items-start gap-2 rounded-md border border-down/25 bg-down/8 px-3 py-2.5 text-sm text-fg">
            <TriangleAlert className="mt-0.5 size-4 shrink-0 text-down" aria-hidden="true" />
            {message}
          </p>
        ) : null}
        <Button type="submit" variant="accent" size="lg" fullWidth loading={login.isPending} disabled={!email || !password} className="mt-2">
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
    </AuthLayout>
  )
}
