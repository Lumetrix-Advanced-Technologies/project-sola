import { useId, useState } from 'react'
import { Download } from 'lucide-react'
import { Checkbox } from '../components/form'
import { CopyButton } from '../components/CodeBlock'
import { cn } from '../lib/cn'

export interface RecoveryCodesProps {
  codes: string[]
  /** The account they belong to (in the saved file). */
  account?: string
  /** Called with true once the person confirms they stored the codes. */
  onConfirmedChange?: (confirmed: boolean) => void
  className?: string
}

/** The text a person saves: one code per line, with what they are for. */
export function recoveryCodesText(codes: string[], account?: string): string {
  return [
    `Owletly two-step login recovery codes${account ? ` for ${account}` : ''}`,
    'Each code works once, instead of a code from your authenticator app. Keep them somewhere safe and offline.',
    '',
    ...codes,
    '',
  ].join('\n')
}

/**
 * Recovery codes, shown once (two-step login): copy, download as a text file, and a confirmation the caller can require
 * before moving on. The codes are never stored by the app.
 */
export function RecoveryCodes({ codes, account, onConfirmedChange, className }: RecoveryCodesProps) {
  const [confirmed, setConfirmed] = useState(false)
  const listId = useId()
  const text = recoveryCodesText(codes, account)
  const download = () => {
    const url = URL.createObjectURL(new Blob([text], { type: 'text/plain' }))
    const a = document.createElement('a')
    a.href = url
    a.download = 'owletly-recovery-codes.txt'
    a.click()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  }
  return (
    <div className={cn('flex flex-col gap-3', className)}>
      <ol id={listId} aria-label="Recovery codes" className="grid grid-cols-2 gap-x-4 gap-y-1.5 rounded-lg border border-line bg-surface-2 p-4 font-mono text-sm text-fg">
        {codes.map((c) => (
          <li key={c} className="tracking-wide">
            {c}
          </li>
        ))}
      </ol>
      <div className="flex items-center gap-2 text-sm">
        <span className="inline-flex items-center gap-1 rounded-md border border-line px-2 py-1 text-fg-muted">
          <CopyButton text={text} label="Copy the recovery codes" /> Copy
        </span>
        <button
          type="button"
          onClick={download}
          className="inline-flex items-center gap-1.5 rounded-md border border-line px-2.5 py-1.5 text-fg-muted outline-none hover:border-line-strong hover:text-fg focus-visible:ring-2 focus-visible:ring-focus"
        >
          <Download className="size-3.5" aria-hidden="true" /> Download
        </button>
      </div>
      <Checkbox
        checked={confirmed}
        onChange={(e) => {
          setConfirmed(e.target.checked)
          onConfirmedChange?.(e.target.checked)
        }}
        label="I stored these codes somewhere safe"
        description="They are shown only now. Each one signs you in once if you lose your phone."
      />
    </div>
  )
}
