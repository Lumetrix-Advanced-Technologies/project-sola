import { useState, type FormEvent } from 'react'
import { Eye, EyeOff, TriangleAlert } from 'lucide-react'
import { Button, IconButton } from '../components/Button'
import { Field, Input } from '../components/form'

export interface NewPasswordFormProps {
  /** Saves the new password; a rejection is shown with `describeError`. */
  submit: (newPassword: string) => Promise<void>
  /** A problem in words, and whether it is about the new password itself (shown under the field). */
  describeError: (e: unknown) => { message: string; field?: boolean }
  submitLabel?: string
}

/**
 * Choose a password after signing in with a one-time password from the Owletly team (A-27): typed twice, revealable.
 * The length and strength rules are the server's (its message is shown under the field).
 */
export function NewPasswordForm({ submit, describeError, submitLabel = 'Save and continue' }: NewPasswordFormProps) {
  const [next, setNext] = useState('')
  const [again, setAgain] = useState('')
  const [reveal, setReveal] = useState(false)
  const [pending, setPending] = useState(false)
  const [error, setError] = useState<{ message: string; field?: boolean } | null>(null)
  const mismatch = again.length > 0 && next !== again
  const onSubmit = async (e: FormEvent) => {
    e.preventDefault()
    if (!next || mismatch || pending) return
    setPending(true)
    setError(null)
    try {
      await submit(next)
    } catch (err) {
      setError(describeError(err))
    } finally {
      setPending(false)
    }
  }
  return (
    <form onSubmit={(e) => void onSubmit(e)} className="flex flex-col gap-4" noValidate>
      <Field label="New password" required help="At least 10 characters. A short sentence is easy to remember." error={error?.field ? error.message : undefined}>
        <Input
          type={reveal ? 'text' : 'password'}
          size="lg"
          autoComplete="new-password"
          autoFocus
          value={next}
          onChange={(e) => setNext(e.target.value)}
          trailing={
            <IconButton size="sm" aria-label={reveal ? 'Hide password' : 'Show password'} onClick={() => setReveal((r) => !r)}>
              {reveal ? <EyeOff /> : <Eye />}
            </IconButton>
          }
        />
      </Field>
      <Field label="The same password again" required error={mismatch ? 'The two passwords are not the same.' : undefined}>
        <Input type={reveal ? 'text' : 'password'} size="lg" autoComplete="new-password" value={again} onChange={(e) => setAgain(e.target.value)} />
      </Field>
      {error && !error.field ? (
        <p role="alert" className="flex items-start gap-2 rounded-md border border-down/25 bg-down/8 px-3 py-2.5 text-sm text-fg">
          <TriangleAlert className="mt-0.5 size-4 shrink-0 text-down" aria-hidden="true" />
          {error.message}
        </p>
      ) : null}
      <Button type="submit" variant="primary" size="lg" fullWidth loading={pending} disabled={!next || !again || mismatch}>
        {submitLabel}
      </Button>
    </form>
  )
}
