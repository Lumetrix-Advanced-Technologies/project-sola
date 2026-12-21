import { useEffect, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { KeyRound, ShieldCheck, Smartphone, TriangleAlert } from 'lucide-react'
import { Button } from '../components/Button'
import { CopyButton } from '../components/CodeBlock'
import { Field, Input } from '../components/form'
import { cn } from '../lib/cn'
import { QrCode } from './QrCode'
import { RecoveryCodes } from './RecoveryCodes'
import { groupSecret, isTotpCode, normalizeRecoveryCode, normalizeTotp } from './codes'

/** What a set-up answers (POST /v1/identity/mfa/totp/setup), shown once. */
export interface TotpSecret {
  secret: string
  otpauth_url: string
  issuer: string
  account: string
}

function ErrorLine({ children }: { children: ReactNode }) {
  return (
    <p role="alert" className="flex items-start gap-2 rounded-md border border-down/25 bg-down/8 px-3 py-2.5 text-sm text-fg">
      <TriangleAlert className="mt-0.5 size-4 shrink-0 text-down" aria-hidden="true" />
      {children}
    </p>
  )
}

export interface TwoStepCodeFormProps {
  /** Sends a TOTP code or a recovery code (exactly one is set). */
  onSubmit: (v: { code?: string; recovery_code?: string }) => void
  pending?: boolean
  /** The last attempt's problem, in words. */
  error?: string | null
  /** "Use another account" / "Back". */
  onCancel?: () => void
  cancelLabel?: string
  submitLabel?: string
}

/**
 * The second sign-in step: a six-digit code from the authenticator app, or one of the recovery codes. The code field
 * says what it wants to password managers and phones (autocomplete one-time-code, numeric keyboard).
 */
export function TwoStepCodeForm({ onSubmit, pending = false, error, onCancel, cancelLabel = 'Back', submitLabel = 'Verify' }: TwoStepCodeFormProps) {
  const [recovery, setRecovery] = useState(false)
  const [value, setValue] = useState('')
  const ready = recovery ? normalizeRecoveryCode(value).length >= 6 : isTotpCode(value)
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (!ready || pending) return
    onSubmit(recovery ? { recovery_code: normalizeRecoveryCode(value) } : { code: normalizeTotp(value) })
  }
  return (
    <form onSubmit={submit} className="flex flex-col gap-4" noValidate>
      {recovery ? (
        <Field label="Recovery code" required help="One of the codes you saved when you set up two-step login. Each works once.">
          <Input size="lg" autoComplete="off" autoCapitalize="off" spellCheck={false} autoFocus value={value} onChange={(e) => setValue(e.target.value)} className="font-mono" />
        </Field>
      ) : (
        <Field label="Code from your authenticator app" required help="Open the app and type the 6 digits it shows for Owletly.">
          <Input
            size="lg"
            inputMode="numeric"
            autoComplete="one-time-code"
            pattern="[0-9 ]*"
            maxLength={9}
            autoFocus
            value={value}
            onChange={(e) => setValue(e.target.value)}
            placeholder="123 456"
            className="font-mono tracking-[0.2em]"
          />
        </Field>
      )}
      {error ? <ErrorLine>{error}</ErrorLine> : null}
      <Button type="submit" variant="primary" size="lg" fullWidth loading={pending} disabled={!ready}>
        {submitLabel}
      </Button>
      <div className="flex flex-wrap items-center justify-between gap-2 text-sm">
        <button
          type="button"
          className="rounded-sm text-accent-strong underline-offset-2 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-focus"
          onClick={() => {
            setRecovery((r) => !r)
            setValue('')
          }}
        >
          {recovery ? 'Use a code from the app instead' : 'Lost your phone? Use a recovery code'}
        </button>
        {onCancel ? (
          <button type="button" onClick={onCancel} className="rounded-sm text-fg-subtle outline-none hover:text-fg focus-visible:ring-2 focus-visible:ring-focus">
            {cancelLabel}
          </button>
        ) : null}
      </div>
    </form>
  )
}

export interface TwoStepSetupProps {
  /** Starts a set-up with the account password; answers the secret (shown once). */
  start: (password: string) => Promise<TotpSecret>
  /** Confirms with the first code; answers the recovery codes (shown once). */
  confirm: (code: string) => Promise<{ recovery_codes: string[] }>
  /** After the person stored the recovery codes. */
  onDone: () => void
  /** The password is already known (right after signing in): the set-up starts straight away. */
  password?: string
  /** A problem in words (wrong password, wrong code, …). */
  describeError: (e: unknown) => string
  className?: string
}

type Step = { at: 'password' } | { at: 'starting' } | { at: 'scan'; secret: TotpSecret } | { at: 'codes'; codes: string[]; account: string }

/**
 * Two-step login set-up (TOTP): the password again → scan the QR code (or type the key) → the first code → the
 * recovery codes, which must be confirmed as stored before `onDone`. Used by ops (required for operators, A-13) and by
 * the console (optional for owners and staff).
 */
