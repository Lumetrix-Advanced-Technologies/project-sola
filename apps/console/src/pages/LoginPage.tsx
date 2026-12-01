import { useState, type FormEvent } from 'react'
import { Navigate, useLocation, useNavigate } from 'react-router'
import { Eye, EyeOff, TriangleAlert } from 'lucide-react'
import { ProblemError, describeError, identity } from '@sola/sdk'
import { useAuthStore, useSession, useSolaMutation } from '@sola/sdk/react'
import { AuthLayout, Button, Field, IconButton, Input } from '@sola/ui'

/** Seeded dev account (services/core seed). Rendered only in `vite dev`, never in a build. */
const DEMO = { email: 'owner@dhakathreads.test', password: 'sola-dev-password' }

function safeFrom(state: unknown): string {
  const from = (state as { from?: unknown } | null)?.from
  // Only same-app paths: never bounce to another origin after sign-in.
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

  const login = useSolaMutation((c, input: { email: string; password: string }) => identity.login(c, input), {
    onSuccess: (res) => {
      auth.setToken(res.token)
      navigate(from, { replace: true })
    },
  })

  if (session && !login.isPending) return <Navigate to={from} replace />

  const onSubmit = (e: FormEvent) => {
    e.preventDefault()
    login.mutate({ email: email.trim(), password })
  }

  const err = login.error
  const message =
    err instanceof ProblemError && err.status === 401
      ? 'That email and password do not match. Check both and try again.'
      : err instanceof ProblemError && err.status === 0
        ? 'Could not reach sola. Check your connection, then try again.'
        : err instanceof ProblemError && err.status >= 500
          ? 'sola is not answering right now. Try again in a minute.'
          : err
            ? describeError(err)
            : null

  return (
    <AuthLayout
      product="platform"
      showFamily
      statement="Chats, orders, stock and books, run from one calm place."
      footer="Trouble signing in? Ask your workspace owner to resend your invite."
    >
      <h1 className="font-display text-2xl font-semibold text-fg">Sign in to sola</h1>
      <p className="mt-1.5 text-base text-fg-muted">Use the email your workspace invited.</p>

      <form onSubmit={onSubmit} className="mt-8 flex flex-col gap-4" noValidate>
        <Field label="Work email" required>
          <Input
            type="email"
            size="lg"
            autoComplete="username"
            inputMode="email"
            autoFocus
            value={email}
            onChange={(e) => setEmail(e.target.value)}
            placeholder="you@business.com"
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

        {message ? (
          <p role="alert" className="flex items-start gap-2 rounded-md border border-down/25 bg-down/8 px-3 py-2.5 text-sm text-fg">
            <TriangleAlert className="mt-0.5 size-4 shrink-0 text-down" aria-hidden="true" />
            {message}
          </p>
        ) : null}

        <Button type="submit" variant="primary" size="lg" fullWidth loading={login.isPending} disabled={!email || !password} className="mt-2">
          Sign in
        </Button>
      </form>

      {import.meta.env.DEV ? (
        <div className="mt-8 rounded-lg border border-dashed border-line-strong bg-surface-2/60 p-4 text-sm">
          <p className="font-medium text-fg">Local demo workspace</p>
          <p className="mt-1 text-fg-muted">
            Dhaka Threads, seeded by <code className="font-mono text-xs">sola seed</code>.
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
    </AuthLayout>
  )
}
