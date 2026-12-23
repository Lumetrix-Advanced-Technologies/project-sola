import { useState, type FormEvent, type ReactNode } from 'react'
import { Link, Navigate, useNavigate } from 'react-router'
import { Eye, EyeOff, Info, MailCheck, TriangleAlert } from 'lucide-react'
import { ProblemError, describeError, identity, identityKeys, needsEmailVerification, signupWaitlisted, type SignupInfo } from '@owletly/sdk'
import { useAuthStore, useOwletlyMutation, useOwletlyQuery, useSession } from '@owletly/sdk/react'
import { AuthLayout, Button, Checkbox, Field, IconButton, Input, OwlLoader, Select, buttonClass } from '@owletly/ui'
import { SUPPORT_EMAIL, siteOrigin } from '../app/alpha'
import { RecoveryAlert, recoveryMessage } from './ForgotPage'

/** The public site's legal pages (kb/legal/drafts/README.md: /legal/terms, /legal/privacy). */
export const termsUrl = (hostname?: string) => `${siteOrigin(hostname)}/legal/terms`
export const privacyUrl = (hostname?: string) => `${siteOrigin(hostname)}/legal/privacy`

/** The option that is not a country: the person's country is not open yet, so the waiting list takes over. */
export const OTHER_COUNTRY = 'OTHER'

/** A workspace slug suggested from the business name: lowercase letters, digits and dashes, 2-63 characters. */
export function slugify(name: string): string {
  return slugInput(name).replace(/-+$/g, '')
}

/** A slug as it is typed: lowercase letters, digits and dashes only (a dash being typed at the end stays). */
export function slugInput(raw: string): string {
  return raw
    .normalize('NFKD')
    .replace(/[̀-ͯ]/g, '') // the accents NFKD split off
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+/, '')
    .slice(0, 63)
}

/** What a refused sign-up means for the person (exported for the tests). */
export interface SignupProblem {
  /** The line above the button (null when every refusal is said under a field). */
  message: ReactNode
  /** Refusals that belong under a field, by field name. */
  fields: Record<string, string>
  /** The terms changed while the page was open: reload them and tick again. */
  termsOutdated: boolean
  /** The country is not open to sign-up (the waiting list takes over). */
  countryClosed: boolean
}

/**
 * What a refused sign-up means for the person (exported for the tests). An address that has an account is never a
 * refusal: the server answers like a new sign-up and emails the holder instead, so the inbox screen covers both.
 */
export function signupProblem(err: unknown): SignupProblem {
  const out: SignupProblem = { message: null, fields: {}, termsOutdated: false, countryClosed: false }
  if (!err) return out
  if (!(err instanceof ProblemError)) {
    out.message = describeError(err)
    return out
  }
  if (err.status === 400 && err.errors.length) {
    for (const f of err.errors) {
      if (f.field === 'accepted_terms_version') out.termsOutdated = true
      else out.fields[f.field] = f.message
    }
    if (out.termsOutdated) out.message = 'Our terms were updated while you were on this page. Read the new version, then tick the box again.'
    else if (!Object.keys(out.fields).length) out.message = 'Check the details and try again.'
    return out
  }
  if (err.code === 'signup_country_closed') {
    out.countryClosed = true
    return out
  }
  if (err.code === 'slug_taken') {
    out.fields.slug = 'That workspace address is taken. Choose another.'
    return out
  }
  if (err.code === 'signup_disabled') {
    out.message = `Sign-up is closed right now. Write to ${SUPPORT_EMAIL} and we will set your workspace up.`
    return out
  }
  if (err.status === 429) out.message = 'Too many attempts. Wait a minute, then try again.'
  else if (err.status === 0) out.message = 'Could not reach Owletly. Check your connection, then try again.'
  else if (err.status >= 500) out.message = 'Owletly is not answering right now. Try again in a minute.'
  else out.message = describeError(err)
  return out
}

