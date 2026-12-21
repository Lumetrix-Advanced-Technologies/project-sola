import { useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { Scale, TriangleAlert } from 'lucide-react'
import { ProblemError, describeError } from '@owletly/sdk'
import type { ContingencyCounsel, ContingencySwitch } from '@owletly/sdk/modules/ops'
import { useOwletlyClient } from '@owletly/sdk/react'
import { Button, Dialog, Field, Input, Textarea, cn, useToast } from '@owletly/ui'
import { confirmWord, effectiveAt, endSentence, overrideAt, switchLook, switchName, valueWord } from '../../lib/contingency'
import { refreshAfterWrite, sendWrite } from './writes'

type Choice = 'on' | 'off' | 'default'

const CHOICE_VALUE: Record<Choice, boolean | null> = { on: true, off: false, default: null }

/**
 * Change ONE contingency switch at the panel's scope (every Bangladeshi workspace, or one workspace): on, off, or back
 * to the layer below. A reason is required and the scope is typed to confirm, because these switches change how real
 * people pay. Billing's card switch always carries counsel's warning; the server refuses it in live mode until counsel's
 * clearance is recorded (422 counsel_not_cleared), and the dialog says so instead of offering it.
 */
export function SwitchDialog({
  sw,
  tenant,
  counsel,
  onClose,
}: {
  sw: ContingencySwitch
  /** The workspace the panel was read for (null: global). */
  tenant: { id: string; slug: string; name: string } | null
  counsel: ContingencyCounsel
  onClose: () => void
}) {
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const { toast } = useToast()
  const atTenant = tenant !== null
  const current = effectiveAt(sw, atTenant)
  const override = overrideAt(sw, atTenant)
  const [choice, setChoice] = useState<Choice>(() => (current ? 'off' : 'on'))
  const [reason, setReason] = useState('')
  const [typed, setTyped] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const word = confirmWord(tenant?.slug)
  const scope = tenant ? tenant.name : 'every Bangladeshi workspace'
  const isBillingCard = sw.key === 'billing.bd_card_contingency'
  const engaging = isBillingCard && choice === 'on'
  const counselBlocks = engaging && counsel.blocked
  const unchanged = (choice === 'default' && override === null) || (choice !== 'default' && override === CHOICE_VALUE[choice])
  const ready = reason.trim().length >= 5 && typed.trim() === word && !unchanged && !counselBlocks && !busy

  async function apply() {
    if (!ready) return
    setBusy(true)
    setError(null)
    try {
      await sendWrite(client, { key: sw.key, value: CHOICE_VALUE[choice] }, tenant?.id ?? null, reason.trim())
      await refreshAfterWrite(qc)
      toast({ tone: 'ok', title: `${switchName(sw.key)}: ${valueWord(CHOICE_VALUE[choice])} for ${scope}`, description: 'Recorded in the audit log.' })
      onClose()
    } catch (e) {
      setError(e)
    } finally {
      setBusy(false)
    }
  }

  const choices: Array<{ id: Choice; label: string; hint: string }> = [
    { id: 'on', label: switchLook(sw.kind, true).word, hint: override === true ? 'Already set here.' : endSentence(`Set ${valueWord(true)} for ${scope}`) },
    { id: 'off', label: switchLook(sw.kind, false).word, hint: override === false ? 'Already set here.' : endSentence(`Set ${valueWord(false)} for ${scope}`) },
    {
      id: 'default',
      label: atTenant ? 'Follow the global value' : `Back to the default (${sw.default ? 'on' : 'off'})`,
      hint: override === null ? 'Nothing is set here now.' : atTenant ? `Removes this workspace’s override; it then gets ${valueWord(sw.global_effective)}.` : 'Removes the global override.',
    },
  ]

  return (
    <Dialog
      open
      size="md"
      onClose={() => !busy && onClose()}
      title={`Change “${switchName(sw.key)}”`}
      description={
        <>
          {endSentence(`For ${scope}`)} Now <strong className="font-medium text-fg">{switchLook(sw.kind, current).word.toLowerCase()}</strong>
          {override === null ? (atTenant ? ', following the global value.' : ', at its default.') : ', set here by an operator.'}
        </>
      }
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={busy}>
            Cancel
          </Button>
          <Button variant={choice === 'off' && sw.kind === 'kill' ? 'danger' : 'primary'} loading={busy} disabled={!ready} onClick={() => void apply()}>
            {choice === 'default' ? 'Remove the override' : `Set ${valueWord(CHOICE_VALUE[choice])}`}
          </Button>
        </>
      }
    >
      <form
        className="flex flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault()
          void apply()
        }}
      >
        <p className="font-mono text-2xs text-fg-subtle">{sw.key}</p>
        <p className="text-sm text-fg-muted">{sw.purpose}</p>
        <fieldset className="flex flex-col gap-2">
          <legend className="mb-1.5 text-sm font-medium text-fg">New value</legend>
          {choices.map((c) => (
            <label
              key={c.id}
              className={cn(
                'flex cursor-pointer items-start gap-3 rounded-md border px-3 py-2.5 has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-focus',
                choice === c.id ? 'border-fg bg-surface-2' : 'border-line hover:border-line-strong',
              )}
            >
              <input type="radio" name="switch-value" value={c.id} checked={choice === c.id} onChange={() => setChoice(c.id)} className="mt-1 accent-[var(--color-fg)]" />
              <span className="min-w-0">
                <span className="block text-sm font-medium text-fg">{c.label}</span>
                <span className="block text-xs text-fg-muted">{c.hint}</span>
              </span>
            </label>
          ))}
        </fieldset>
        {isBillingCard ? <CounselNote counsel={counsel} engaging={engaging} /> : null}
        <Field label="Reason" required help="Kept in the audit log with this change. Name the incident or the provider’s letter.">
          <Textarea rows={2} maxLength={300} value={reason} onChange={(e) => setReason(e.target.value)} placeholder="bKash rejected Owletly’s merchant application (INC-0012)" />
        </Field>
        <Field label={<>Type <span className="font-mono">{word}</span> to confirm the scope</>} required>
          <Input value={typed} onChange={(e) => setTyped(e.target.value)} autoComplete="off" spellCheck={false} />
        </Field>
        {error ? <WriteProblem error={error} /> : null}
        <button type="submit" hidden />
      </form>
    </Dialog>
  )
}

