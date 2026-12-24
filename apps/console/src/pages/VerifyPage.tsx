import { useEffect, useRef, useState, type FormEvent } from 'react'
import { Link, useLocation, useSearchParams } from 'react-router'
import { CircleCheck, MailCheck } from 'lucide-react'
import { identity } from '@owletly/sdk'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { Button, Field, Input, OwlLoader, buttonClass } from '@owletly/ui'
import { RecoveryAlert, RecoveryLayout, emailFrom, recoveryMessage } from './ForgotPage'

/**
 * "Check your inbox" and the resend form (beta E1): after a sign-up, or when an unconfirmed owner tried to sign in. The
 * resend answers 202 for every address (3 an hour per address and per connection).
 */
function Inbox({ email: initial, reason }: { email: string; reason: 'sign-up' | 'sign-in' | 'expired' }) {
  const [email, setEmail] = useState(initial)
  const [sentTo, setSentTo] = useState<string | null>(null)
  const resend = useOwletlyMutation((c, input: { email: string }) => identity.resendVerification(c, input), {
    onSuccess: (_r, v) => setSentTo(v.email),
  })
  const onSubmit = (e: FormEvent) => {
    e.preventDefault()
    resend.mutate({ email: email.trim() })
  }
  const message = recoveryMessage(resend.error)
  const title = reason === 'expired' ? 'This link is not valid any more' : reason === 'sign-in' ? 'Confirm your email first' : 'Check your inbox'
  return (
    <>
      <div className="flex items-center gap-3">
        <MailCheck className="size-6 text-accent-strong" aria-hidden="true" />
        <h1 className="font-display text-2xl font-semibold text-fg">{title}</h1>
      </div>
      {reason === 'expired' ? (
        <p className="mt-3 text-base text-fg-muted">It was used, it expired after 24 hours, or a newer one replaced it. Enter your email and we will send a fresh one.</p>
      ) : (
        <p className="mt-3 text-base text-fg-muted">
          We sent a link to {initial ? <span className="font-medium text-fg">{initial}</span> : 'your email address'}
          {reason === 'sign-in' ? ' when you signed up' : ''}. Open it to confirm the address; it works for 24 hours. Until then the console stays closed.
        </p>
      )}
      <p lang="bn" className="mt-1 font-bengali text-base text-fg-muted">আপনার ইমেইলে পাঠানো লিঙ্কটি খুলে ঠিকানা নিশ্চিত করুন। লিঙ্কটি ২৪ ঘণ্টা কাজ করবে।</p>
      {reason === 'sign-up' ? (
        // an address that has an account already gets the same screen (the server never says): the email tells
        <p className="mt-3 text-sm text-fg-muted">Already have an Owletly account with this address? The email says so, and you can simply sign in.</p>
      ) : null}
      {sentTo ? (
        <p role="status" className="mt-6 rounded-lg border border-accent/30 bg-accent-soft/60 px-3.5 py-3 text-sm text-fg">
          If <span className="font-medium">{sentTo}</span> has an unconfirmed account, a new link is on its way. Check the spam folder too.
        </p>
      ) : (
        <form onSubmit={onSubmit} className="mt-6 flex flex-col gap-4" noValidate>
          {initial && reason !== 'expired' ? null : (
            <Field label="Work email" required>
              <Input type="email" size="lg" autoComplete="username" inputMode="email" autoFocus value={email} onChange={(e) => setEmail(e.target.value)} placeholder="you@example.com" />
            </Field>
          )}
          {message ? <RecoveryAlert>{message}</RecoveryAlert> : null}
          <Button type="submit" variant={initial && reason !== 'expired' ? 'secondary' : 'primary'} size="lg" fullWidth loading={resend.isPending} disabled={!email.trim()}>
            {initial && reason !== 'expired' ? 'Send the link again' : 'Send me a new link'}
          </Button>
        </form>
      )}
      <p className="mt-6 text-sm text-fg-muted">
        Already confirmed?{' '}
        <Link to="/login" state={{ email: email.trim() }} className="font-medium text-accent-strong underline-offset-2 hover:underline">
          Sign in
        </Link>
      </p>
    </>
  )
}

/**
 * Email verification (beta E1). With `?token=` (the emailed link) the address is confirmed at once
 * (POST /public/v1/identity/auth/verify-email) and the person is sent to sign in; a spent or expired link offers a new
 * one. Without a token it is the "check your inbox" screen a sign-up or a refused sign-in (403 `email_unverified`) lands on.
 */
export function VerifyPage() {
  const [params] = useSearchParams()
  const location = useLocation()
  const token = params.get('token') ?? ''
  const state = location.state as { email?: unknown; reason?: unknown } | null
  const email = emailFrom(state)
  const reason = state?.reason === 'sign-in' ? 'sign-in' : 'sign-up'
  const verify = useOwletlyMutation((c, input: { token: string }) => identity.verifyEmail(c, input))
  const started = useRef(false)
  useEffect(() => {
    if (token && !started.current) {
      started.current = true
      verify.mutate({ token })
    }
  }, [token, verify])

  if (!token) {
    return (
      <RecoveryLayout>
        <Inbox email={email} reason={reason} />
      </RecoveryLayout>
    )
  }
  if (verify.isSuccess) {
    return (
      <RecoveryLayout>
        <div className="flex items-center gap-3">
          <CircleCheck className="size-6 text-accent-strong" aria-hidden="true" />
          <h1 className="font-display text-2xl font-semibold text-fg">Email confirmed</h1>
        </div>
        <p className="mt-3 text-base text-fg-muted">
          <span className="font-medium text-fg">{verify.data.email}</span> is yours. Sign in to open your workspace.
        </p>
        <p lang="bn" className="mt-1 font-bengali text-base text-fg-muted">ইমেইল নিশ্চিত হয়েছে। ওয়ার্কস্পেস খুলতে সাইন ইন করুন।</p>
        <Link to="/login" state={{ email: verify.data.email }} className={`${buttonClass({ variant: 'primary', size: 'lg', fullWidth: true })} mt-8`}>
          Sign in
        </Link>
      </RecoveryLayout>
    )
  }
  if (verify.isError) {
    const invalid = verify.error.status === 401 && verify.error.code === 'invalid_token'
    return (
      <RecoveryLayout>
        {invalid ? (
          <Inbox email={email} reason="expired" />
        ) : (
          <>
            <h1 className="font-display text-2xl font-semibold text-fg">Could not confirm your email</h1>
            <RecoveryAlert>{recoveryMessage(verify.error)}</RecoveryAlert>
            <Button variant="primary" size="lg" fullWidth className="mt-6" onClick={() => verify.mutate({ token })}>
              Try again
            </Button>
          </>
        )}
      </RecoveryLayout>
    )
  }
  return (
    <RecoveryLayout>
      <OwlLoader variant="page" label="Confirming your email…" />
    </RecoveryLayout>
  )
}
