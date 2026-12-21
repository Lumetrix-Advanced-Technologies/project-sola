import { useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { ShieldCheck } from 'lucide-react'
import { ProblemError, identity, identityKeys } from '@owletly/sdk'
import { useAuthStore, useOwletlyClient, useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, Button, Card, CardBody, CardHeader, Dialog, Field, Input, Skeleton, TwoStepCodeForm, TwoStepSetup } from '@owletly/ui'

const problemText = (e: unknown): string =>
  e instanceof ProblemError
    ? e.code === 'invalid_code'
      ? 'That code did not work. Use the newest code in the app.'
      : e.status === 401 || e.errors.some((f) => f.field === 'password')
        ? 'That password is not right.'
        : e.detail || e.title
    : 'Something went wrong.'

/**
 * Two-step login for the signed-in person (security.md §3.1: optional for owners and staff, required for operators).
 * Set up: the password, a QR code, the first code, the recovery codes. The console then holds the two-step session
 * owletly-core answers. Turning it off asks for the password and a code.
 */
export function TwoStepCard() {
  const c = useOwletlyClient()
  const auth = useAuthStore()
  const qc = useQueryClient()
  const status = useOwletlyQuery(identityKeys.mfa(), (cl, { signal }) => identity.mfaStatus(cl, { signal }), { staleTime: 30_000 })
  const [setup, setSetup] = useState(false)
  const [off, setOff] = useState(false)
  const [password, setPassword] = useState('')
  const disable = useOwletlyMutation((cl, v: { code?: string; recovery_code?: string }) => identity.totpDisable(cl, { password, ...v }), {
    onSuccess: () => {
      setOff(false)
      setPassword('')
      void qc.invalidateQueries({ queryKey: identityKeys.mfa() })
    },
  })
  const s = status.data
  return (
    <Card className="mb-6">
      <CardHeader
        title="Two-step login"
        description="A code from an app on your phone as well as your password. Recommended for owners."
        actions={s ? <Badge tone={s.two_step_enabled ? 'ok' : 'neutral'}>{s.two_step_enabled ? 'On' : 'Off'}</Badge> : null}
      />
      <CardBody>
        {status.isPending ? (
          <Skeleton className="h-10 w-full" />
        ) : s?.two_step_enabled ? (
          <div className="flex flex-wrap items-center justify-between gap-3">
            <p className="flex items-center gap-2 text-sm text-fg-muted">
              <ShieldCheck className="size-4 text-ok" aria-hidden="true" />
              On. {s.recovery_codes_left} recovery {s.recovery_codes_left === 1 ? 'code' : 'codes'} left.
            </p>
            {s.required ? null : (
              <Button size="sm" variant="ghost" onClick={() => setOff(true)}>
                Turn off
              </Button>
            )}
          </div>
        ) : (
          <div className="flex flex-wrap items-center justify-between gap-3">
            <p className="text-sm text-fg-muted">Off. Anyone with your password can sign in.</p>
            <Button size="sm" variant="primary" icon={<ShieldCheck />} onClick={() => setSetup(true)}>
              Set up two-step login
            </Button>
          </div>
        )}
      </CardBody>
      {setup ? (
        <Dialog open onClose={() => setSetup(false)} title="Set up two-step login" size="md">
          <TwoStepSetup
            start={(pw) => identity.totpSetup(c, { password: pw })}
            confirm={async (code) => {
              const r = await identity.totpEnable(c, { code })
              // the session that passed two-step login replaces the password-only one
              if (r.session.token) auth.setToken(r.session.token)
              return r
            }}
            onDone={() => {
              setSetup(false)
              void qc.invalidateQueries({ queryKey: identityKeys.all })
            }}
            describeError={problemText}
          />
        </Dialog>
      ) : null}
      {off ? (
        <Dialog open onClose={() => setOff(false)} title="Turn off two-step login" description="Your password and a code from the app (or a recovery code)." size="sm">
          <div className="flex flex-col gap-4">
            <Field label="Your password" required>
              <Input type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} autoFocus />
            </Field>
            <TwoStepCodeForm
              submitLabel="Turn off"
              pending={disable.isPending}
              error={disable.error ? problemText(disable.error) : null}
              onSubmit={(v) => {
                if (password) disable.mutate(v)
              }}
            />
          </div>
        </Dialog>
      ) : null}
    </Card>
  )
}
