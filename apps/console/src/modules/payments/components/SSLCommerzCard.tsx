import { useState } from 'react'
import { KeyRound } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { payments, paymentsKeys, type PaymentProvider, type PaymentSettings, type PaymentSettingsPatch } from '@owletly/sdk/modules/payments'
import { Badge, Button, Dialog, Field, Input, Select, Skeleton, Tooltip, useToast } from '@owletly/ui'
import { Mono } from './bits'
import { Capabilities, EnableRow, ProviderShell, credentialSummary } from './ProviderCards'
import { ShopSetupNotice } from '../../checkout/components/ShopSetupNotice'
import { NO_PERMISSION } from '../lib/access'
import { CHANNEL_TEXT, SSLCOMMERZ_FIELDS, sslcommerzPatch, sslcommerzRows, storedSSLCommerz, type SSLCommerzChannels } from '../lib/credentials'
import { ProblemNotice, fieldError } from '../lib/problem'

/**
 * SSLCommerz: card payments for Bangladeshi shops (the card contingency, founders 2026-12-03, D-585 / D-586). Listed only
 * while owletly's operators have it switched on for the workspace; the server says so (`available`). The shop applies to
 * SSLCommerz itself and connects ITS OWN store: shoppers pay the shop on SSLCommerz's secure page, SSLCommerz settles to
 * the shop's bank account, and owletly only opens the page, checks the result with SSLCommerz and keeps the records. Card
 * numbers never reach owletly. The store password is write-only (masked on every read); the base URL is operator-only.
 */
export function SSLCommerzCard({ p, settings, canManage, showDefault }: { p: PaymentProvider; settings: PaymentSettings | undefined; canManage: boolean; showDefault?: boolean }) {
  const [editing, setEditing] = useState(false)
  const stored = storedSSLCommerz(settings)
  const rows = sslcommerzRows(stored)
  const simulated = p.mode === 'simulator'
  const channels = (stored?.channels ?? 'auto') as SSLCommerzChannels
  return (
    <ProviderShell
      p={p}
      showDefault={showDefault}
      badge={<Badge tone="info">Cards in Bangladesh</Badge>}
      blurb={
        <>
          Shoppers pay you by Visa or Mastercard on SSLCommerz&rsquo;s secure page, into your own SSLCommerz store. SSLCommerz settles the money to your bank account under
          your agreement with them; Owletly opens the page, checks every payment with SSLCommerz and keeps your records, and never holds the money.
          <span lang="bn" className="mt-1.5 block font-bengali text-[15px] leading-[1.6] text-fg-muted">
            শপাররা SSLCommerz-এর নিরাপদ পেজে ভিসা বা মাস্টারকার্ডে সরাসরি আপনাকে পেমেন্ট করবেন; টাকা যায় আপনার নিজের SSLCommerz স্টোরে।
          </span>
        </>
      }
    >
      <EnableRow p={p} canManage={canManage} label="Take card payments at checkout" />
      <section aria-labelledby="sslcommerz-store" className="border-t border-line px-5 py-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h3 id="sslcommerz-store" className="text-sm font-medium text-fg">
              Your SSLCommerz store
            </h3>
            <p className="text-sm text-fg-muted">{credentialSummary(rows, stored?.complete)}</p>
          </div>
          <Tooltip content={canManage ? undefined : NO_PERMISSION}>
            <span tabIndex={canManage ? undefined : 0} className="inline-flex">
              <Button
                variant="secondary"
                size="sm"
                icon={<KeyRound />}
                disabled={!canManage || !settings || stored?.available === false}
                onClick={() => setEditing(true)}
                aria-label={`${stored?.complete ? 'Change' : 'Connect'} your SSLCommerz store`}
              >
                {stored?.complete ? 'Change store details' : 'Connect your store'}
              </Button>
            </span>
          </Tooltip>
        </div>
        {settings ? (
          <dl className="mt-3 grid gap-x-8 gap-y-2 text-sm sm:grid-cols-2">
            {rows.map((r) => (
              <div key={r.key} className="flex items-baseline justify-between gap-3 border-b border-line/70 pb-2 sm:border-0 sm:pb-0">
                <dt className="text-fg-subtle">{r.label}</dt>
                <dd className="min-w-0 truncate">{r.masked ? <Mono className="text-fg">{r.masked}</Mono> : <span className="text-fg-faint">Not set</span>}</dd>
              </div>
            ))}
            <div className="flex items-baseline justify-between gap-3">
              <dt className="text-fg-subtle">Environment</dt>
              <dd className="text-fg">{stored?.mode === 'live' ? 'Live' : 'Test (SSLCommerz sandbox)'}</dd>
            </div>
            <div className="flex items-baseline justify-between gap-3">
              <dt className="text-fg-subtle">On SSLCommerz&rsquo;s page</dt>
              <dd className="text-fg">{CHANNEL_TEXT[channels]?.label ?? channels}</dd>
            </div>
          </dl>
        ) : (
          <Skeleton className="mt-3 h-16 w-full" />
        )}
        {simulated ? (
          <p className="mt-3 rounded-md bg-sunken px-3 py-2 text-sm text-fg-muted">
            Payments run on the Owletly simulator right now, so SSLCommerz works without a store and no money moves. Connect your store before going live.
          </p>
        ) : null}
        {/* SSLCommerz's website review: the card is offered on the checkout pages only once they carry the shop's details
            and policies (BUG-0600) */}
        <ShopSetupNotice className="mt-3" />
        <details className="mt-3 text-sm text-fg-muted">
          <summary className="cursor-pointer rounded-sm text-fg outline-none focus-visible:ring-2 focus-visible:ring-focus">Getting your own SSLCommerz store</summary>
          <ul className="mt-2 flex list-disc flex-col gap-1 pl-5">
            <li>Apply to SSLCommerz for a merchant store in your business&rsquo;s name (trade licence and NID). Their fees and approval are between you and SSLCommerz.</li>
            <li>Sandbox details for testing are free from SSLCommerz&rsquo;s developer site; use them with the Test environment.</li>
            <li>Refunds go back through SSLCommerz from here; they show as pending until SSLCommerz confirms them (usually 5 to 7 working days).</li>
            <li>Chargebacks and payouts are handled in your SSLCommerz merchant panel.</li>
          </ul>
        </details>
      </section>
      <Capabilities p={p} />
      {settings && editing ? <SSLCommerzDialog settings={settings} onClose={() => setEditing(false)} /> : null}
    </ProviderShell>
  )
}

