import { useId, useState } from 'react'
import { Check, Copy, ShieldAlert } from 'lucide-react'
import { Button, Checkbox, copyText } from '@owletly/ui'

/**
 * The dialog that shows a one-time secret stays open until the box is ticked: Esc, the backdrop and the header X only
 * say why (Dialog `lockedReason`), so a stray Esc can never drop a secret nobody can show again.
 */
export const SECRET_LOCK_REASON = 'Tick “I have copied it and stored it safely” to close: the secret is shown only once.'

/**
 * A secret shown exactly once (an API key or a webhook signing secret). It lives only in this component's props:
 * nothing is stored in the console, and closing the dialog drops it. The owner copies it, ticks the box, and only
 * then can close.
 */
export function SecretReveal({
  secret,
  label,
  lostHint,
  acknowledged,
  onAcknowledge,
}: {
  secret: string
  /** "API key secret", "Signing secret". */
  label: string
  /** What to do if it is lost ("Revoke the key and create a new one."). */
  lostHint: string
  acknowledged: boolean
  onAcknowledge: (v: boolean) => void
}) {
  const id = useId()
  const [copied, setCopied] = useState<'ok' | 'failed' | null>(null)
  return (
    <div className="flex flex-col gap-4">
      <div role="note" className="flex gap-3 rounded-lg border border-degraded/35 bg-degraded/8 px-4 py-3 text-sm">
        <ShieldAlert className="mt-0.5 size-4 shrink-0 text-degraded" aria-hidden="true" />
        <div className="min-w-0">
          <p className="font-medium text-fg">Copy it now: owletly shows it only once.</p>
          <p className="mt-0.5 text-fg-muted">
            It is stored sealed and nobody, owletly included, can show it again. Keep it in a password manager or your tool’s secret store, never in
            chat or email. {lostHint}
          </p>
        </div>
      </div>
      <div className="flex flex-col gap-1.5">
        <label htmlFor={id} className="text-sm font-medium text-fg">
          {label}
        </label>
        <div className="flex flex-wrap items-stretch gap-2">
          <input
            id={id}
            readOnly
            value={secret}
            spellCheck={false}
            autoComplete="off"
            onFocus={(e) => e.currentTarget.select()}
            className="h-9 min-w-0 flex-1 basis-64 rounded-md border border-line-strong bg-sunken px-3 font-mono text-xs text-fg outline-none focus-visible:ring-2 focus-visible:ring-focus"
          />
          <Button
            variant={copied === 'ok' ? 'secondary' : 'primary'}
            icon={copied === 'ok' ? <Check /> : <Copy />}
            onClick={async () => setCopied((await copyText(secret)) ? 'ok' : 'failed')}
          >
            {copied === 'ok' ? 'Copied' : 'Copy'}
          </Button>
        </div>
        <p className="min-h-4 text-xs text-fg-subtle" aria-live="polite">
          {copied === 'ok' ? 'Copied to the clipboard.' : copied === 'failed' ? 'The browser did not allow copying. Select the text and copy it by hand.' : ''}
        </p>
      </div>
      <Checkbox checked={acknowledged} onChange={(e) => onAcknowledge(e.target.checked)} label="I have copied it and stored it safely" />
    </div>
  )
}
