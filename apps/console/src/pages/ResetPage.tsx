import { useState, type ReactNode } from 'react'
import { Link, useSearchParams } from 'react-router'
import { CircleCheck } from 'lucide-react'
import { ProblemError, identity } from '@owletly/sdk'
import { useOwletlyClient } from '@owletly/sdk/react'
import { NewPasswordForm, buttonClass } from '@owletly/ui'
import { RecoveryLayout, recoveryMessage } from './ForgotPage'

const isInvalidLink = (err: unknown) => err instanceof ProblemError && err.status === 401 && err.code === 'invalid_token'

/** A refused new password: the server's words under the field when they are about the password. Exported for the tests. */
export function resetProblem(err: unknown): { message: string; field?: boolean } {
  const f = err instanceof ProblemError ? err.errors.find((e) => e.field === 'password') : undefined
  if (f) return { message: f.message, field: true }
  if (isInvalidLink(err)) return { message: 'This link is not valid any more: it was used, it expired after 30 minutes, or a newer one replaced it.' }
  return { message: recoveryMessage(err) ?? 'Could not save the password.' }
}

/** The link's address is incomplete, or the link stopped working: ask for a new one. */
function NewLink({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <>
      <h1 className="font-display text-2xl font-semibold text-fg">{title}</h1>
      {children}
      <Link to="/forgot" className={`${buttonClass({ variant: 'primary', size: 'lg', fullWidth: true })} mt-8`}>
        Ask for a new link
      </Link>
    </>
  )
}

/**
 * Choose a new password from the emailed link (beta E2): `/reset?token=…` → POST /public/v1/identity/auth/reset. The
 * token works once, for 30 minutes; the reset ends every other sign-in of the account, so the person signs in again.
 */
export function ResetPage() {
  const [params] = useSearchParams()
  const token = params.get('token') ?? ''
  const c = useOwletlyClient()
  const [done, setDone] = useState(false)
  const [expired, setExpired] = useState(false)

  if (!token) {
    return (
      <RecoveryLayout>
        <NewLink title="This link is incomplete">
          <p className="mt-1.5 text-base text-fg-muted">The address is missing its code. Open the link from the email again, or ask for a new one.</p>
        </NewLink>
      </RecoveryLayout>
    )
  }
  if (expired) {
    return (
      <RecoveryLayout>
        <NewLink title="This link is not valid any more">
          <p className="mt-1.5 text-base text-fg-muted">It was used, it expired after 30 minutes, or a newer one replaced it. Your password stays as it was.</p>
          <p lang="bn" className="mt-1 font-bengali text-base text-fg-muted">লিঙ্কটি আর কাজ করছে না। নতুন একটি লিঙ্ক চেয়ে নিন।</p>
        </NewLink>
      </RecoveryLayout>
    )
  }
  if (done) {
    return (
      <RecoveryLayout>
        <div className="flex items-center gap-3">
          <CircleCheck className="size-6 text-accent-strong" aria-hidden="true" />
          <h1 className="font-display text-2xl font-semibold text-fg">Your password was changed</h1>
        </div>
        <p className="mt-3 text-base text-fg-muted">Every other sign-in to your account was ended. Sign in with the new password.</p>
        <p lang="bn" className="mt-1 font-bengali text-base text-fg-muted">পাসওয়ার্ড বদলানো হয়েছে। নতুন পাসওয়ার্ড দিয়ে সাইন ইন করুন।</p>
        <Link to="/login" className={`${buttonClass({ variant: 'primary', size: 'lg', fullWidth: true })} mt-8`}>
          Sign in
        </Link>
      </RecoveryLayout>
    )
  }
  return (
    <RecoveryLayout>
      <h1 className="font-display text-2xl font-semibold text-fg">Choose a new password</h1>
      <p className="mt-1.5 text-base text-fg-muted">Pick one that only you know. This link works once, for 30 minutes.</p>
      <p lang="bn" className="mt-1 font-bengali text-base text-fg-muted">শুধু আপনি জানেন এমন একটি পাসওয়ার্ড বেছে নিন।</p>
      <div className="mt-8">
        <NewPasswordForm
          submitLabel="Save and sign in"
          submit={async (next) => {
            try {
              await identity.resetPassword(c, { token, password: next })
            } catch (err) {
              if (isInvalidLink(err)) setExpired(true)
              throw err
            }
            setDone(true)
          }}
          describeError={resetProblem}
        />
      </div>
    </RecoveryLayout>
  )
}
