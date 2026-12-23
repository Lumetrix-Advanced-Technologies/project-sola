import { useState, type FormEvent, type ReactNode } from 'react'
import { Link, useLocation } from 'react-router'
import { MailCheck, TriangleAlert } from 'lucide-react'
import { ProblemError, describeError, identity } from '@owletly/sdk'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { AuthLayout, Button, Field, Input, buttonClass } from '@owletly/ui'
import { SUPPORT_EMAIL } from '../app/alpha'

/** The email another auth page handed over (the sign-in form's address), if any. */
export function emailFrom(state: unknown): string {
  const email = (state as { email?: unknown } | null)?.email
  return typeof email === 'string' && email.length <= 254 ? email : ''
}

/**
 * What a refused recovery request means for the person (/forgot and the verification resend; beta E1, E2). The
 * routes answer 202 for every address, so a refusal is never about the account: the limits (3 an hour per address and
 * per connection), a malformed address, or Owletly being unreachable. Exported for the tests.
 */
export function recoveryMessage(err: unknown): string | null {
  if (!err) return null
  if (!(err instanceof ProblemError)) return describeError(err)
  if (err.status === 429) return 'Too many requests for this address. Wait an hour, then try again.'
  if (err.status === 400) return 'Enter a valid email address.'
  if (err.status === 0) return 'Could not reach Owletly. Check your connection, then try again.'
  if (err.status >= 500) return 'Owletly is not answering right now. Try again in a minute.'
  return describeError(err)
}

/** The pages' error line. */
export function RecoveryAlert({ children }: { children: ReactNode }) {
  return (
    <p role="alert" className="flex items-start gap-2 rounded-md border border-down/25 bg-down/8 px-3 py-2.5 text-sm text-fg">
      <TriangleAlert className="mt-0.5 size-4 shrink-0 text-down" aria-hidden="true" />
      <span>{children}</span>
    </p>
  )
}

/** The frame of the sign-in family pages: the owl, a bilingual statement, help in the small print. */
export function RecoveryLayout({ children }: { children: ReactNode }) {
  return (
    <AuthLayout
      product="platform"
      statement={
        <>
          Locked out? Your shop kept going.
          <span lang="bn" className="mt-3 block font-bengali text-lg font-normal leading-7 tracking-normal text-fg-muted">
            ঢুকতে পারছেন না? আপনার দোকান চলছে।
          </span>
        </>
      }
      footer={<>Still stuck? Write to {SUPPORT_EMAIL}.</>}
    >
      {children}
    </AuthLayout>
  )
}

/**
 * Forgot password (beta E2): the address, then one answer whatever the address — a link to choose a new password is on
 * its way if the account exists (POST /public/v1/identity/auth/forgot, 30 minutes, once).
 */
export function ForgotPage() {
  const location = useLocation()
  const [email, setEmail] = useState(() => emailFrom(location.state))
  const [sentTo, setSentTo] = useState<string | null>(null)
  const forgot = useOwletlyMutation((c, input: { email: string }) => identity.forgotPassword(c, input), {
    onSuccess: (_r, v) => setSentTo(v.email),
  })
  const onSubmit = (e: FormEvent) => {
    e.preventDefault()
    forgot.mutate({ email: email.trim() })
  }
  const message = recoveryMessage(forgot.error)

  return (
    <RecoveryLayout>
      {sentTo ? (
        <>
          <div className="flex items-center gap-3">
            <MailCheck className="size-6 text-accent-strong" aria-hidden="true" />
            <h1 className="font-display text-2xl font-semibold text-fg">Check your inbox</h1>
          </div>
          <p className="mt-3 text-base text-fg-muted">
            If <span className="font-medium text-fg">{sentTo}</span> has an Owletly account, a link to choose a new password is on its way. It works for 30
            minutes, once.
          </p>
          <p lang="bn" className="mt-2 font-bengali text-base text-fg-muted">
            এই ঠিকানায় Owletly অ্যাকাউন্ট থাকলে নতুন পাসওয়ার্ড বেছে নেওয়ার লিঙ্ক পাঠানো হয়েছে। লিঙ্কটি ৩০ মিনিট, একবার কাজ করবে।
          </p>
          <p className="mt-4 text-sm text-fg-muted">Nothing after a few minutes? Check the spam folder, or ask again later.</p>
          <Link to="/login" state={{ email: sentTo }} className={`${buttonClass({ variant: 'primary', size: 'lg', fullWidth: true })} mt-8`}>
            Back to sign in
          </Link>
        </>
      ) : (
        <>
          <h1 className="font-display text-2xl font-semibold text-fg">Forgot your password?</h1>
          <p className="mt-1.5 text-base text-fg-muted">Enter your work email and we will send you a link to choose a new one.</p>
          <p lang="bn" className="mt-1 font-bengali text-base text-fg-muted">আপনার ইমেইল দিন, নতুন পাসওয়ার্ড বেছে নেওয়ার লিঙ্ক পাঠিয়ে দেব।</p>
          <form onSubmit={onSubmit} className="mt-8 flex flex-col gap-4" noValidate>
            <Field label="Work email" required>
              <Input type="email" size="lg" autoComplete="username" inputMode="email" autoFocus value={email} onChange={(e) => setEmail(e.target.value)} placeholder="you@example.com" />
            </Field>
            {message ? <RecoveryAlert>{message}</RecoveryAlert> : null}
            <Button type="submit" variant="primary" size="lg" fullWidth loading={forgot.isPending} disabled={!email.trim()} className="mt-2">
              Send me a link
            </Button>
          </form>
          <p className="mt-6 text-sm text-fg-muted">
            Remembered it?{' '}
            <Link to="/login" state={{ email: email.trim() }} className="font-medium text-accent-strong underline-offset-2 hover:underline">
              Back to sign in
            </Link>
          </p>
        </>
      )}
    </RecoveryLayout>
  )
}
