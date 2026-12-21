import { useEffect, useRef } from 'react'
import { Check, Tag, X } from 'lucide-react'
import { Button, Field, Input } from '@owletly/ui'
import type { CheckoutCopy } from './copy'
import { groupCode } from './form'

/**
 * The voucher code input and the "applied" state. Loaded when the shopper opens it (or arrives with a code
 * applied), so the checkout page's first download stays small. The quote decides whether a code applies.
 */
export default function VoucherField({
  t,
  draft,
  applied,
  error,
  checking,
  autoFocus,
  onDraft,
  onApply,
  onRemove,
}: {
  t: CheckoutCopy
  draft: string
  /** The code the current quote priced with ('' = none applied). */
  applied: string
  error: string | null
  checking: boolean
  autoFocus: boolean
  onDraft: (v: string) => void
  onApply: () => void
  onRemove: () => void
}) {
  const input = useRef<HTMLInputElement>(null)
  useEffect(() => {
    if (autoFocus) input.current?.focus()
  }, [autoFocus])

  if (applied) {
    return (
      <div className="flex items-center justify-between gap-3 rounded-lg border border-ok/30 bg-ok/8 py-1.5 pl-4 pr-1.5" role="status">
        <span className="flex min-w-0 items-center gap-2.5 text-sm text-fg">
          <Check className="size-4 shrink-0 text-ok" aria-hidden="true" />
          <span className="truncate">{t.voucherApplied(groupCode(applied))}</span>
        </span>
        <Button variant="ghost" size="lg" icon={<X />} onClick={onRemove}>
          {t.removeVoucher}
        </Button>
      </div>
    )
  }
  return (
    <Field error={error ? (t.voucherErr[error] ?? t.voucherErr.generic) : undefined} label={t.voucher}>
      <div className="flex gap-2">
        <Input
          ref={input}
          size="lg"
          name="voucher"
          autoComplete="off"
          autoCapitalize="characters"
          spellCheck={false}
          placeholder={t.voucherHint}
          value={draft}
          onChange={(e) => onDraft(e.target.value.toUpperCase())}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault()
              onApply()
            }
          }}
          leading={<Tag aria-hidden="true" />}
          className="flex-1 font-mono tracking-wide"
          lang="en"
        />
        <Button type="button" variant="secondary" size="lg" className="h-12" onClick={onApply} loading={checking} disabled={!draft.trim()}>
          {t.apply}
        </Button>
      </div>
    </Field>
  )
}