function Notice({ tone = 'info', children }: { tone?: 'info' | 'down'; children: ReactNode }) {
  return (
    <div
      role={tone === 'down' ? 'alert' : 'note'}
      className={
        tone === 'down'
          ? 'flex items-start gap-2 rounded-md border border-down/25 bg-down/8 px-3 py-2.5 text-sm text-fg'
          : 'flex items-start gap-2.5 rounded-lg border border-accent/30 bg-accent-soft/60 px-3.5 py-3 text-sm text-fg'
      }
    >
      {tone === 'down' ? <TriangleAlert className="mt-0.5 size-4 shrink-0 text-down" aria-hidden="true" /> : <Info className="mt-0.5 size-4 shrink-0 text-accent-strong" aria-hidden="true" />}
      <div className="min-w-0">{children}</div>
    </div>
  )
}

/** The frame of the sign-up page: the owl, the promise, help in the small print. */
function SignupLayout({ children }: { children: ReactNode }) {
  return (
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
      footer={<>Questions before you start? Write to {SUPPORT_EMAIL}.</>}
    >
      {children}
    </AuthLayout>
  )
}

/** The link back to sign-in for a person who has an account. */
function SignInLink({ email, children = 'Sign in' }: { email: string; children?: ReactNode }) {
  return (
    <Link to="/login" state={{ email }} className="font-medium text-accent-strong underline-offset-2 hover:underline">
      {children}
    </Link>
  )
}

/**
 * The waiting list (D-1691): the person's country is not open yet, or sign-up is closed. One answer whatever the
 * address (POST /public/v1/identity/waitlist, 202 for every address).
 */
function Waitlist({ email: initial, tenantName, name, country, reason }: { email: string; tenantName: string; name: string; country?: string; reason: 'country' | 'invite-only' }) {
  const [email, setEmail] = useState(initial)
  const [done, setDone] = useState<string | null>(null)
  const join = useOwletlyMutation((c, input: { email: string }) => identity.joinWaitlist(c, { ...input, tenant_name: tenantName || undefined, name: name || undefined, country }), {
    onSuccess: (_r, v) => setDone(v.email),
  })
  const message = recoveryMessage(join.error)
  if (done) {
    return (
      <p role="status" className="rounded-lg border border-accent/30 bg-accent-soft/60 px-3.5 py-3 text-sm text-fg">
        You are on the list. We will write to <span className="font-medium">{done}</span> as soon as Owletly opens {reason === 'country' ? 'in your country' : 'its doors'}.
      </p>
    )
  }
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault()
        join.mutate({ email: email.trim() })
      }}
      className="flex flex-col gap-4 rounded-xl border border-line bg-surface p-4 shadow-xs"
      noValidate
      aria-label="Waiting list"
    >
      <div className="flex items-center gap-2">
        <MailCheck className="size-4 shrink-0 text-accent-strong" aria-hidden="true" />
        <p className="font-display text-md font-semibold text-fg">{reason === 'country' ? 'Owletly is not open in your country yet' : 'Owletly is invite-only right now'}</p>
      </div>
      <p className="text-sm text-fg-muted">
        {reason === 'country' ? 'We are starting with Bangladesh and Australia. ' : 'We are letting businesses in a few at a time. '}
        Leave your email and we will tell you the moment you can sign up.
      </p>
      <p lang="bn" className="font-bengali text-sm text-fg-muted">আপনার ইমেইল রেখে যান; দরজা খুললেই আমরা জানাব।</p>
      <Field label="Work email" required>
        <Input type="email" size="lg" autoComplete="username" inputMode="email" value={email} onChange={(e) => setEmail(e.target.value)} placeholder="you@example.com" />
      </Field>
      {message ? <RecoveryAlert>{message}</RecoveryAlert> : null}
      <Button type="submit" variant="primary" size="lg" fullWidth loading={join.isPending} disabled={!email.trim()}>
        Tell me when I can sign up
      </Button>
    </form>
  )
}

/**
 * Sign-up (beta E3; D-1691): business name, a workspace address suggested from it, the country from the packs
 * sign-up is open to (anything else offers the waiting list), the owner's name, email and password, and the terms and
 * privacy policy to accept by version (GET /public/v1/identity/signup says which). A sign-up ends on the inbox screen
 * (the address is confirmed by email before the first console session) — also when the address has an account already,
 * which the server never says (the holder is emailed instead); while Owletly is invite-only it joins the waiting list.
 */