export function TwoStepSetup({ start, confirm, onDone, password: known, describeError, className }: TwoStepSetupProps) {
  const [step, setStep] = useState<Step>(known ? { at: 'starting' } : { at: 'password' })
  const [password, setPassword] = useState('')
  const [code, setCode] = useState('')
  const [error, setError] = useState<string | null>(null)
  const [pending, setPending] = useState(false)
  const [stored, setStored] = useState(false)
  // one set-up per mount, also under StrictMode's double effects: a second start would replace the pending secret
  const started = useRef(false)

  const begin = async (pw: string) => {
    setPending(true)
    setError(null)
    try {
      setStep({ at: 'scan', secret: await start(pw) })
    } catch (e) {
      setError(describeError(e))
      setStep({ at: 'password' })
    } finally {
      setPending(false)
    }
  }
  useEffect(() => {
    if (!known || started.current) return
    started.current = true
    void begin(known)
    // eslint-disable-next-line react-hooks/exhaustive-deps -- once, with the password the sign-in already checked
  }, [known])

  const finish = async (e: FormEvent) => {
    e.preventDefault()
    if (step.at !== 'scan' || !isTotpCode(code)) return
    setPending(true)
    setError(null)
    try {
      const r = await confirm(normalizeTotp(code))
      setStep({ at: 'codes', codes: r.recovery_codes, account: step.secret.account })
    } catch (err) {
      setError(describeError(err))
    } finally {
      setPending(false)
    }
  }

  return (
    <div className={cn('flex flex-col gap-5', className)}>
      <ol className="flex items-center gap-2 text-xs text-fg-subtle" aria-label="Steps">
        {[
          { k: 'scan', label: 'Scan', icon: Smartphone },
          { k: 'code', label: 'Confirm', icon: KeyRound },
          { k: 'codes', label: 'Save codes', icon: ShieldCheck },
        ].map((s, i) => {
          const active = (step.at === 'codes' && s.k === 'codes') || (step.at !== 'codes' && i < 2)
          const Icon = s.icon
          return (
            <li key={s.k} className={cn('inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1', active ? 'border-accent/50 text-fg' : 'border-line')}>
              <Icon className="size-3.5" aria-hidden="true" />
              {s.label}
            </li>
          )
        })}
      </ol>

      {step.at === 'password' ? (
        <form
          className="flex flex-col gap-4"
          onSubmit={(e) => {
            e.preventDefault()
            if (password) void begin(password)
          }}
        >
          <Field label="Your password" required help="To set up two-step login, confirm it is you.">
            <Input type="password" size="lg" autoComplete="current-password" autoFocus value={password} onChange={(e) => setPassword(e.target.value)} />
          </Field>
          {error ? <ErrorLine>{error}</ErrorLine> : null}
          <Button type="submit" variant="primary" size="lg" fullWidth loading={pending} disabled={!password}>
            Continue
          </Button>
        </form>
      ) : null}

      {step.at === 'starting' ? <p className="text-sm text-fg-muted">Preparing your set-up…</p> : null}

      {step.at === 'scan' ? (
        <form className="flex flex-col gap-4" onSubmit={finish} noValidate>
          <p className="text-sm text-fg-muted">
            Scan this code with an authenticator app (Google Authenticator, Microsoft Authenticator, 1Password, Aegis, …). It adds “{step.secret.issuer}” for{' '}
            <span className="font-medium text-fg">{step.secret.account}</span>.
          </p>
          <div className="flex flex-col items-center gap-3 rounded-xl border border-line bg-surface p-4 sm:flex-row sm:items-start">
            <QrCode value={step.secret.otpauth_url} label={`QR code for ${step.secret.issuer} two-step login`} size={168} />
            <div className="min-w-0 text-sm">
              <p className="font-medium text-fg">Cannot scan it?</p>
              <p className="mt-1 text-fg-subtle">Choose “enter a setup key” in the app and type this key (time-based):</p>
              <p className="mt-2 flex items-center gap-1 break-all rounded-md bg-surface-2 px-2 py-1.5 font-mono text-xs text-fg">
                <span className="min-w-0 flex-1">{groupSecret(step.secret.secret)}</span>
                <CopyButton text={step.secret.secret} label="Copy the setup key" />
              </p>
            </div>
          </div>
          <Field label="The 6-digit code the app shows now" required>
            <Input
              size="lg"
              inputMode="numeric"
              autoComplete="one-time-code"
              pattern="[0-9 ]*"
              maxLength={9}
              value={code}
              onChange={(e) => setCode(e.target.value)}
              placeholder="123 456"
              className="font-mono tracking-[0.2em]"
            />
          </Field>
          {error ? <ErrorLine>{error}</ErrorLine> : null}
          <Button type="submit" variant="primary" size="lg" fullWidth loading={pending} disabled={!isTotpCode(code)}>
            Turn on two-step login
          </Button>
        </form>
      ) : null}

      {step.at === 'codes' ? (
        <div className="flex flex-col gap-4">
          <p className="text-sm text-fg-muted">
            Two-step login is on. If you lose your phone, sign in with one of these recovery codes instead of a code from the app.
          </p>
          <RecoveryCodes codes={step.codes} account={step.account} onConfirmedChange={setStored} />
          <Button variant="primary" size="lg" fullWidth disabled={!stored} onClick={onDone}>
            Continue
          </Button>
        </div>
      ) : null}
    </div>
  )
}
