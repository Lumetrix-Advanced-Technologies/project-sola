import { useRef } from 'react'
import { identity } from '@owletly/sdk'
import { useOwletlyClient } from '@owletly/sdk/react'
import { AuthLayout, TwoStepSetup } from '@owletly/ui'
import { opsSignInMessage, withToken } from '../app/auth'

/**
 * An operator sets up two-step login (A-13: required for every operator): the QR code, the first code, the recovery
 * codes. `token` is the password-only session the set-up runs with; `onEnabled` receives the two-step session owletly-core
 * answers, once the recovery codes are stored. `password` skips asking again right after signing in.
 */
export function TwoStepEnrol({ token, password, onEnabled, onCancel }: { token: string; password?: string; onEnabled: (twoStepToken: string) => void; onCancel?: () => void }) {
  const c = useOwletlyClient()
  // the two-step session from the set-up, kept until the recovery codes are stored
  const enabled = useRef('')
  return (
    <AuthLayout product="ops" tone="ink" statement="Two keys for the owl's door: your password and your phone." footer="Platform admins only. Every sign-in and change is audited.">
      <h1 className="font-display text-2xl font-semibold text-fg">Set up two-step login</h1>
      <p className="mt-1.5 text-base text-fg-muted">Ops opens only with a code from your phone as well as your password. It takes a minute, once.</p>
      <div className="mt-8">
        <TwoStepSetup
          password={password}
          start={(pw) => identity.totpSetup(c, { password: pw }, withToken(token))}
          confirm={async (code) => {
            const r = await identity.totpEnable(c, { code }, withToken(token))
            enabled.current = r.session.token
            return r
          }}
          onDone={() => onEnabled(enabled.current)}
          describeError={(e) => opsSignInMessage(e) ?? 'Something went wrong.'}
        />
      </div>
      {onCancel ? (
        <button type="button" onClick={onCancel} className="mt-6 text-sm text-fg-subtle underline-offset-2 hover:text-fg hover:underline">
          Sign out
        </button>
      ) : null}
    </AuthLayout>
  )
}