export function SignupPage() {
  const session = useSession()
  const auth = useAuthStore()
  const navigate = useNavigate()
  const info = useOwletlyQuery(identityKeys.signupInfo(), (c, { signal }) => identity.signupInfo(c, { signal }), { staleTime: 5 * 60_000, retry: 1 })
  const [business, setBusiness] = useState('')
  const [slug, setSlug] = useState('')
  const [slugTouched, setSlugTouched] = useState(false)
  const [country, setCountry] = useState<string | null>(null)
  const [name, setName] = useState('')
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [reveal, setReveal] = useState(false)
  const [accepted, setAccepted] = useState(false)
  const [waitlisted, setWaitlisted] = useState(false)

  const signup = useOwletlyMutation(
    (c, input: Parameters<typeof identity.signup>[1]) => identity.signup(c, input),
    {
      onSuccess: (res) => {
        if (signupWaitlisted(res)) {
          setWaitlisted(true)
          return
        }
        if (needsEmailVerification(res)) {
          navigate('/verify', { state: { email: email.trim(), reason: 'sign-up' } })
          return
        }
        // a build without email (dev) opens the console at once
        auth.setToken(res.token)
        navigate('/', { replace: true })
      },
      onError: (err) => {
        const p = signupProblem(err)
        if (p.termsOutdated) {
          setAccepted(false)
          void info.refetch()
        }
        if (p.countryClosed) setCountry(OTHER_COUNTRY)
      },
    },
  )

  if (session && !signup.isPending) return <Navigate to="/" replace />

  const data: SignupInfo | undefined = info.data
  const countries = data?.countries ?? []
  const chosen = country ?? countries[0]?.code ?? ''
  const problem = signupProblem(signup.error)
  const version = data?.terms_version ?? ''
  const canSubmit = Boolean(business.trim() && slug && name.trim() && email.trim() && password && accepted && chosen && chosen !== OTHER_COUNTRY)

  const onSubmit = (e: FormEvent) => {
    e.preventDefault()
    if (!canSubmit) return
    signup.mutate({
      tenant_name: business.trim(),
      slug,
      country: chosen,
      email: email.trim(),
      password,
      name: name.trim(),
      ...(version ? { accepted_terms_version: version } : {}),
    })
  }

  if (info.isPending) {
    return (
      <SignupLayout>
        <OwlLoader variant="page" label="Getting things ready…" />
      </SignupLayout>
    )
  }
  if (info.isError || !data) {
    return (
      <SignupLayout>
        <h1 className="font-display text-2xl font-semibold text-fg">Create your workspace</h1>
        <div className="mt-6">
          <RecoveryAlert>{recoveryMessage(info.error) ?? 'Could not load the sign-up page.'}</RecoveryAlert>
        </div>
        <Button variant="primary" size="lg" fullWidth className="mt-6" onClick={() => void info.refetch()}>
          Try again
        </Button>
      </SignupLayout>
    )
  }
  if (!data.open) {
    return (
      <SignupLayout>
        <h1 className="font-display text-2xl font-semibold text-fg">Sign-up is closed right now</h1>
        <p className="mt-1.5 text-base text-fg-muted">The Owletly team sets workspaces up by hand at the moment. Write to {SUPPORT_EMAIL} and we will get you started.</p>
        <p className="mt-6 text-sm text-fg-muted">
          Already have an account? <SignInLink email={email.trim()} />
        </p>
      </SignupLayout>
    )
  }
  if (waitlisted) {
    return (
      <SignupLayout>
        <div className="flex items-center gap-3">
          <MailCheck className="size-6 text-accent-strong" aria-hidden="true" />
          <h1 className="font-display text-2xl font-semibold text-fg">You are on the list</h1>
        </div>
        <p role="status" className="mt-3 text-base text-fg-muted">
          Owletly is invite-only right now. We have <span className="font-medium text-fg">{email.trim()}</span> and will write to you as soon as your workspace can open; nothing was created yet.
        </p>
        <p lang="bn" className="mt-1 font-bengali text-base text-fg-muted">Owletly এখন শুধু আমন্ত্রণে খোলা। আপনার ইমেইল আমাদের কাছে আছে; ওয়ার্কস্পেস খোলা গেলেই জানাব।</p>
        <Link to="/login" className={`${buttonClass({ variant: 'secondary', size: 'lg', fullWidth: true })} mt-8`}>
          Back to sign in
        </Link>
      </SignupLayout>
    )
  }

  return (
    <SignupLayout>
      <h1 className="font-display text-2xl font-semibold text-fg">Create your workspace</h1>
      <p className="mt-1.5 text-base text-fg-muted">Your shop, your books and your customers in one place. It takes a minute.</p>
      <p lang="bn" className="mt-1 font-bengali text-base text-fg-muted">আপনার দোকান, হিসাব আর কাস্টমার এক জায়গায়। এক মিনিটেই শুরু।</p>

      {data.invite_only ? (
        <div className="mt-6">
          <Notice>
            <span className="font-medium">Owletly is invite-only right now.</span> Fill this in and we will put you on the waiting list; your workspace opens as soon as we can let you in.
          </Notice>
        </div>
      ) : null}

      <form onSubmit={onSubmit} className="mt-6 flex flex-col gap-4" noValidate>
        <Field label="Business name" required error={problem.fields.tenant_name}>
          <Input
            size="lg"
            autoComplete="organization"
            autoFocus
            value={business}
            onChange={(e) => {
              setBusiness(e.target.value)
              if (!slugTouched) setSlug(slugify(e.target.value))
            }}
            placeholder="Khulna Crafts"
          />
        </Field>
        <Field label="Workspace address" required help="Lowercase letters, digits and dashes. Your team signs in to this workspace by name." error={problem.fields.slug}>
          <Input
            size="lg"
            autoComplete="off"
            inputMode="url"
            value={slug}
            onChange={(e) => {
              setSlugTouched(true)
              setSlug(slugInput(e.target.value))
            }}
            placeholder="khulna-crafts"
          />
        </Field>
        <Field label="Country" required error={problem.fields.country}>
          <Select
            size="lg"
            value={chosen}
            onChange={(e) => setCountry(e.target.value)}
            options={[...countries.map((c) => ({ value: c.code, label: c.name })), { value: OTHER_COUNTRY, label: 'Another country' }]}
          />
        </Field>

        {chosen === OTHER_COUNTRY ? (
          <Waitlist email={email.trim()} tenantName={business.trim()} name={name.trim()} reason="country" />
        ) : (
          <>
            <Field label="Your name" required error={problem.fields.name}>
              <Input size="lg" autoComplete="name" value={name} onChange={(e) => setName(e.target.value)} placeholder="Nasrin Akter" />
            </Field>
            <Field label="Work email" required help="We will send a link to confirm it before your workspace opens." error={problem.fields.email}>
              <Input type="email" size="lg" autoComplete="username" inputMode="email" value={email} onChange={(e) => setEmail(e.target.value)} placeholder="you@example.com" />
            </Field>
            <Field label="Password" required help={`At least ${data.password_min_length} characters. A short sentence only you know works well.`} error={problem.fields.password}>
              <Input
                type={reveal ? 'text' : 'password'}
                size="lg"
                autoComplete="new-password"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                trailing={
                  <IconButton size="sm" aria-label={reveal ? 'Hide password' : 'Show password'} onClick={() => setReveal((r) => !r)}>
                    {reveal ? <EyeOff /> : <Eye />}
                  </IconButton>
                }
              />
            </Field>
            <Checkbox
              checked={accepted}
              onChange={(e) => setAccepted(e.target.checked)}
              label={
                <>
                  I accept the{' '}
                  <a className="font-medium text-accent-strong underline-offset-2 hover:underline" href={termsUrl()} target="_blank" rel="noopener noreferrer">
                    Terms of Service
                  </a>{' '}
                  and the{' '}
                  <a className="font-medium text-accent-strong underline-offset-2 hover:underline" href={privacyUrl()} target="_blank" rel="noopener noreferrer">
                    Privacy Policy
                  </a>
                  {version ? <span className="text-fg-muted"> (version {version})</span> : null}
                </>
              }
              description="For your business. You can close the workspace and take your data with you at any time."
            />

            {problem.message ? <Notice tone="down">{problem.message}</Notice> : null}

            <Button type="submit" variant="primary" size="lg" fullWidth loading={signup.isPending} disabled={!canSubmit} className="mt-2">
              {data.invite_only ? 'Join the waiting list' : 'Create workspace'}
            </Button>
          </>
        )}
      </form>

      <p className="mt-6 text-sm text-fg-muted">
        Already have an account? <SignInLink email={email.trim()} />
      </p>
    </SignupLayout>
  )
}
