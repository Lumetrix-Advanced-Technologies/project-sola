import { useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { useSolaMutation } from '@sola/sdk/react'
import { payments, paymentsKeys, type PaymentSettings, type PaymentSettingsPatch } from '@sola/sdk/modules/payments'
import { Button, Dialog, Field, Input, Select, useToast } from '@sola/ui'
import { bkashPatch, type BkashDraft } from '../lib/credentials'
import { ProblemNotice, fieldError } from '../lib/problem'

const FIELDS: { key: keyof Omit<BkashDraft, 'mode'>; label: string; secret: boolean; help?: string }[] = [
  { key: 'app_key', label: 'App key', secret: false },
  { key: 'app_secret', label: 'App secret', secret: true },
  { key: 'username', label: 'Username', secret: false },
  { key: 'password', label: 'Password', secret: true },
]

/**
 * The merchant's own bKash tokenized-checkout credentials. Write-only: the server answers with masked values
 * ("••••••••1234"), an empty box keeps what is stored, and nothing typed here is ever shown again.
 */
export function CredentialsDialog({ settings, open, onClose }: { settings: PaymentSettings; open: boolean; onClose: () => void }) {
  return open ? <CredentialsForm settings={settings} onClose={onClose} /> : null
}

function CredentialsForm({ settings, onClose }: { settings: PaymentSettings; onClose: () => void }) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const stored = settings.credentials.bkash
  const [draft, setDraft] = useState<BkashDraft>({ app_key: '', app_secret: '', username: '', password: '', mode: stored.mode })
  const patch = bkashPatch(draft, stored)

  const save = useSolaMutation((c, p: PaymentSettingsPatch) => payments.updateSettings(c, p), {
    onSuccess: (next) => {
      qc.setQueryData(paymentsKeys.settings(), next)
      void qc.invalidateQueries({ queryKey: paymentsKeys.providers() })
      toast({
        tone: 'ok',
        title: 'bKash credentials saved',
        description: next.credentials.bkash.complete ? 'All four are set.' : 'Some are still missing: bKash payments need all four.',
      })
      onClose()
    },
  })

  return (
    <Dialog
      open
      onClose={() => !save.isPending && onClose()}
      title="bKash merchant credentials"
      description="From your bKash merchant portal (tokenized checkout). Leave a box empty to keep what is saved."
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={save.isPending}>
            Cancel
          </Button>
          <Button variant="primary" loading={save.isPending} disabled={!patch} onClick={() => patch && save.mutate(patch)}>
            Save credentials
          </Button>
        </>
      }
    >
      <form
        className="flex flex-col gap-4"
        autoComplete="off"
        onSubmit={(e) => {
          e.preventDefault()
          if (patch) save.mutate(patch)
        }}
      >
        {FIELDS.map((f) => {
          const current = stored[f.key]
          return (
            <Field
              key={f.key}
              label={f.label}
              help={current ? `Saved: ${current}` : 'Not set yet.'}
              error={fieldError(save.error, `credentials.bkash.${f.key}`)}
            >
              <Input
                type={f.secret ? 'password' : 'text'}
                autoComplete={f.secret ? 'new-password' : 'off'}
                spellCheck={false}
                placeholder={current ? 'Keep saved value' : ''}
                value={draft[f.key]}
                onChange={(e) => setDraft((d) => ({ ...d, [f.key]: e.target.value }))}
              />
            </Field>
          )
        })}
        <Field label="bKash environment" help="Use sandbox credentials with Test. Live payments are switched on by Sola after the go-live checks.">
          <Select
            value={draft.mode}
            onChange={(e) => setDraft((d) => ({ ...d, mode: e.target.value as 'test' | 'live' }))}
            options={[
              { value: 'test', label: 'Test (bKash sandbox)' },
              { value: 'live', label: 'Live' },
            ]}
          />
        </Field>
        {save.error ? <ProblemNotice error={save.error} compact /> : null}
        <button type="submit" hidden />
      </form>
    </Dialog>
  )
}
