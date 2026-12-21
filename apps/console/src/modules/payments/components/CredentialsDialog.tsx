import { useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { payments, paymentsKeys, type PaymentSettings, type PaymentSettingsPatch } from '@owletly/sdk/modules/payments'
import { Button, Dialog, Field, Input, Select, Textarea, useToast } from '@owletly/ui'
import { WALLET_FIELDS, bkashAPIText, ipnStatusText, ipnTopicError, storedWallet, walletPatch, withIPNTopic, type WalletProvider } from '../lib/credentials'
import { ProblemNotice, fieldError } from '../lib/problem'

const TEXT: Record<WalletProvider, { title: string; description: string; env: string; testEnv: string; saved: string }> = {
  bkash: {
    title: 'bKash merchant credentials',
    description: 'From your bKash merchant portal (tokenized checkout). Leave a box empty to keep what is saved.',
    env: 'bKash environment',
    testEnv: 'Test (bKash sandbox)',
    saved: 'bKash credentials saved',
  },
  nagad: {
    title: 'Nagad merchant credentials',
    description: 'From your Nagad merchant account (online payment gateway). Leave a box empty to keep what is saved.',
    env: 'Nagad environment',
    testEnv: 'Test (Nagad sandbox)',
    saved: 'Nagad credentials saved',
  },
}

/**
 * The merchant's own wallet credentials (bKash tokenized checkout or Nagad's gateway). Write-only: the server answers
 * with masked values ("••••••••1234"), an empty box keeps what is stored, and nothing typed here is ever shown again.
 */
export function CredentialsDialog({
  settings,
  open,
  onClose,
  provider = 'bkash',
}: {
  settings: PaymentSettings
  open: boolean
  onClose: () => void
  provider?: WalletProvider
}) {
  return open ? <CredentialsForm settings={settings} onClose={onClose} provider={provider} /> : null
}

function CredentialsForm({ settings, onClose, provider }: { settings: PaymentSettings; onClose: () => void; provider: WalletProvider }) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const stored = storedWallet(settings, provider)
  const fields = WALLET_FIELDS[provider]
  const t = TEXT[provider]
  const [draft, setDraft] = useState<Record<string, string>>(() => Object.fromEntries(fields.map((f) => [f.key, ''])))
  const [mode, setMode] = useState<'test' | 'live'>(stored?.mode ?? 'test')
  // bKash only: the API in use (an operator setting) and the IPN topic (BUG-0501)
  const bkash = provider === 'bkash' ? settings.credentials.bkash : undefined
  const [ipnTopic, setIPNTopic] = useState(bkash?.ipn_topic_arn ?? '')
  const topicError = bkash ? ipnTopicError(ipnTopic) : null
  const base = walletPatch(provider, draft, mode, stored)
  const patch = topicError ? null : bkash ? withIPNTopic(base, ipnTopic, bkash) : base
  const api = bkash ? bkashAPIText(bkash) : null
  const ipn = bkash ? ipnStatusText(bkash) : null

  const save = useOwletlyMutation((c, p: PaymentSettingsPatch) => payments.updateSettings(c, p), {
    onSuccess: (next) => {
      qc.setQueryData(paymentsKeys.settings(), next)
      void qc.invalidateQueries({ queryKey: paymentsKeys.providers() })
      const complete = storedWallet(next, provider)?.complete
      toast({
        tone: 'ok',
        title: t.saved,
        description: complete ? `All ${fields.length} are set.` : `Some are still missing: ${provider === 'nagad' ? 'Nagad' : 'bKash'} payments need all ${fields.length}.`,
      })
      onClose()
    },
  })

  return (
    <Dialog
      open
      onClose={() => !save.isPending && onClose()}
      title={t.title}
      description={t.description}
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
        {fields.map((f) => {
          const current = stored?.[f.key]
          const saved = typeof current === 'string' && current ? current : ''
          return (
            <Field
              key={f.key}
              label={f.label}
              help={saved ? `Saved: ${saved}` : (f.help ?? 'Not set yet.')}
              error={fieldError(save.error, `credentials.${provider}.${f.key}`)}
            >
              {f.multiline && !f.secret ? (
                <Textarea
                  rows={3}
                  spellCheck={false}
                  className="font-mono text-xs"
                  placeholder={saved ? 'Keep saved value' : ''}
                  value={draft[f.key] ?? ''}
                  onChange={(e) => setDraft((d) => ({ ...d, [f.key]: e.target.value }))}
                />
              ) : (
                <Input
                  type={f.secret ? 'password' : 'text'}
                  autoComplete={f.secret ? 'new-password' : 'off'}
                  spellCheck={false}
                  placeholder={saved ? 'Keep saved value' : ''}
                  value={draft[f.key] ?? ''}
                  onChange={(e) => setDraft((d) => ({ ...d, [f.key]: e.target.value }))}
                />
              )}
            </Field>
          )
        })}
        <Field label={t.env} help="Use sandbox credentials with Test. Live payments are switched on by Owletly after the go-live checks.">
          <Select
            value={mode}
            onChange={(e) => setMode(e.target.value as 'test' | 'live')}
            options={[
              { value: 'test', label: t.testEnv },
              { value: 'live', label: 'Live' },
            ]}
          />
        </Field>
        {bkash ? (
          <Field
            label="Instant Payment Notification topic (optional)"
            help={
              topicError ??
              (bkash.ipn_url
                ? `The AWS SNS topic bKash gives you when it sets up IPN for your wallet. Give bKash this listener URL: ${bkash.ipn_url}`
                : 'The AWS SNS topic bKash gives you when it sets up IPN for your wallet. Leave it empty to keep IPN off.')
            }
            error={topicError ?? fieldError(save.error, 'credentials.bkash.ipn_topic_arn')}
          >
            <Input
              type="text"
              spellCheck={false}
              className="font-mono text-xs"
              placeholder="arn:aws:sns:ap-southeast-1:…"
              value={ipnTopic}
              onChange={(e) => setIPNTopic(e.target.value)}
            />
          </Field>
        ) : null}
        {ipn ? (
          <p role="status" className={`text-xs ${ipn.tone === 'ok' ? 'text-ok' : ipn.tone === 'warn' ? 'text-degraded' : 'text-fg-muted'}`}>
            {ipn.text}
          </p>
        ) : null}
        {api ? (
          <p className="text-xs text-fg-muted">
            {api.label} (set by Owletly).{api.note ? ` ${api.note}` : ''}
          </p>
        ) : null}
        {save.error ? <ProblemNotice error={save.error} compact /> : null}
        <button type="submit" hidden />
      </form>
    </Dialog>
  )
}
