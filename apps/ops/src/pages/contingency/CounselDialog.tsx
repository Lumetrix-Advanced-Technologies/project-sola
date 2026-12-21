import { useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import type { ContingencyCounsel } from '@owletly/sdk/modules/ops'
import { ops } from '@owletly/sdk/modules/ops'
import { useOwletlyClient } from '@owletly/sdk/react'
import { Button, Dialog, Field, Input, Textarea, useToast } from '@owletly/ui'
import { WriteProblem } from './SwitchDialog'

const SETTING = 'bd_card_contingency_counsel_cleared'

/**
 * Record (or withdraw) counsel's clearance of the subscription-side card contingency: billing's global setting
 * `bd_card_contingency_counsel_cleared`, written through the audited settings endpoint. Turning it on needs a reason that
 * names counsel's written advice (the server refuses one without it); the operator also types `cleared` / `withdrawn`.
 */
export function CounselDialog({ counsel, onClose }: { counsel: ContingencyCounsel; onClose: () => void }) {
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const { toast } = useToast()
  const clearing = !counsel.counsel_cleared
  const word = clearing ? 'cleared' : 'withdrawn'
  const [reason, setReason] = useState('')
  const [typed, setTyped] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const ready = reason.trim().length >= (clearing ? 15 : 5) && typed.trim() === word && !busy

  async function save() {
    if (!ready) return
    setBusy(true)
    setError(null)
    try {
      await ops.patchSettings(client, 'billing', { values: { [SETTING]: clearing }, reason: reason.trim() })
      await qc.invalidateQueries({ queryKey: ['ops', 'payments', 'contingency'] })
      void qc.invalidateQueries({ queryKey: ['ops', 'modules', 'billing', 'settings'] })
      void qc.invalidateQueries({ queryKey: ['ops', 'audit'] })
      toast({ tone: 'ok', title: clearing ? 'Counsel’s clearance recorded' : 'Counsel’s clearance withdrawn', description: 'Recorded in the audit log with your reason.' })
      onClose()
    } catch (e) {
      setError(e)
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog
      open
      size="md"
      onClose={() => !busy && onClose()}
      title={clearing ? 'Record counsel’s clearance' : 'Withdraw counsel’s clearance'}
      description={
        clearing
          ? 'Only with counsel’s written advice in hand. In live mode it lets operators switch on the card for owletly subscriptions in Bangladesh.'
          : 'In live mode the card for owletly subscriptions in Bangladesh is then refused again. Running card subscriptions continue.'
      }
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={busy}>
            Cancel
          </Button>
          <Button variant={clearing ? 'primary' : 'danger'} loading={busy} disabled={!ready} onClick={() => void save()}>
            {clearing ? 'Record clearance' : 'Withdraw clearance'}
          </Button>
        </>
      }
    >
      <form
        className="flex flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault()
          void save()
        }}
      >
        {counsel.warning ? <p className="rounded-md bg-surface-2/70 px-3 py-2.5 text-sm text-fg-muted">{counsel.warning}</p> : null}
        <p className="font-mono text-2xs text-fg-subtle">{counsel.setting}</p>
        <Field
          label="Reason"
          required
          help={clearing ? 'Name counsel’s written advice: who, the date and the reference. At least 15 characters.' : 'Why the clearance no longer stands.'}
        >
          <Textarea rows={3} maxLength={500} value={reason} onChange={(e) => setReason(e.target.value)} placeholder={clearing ? 'Written advice of [firm], 12 Jan 2027, ref. OWLETLY-BB-04' : ''} />
        </Field>
        <Field label={<>Type <span className="font-mono">{word}</span> to confirm</>} required>
          <Input value={typed} onChange={(e) => setTyped(e.target.value)} autoComplete="off" spellCheck={false} />
        </Field>
        {error ? <WriteProblem error={error} /> : null}
        <button type="submit" hidden />
      </form>
    </Dialog>
  )
}