/** The store ID, password, environment and page channels of the shop's own SSLCommerz store (write-only secrets). */
function SSLCommerzDialog({ settings, onClose }: { settings: PaymentSettings; onClose: () => void }) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const stored = storedSSLCommerz(settings)
  const [draft, setDraft] = useState({ store_id: '', store_passwd: '' })
  const [mode, setMode] = useState<'test' | 'live'>(stored?.mode ?? 'test')
  const [channels, setChannels] = useState<SSLCommerzChannels>((stored?.channels ?? 'auto') as SSLCommerzChannels)
  const patch = sslcommerzPatch(draft, mode, channels, stored)

  const save = useOwletlyMutation((c, body: PaymentSettingsPatch) => payments.updateSettings(c, body), {
    onSuccess: (next) => {
      qc.setQueryData(paymentsKeys.settings(), next)
      void qc.invalidateQueries({ queryKey: paymentsKeys.providers() })
      toast({
        tone: 'ok',
        title: 'SSLCommerz store saved',
        description: next.credentials.sslcommerz?.complete ? 'Store ID and password are set.' : 'Card payments need both the store ID and the password.',
      })
      onClose()
    },
  })

  return (
    <Dialog
      open
      onClose={() => !save.isPending && onClose()}
      title="Your SSLCommerz store"
      description="From your SSLCommerz store approval. Leave a box empty to keep what is saved."
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={save.isPending}>
            Cancel
          </Button>
          <Button variant="primary" loading={save.isPending} disabled={!patch} onClick={() => patch && save.mutate(patch)}>
            Save store details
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
        {SSLCOMMERZ_FIELDS.map((f) => {
          const current = stored?.[f.key as 'store_id' | 'store_passwd']
          const saved = typeof current === 'string' && current ? current : ''
          return (
            <Field key={f.key} label={f.label} help={saved ? `Saved: ${saved}` : f.help} error={fieldError(save.error, `credentials.sslcommerz.${f.key}`)}>
              <Input
                type={f.secret ? 'password' : 'text'}
                autoComplete={f.secret ? 'new-password' : 'off'}
                spellCheck={false}
                placeholder={saved ? 'Keep saved value' : ''}
                value={draft[f.key as 'store_id' | 'store_passwd']}
                onChange={(e) => setDraft((d) => ({ ...d, [f.key]: e.target.value }))}
              />
            </Field>
          )
        })}
        <Field label="SSLCommerz environment" help="Use sandbox details with Test. Live payments are switched on by Owletly after the go-live checks.">
          <Select
            value={mode}
            onChange={(e) => setMode(e.target.value as 'test' | 'live')}
            options={[
              { value: 'test', label: 'Test (SSLCommerz sandbox)' },
              { value: 'live', label: 'Live' },
            ]}
          />
        </Field>
        <Field label="What shoppers see on SSLCommerz’s page" help={CHANNEL_TEXT[channels].help}>
          <Select
            value={channels}
            onChange={(e) => setChannels(e.target.value as SSLCommerzChannels)}
            options={(Object.keys(CHANNEL_TEXT) as SSLCommerzChannels[]).map((c) => ({ value: c, label: CHANNEL_TEXT[c].label }))}
          />
        </Field>
        {save.error ? <ProblemNotice error={save.error} compact /> : null}
        <button type="submit" hidden />
      </form>
    </Dialog>
  )
}