/** Counsel's warning, always next to billing's card switch (D-586), and whether the gate refuses engaging it now. */
export function CounselNote({ counsel, engaging, className }: { counsel: ContingencyCounsel; engaging: boolean; className?: string }) {
  return (
    <div className={cn('flex items-start gap-2.5 rounded-md border px-3 py-2.5 text-sm', counsel.blocked && engaging ? 'border-down/40 bg-down/6' : 'border-degraded/40 bg-degraded/8', className)}>
      <Scale className="mt-0.5 size-4 shrink-0 text-degraded" aria-hidden="true" />
      <div className="min-w-0">
        <p className="font-medium text-fg">
          {counsel.blocked
            ? 'Refused in live mode: counsel has not cleared this'
            : counsel.counsel_cleared
              ? 'Counsel’s clearance is recorded'
              : counsel.live
                ? 'Live mode'
                : 'Test and simulator mode: allowed without counsel’s clearance'}
        </p>
        {counsel.warning ? <p className="mt-1 text-fg-muted">{counsel.warning}</p> : null}
      </div>
    </div>
  )
}

/** A refused write, said plainly (counsel_not_cleared carries counsel's warning as its detail). */
export function WriteProblem({ error }: { error: unknown }) {
  const p = error instanceof ProblemError ? error : null
  const title = p?.code === 'counsel_not_cleared' ? 'Refused: counsel has not cleared the card contingency for live use' : p?.status === 403 ? 'Your operator account cannot change switches' : 'The change was not made'
  return (
    <div role="alert" className="flex items-start gap-2.5 rounded-md border border-down/30 bg-down/6 px-3 py-2.5 text-sm">
      <TriangleAlert className="mt-0.5 size-4 shrink-0 text-down" aria-hidden="true" />
      <div className="min-w-0">
        <p className="font-medium text-fg">{title}</p>
        <p className="mt-0.5 break-words text-fg-muted">{p?.detail || describeError(error)}</p>
        {p && !p.isNetwork ? (
          <p className="mt-1 font-mono text-2xs text-fg-subtle">
            {p.status} {p.code}
          </p>
        ) : null}
      </div>
    </div>
  )
}
