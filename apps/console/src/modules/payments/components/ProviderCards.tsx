import { useState, type ReactNode } from 'react'
import { CircleCheck, CircleDashed, CircleX, ExternalLink, KeyRound, Link2, Link2Off, RefreshCw } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { ProblemError } from '@owletly/sdk'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { payments, paymentsKeys, type PaymentProvider, type PaymentSettings, type ProviderAccount } from '@owletly/sdk/modules/payments'
import { Badge, Button, Card, ConfirmDialog, Skeleton, Switch, Tooltip, cn, useToast } from '@owletly/ui'
import { ModeBadge, Mono } from './bits'
import { CredentialsDialog } from './CredentialsDialog'
import { NO_PERMISSION } from '../lib/access'
import { storedWallet, walletRows, type WalletProvider } from '../lib/credentials'
import { ACCOUNT_STATUS, accountErrorText, humanize, providerLabel, reasonText, stripeAccountGone, stripeNeedsReconnect } from '../lib/labels'
import { problemMessage } from '../lib/problem'
import { When } from '../lib/time'

/** Why a provider cannot take payments, naming the provider itself (a missing Nagad key is not a bKash one). */
export function providerReasonText(p: Pick<PaymentProvider, 'name' | 'reason'>): string | undefined {
  if (p.reason === 'credentials_missing') {
    const name = providerLabel(p.name)
    return (p.name as string) === 'sslcommerz' ? 'Add your SSLCommerz store ID and password to take payments.' : `Add your ${name} merchant credentials to take payments.`
  }
  return reasonText(p.reason)
}

/** "Ready to take payments" or the reason it is not, as a line with an icon (never colour alone). */
export function Readiness({ p }: { p: PaymentProvider }) {
  const ok = p.enabled && p.ready && !p.killed
  // a provider owletly's operators paused (kill switch, e.g. the Bangladesh contingency) is reported disabled too: say who paused it
  const why = p.killed
    ? (reasonText('provider_killed') ?? 'Paused by Owletly.')
    : !p.enabled
      ? 'Switched off: shoppers do not see it at checkout.'
      : (providerReasonText(p) ?? 'Not ready yet.')
  return (
    <p className={cn('flex items-start gap-2 text-sm', ok ? 'text-ok' : 'text-fg')}>
      {ok ? <CircleCheck className="mt-0.5 size-4 shrink-0" aria-hidden="true" /> : <CircleDashed className="mt-0.5 size-4 shrink-0 text-degraded" aria-hidden="true" />}
      <span>{ok ? 'Ready to take payments.' : why}</span>
    </p>
  )
}

function useToggle(p: PaymentProvider) {
  const qc = useQueryClient()
  const { toast } = useToast()
  return useOwletlyMutation((c, on: boolean) => (on ? payments.enableProvider(c, p.name) : payments.disableProvider(c, p.name)), {
    onSuccess: (res, on) => {
      qc.setQueryData(paymentsKeys.providers(), res)
      void qc.invalidateQueries({ queryKey: paymentsKeys.settings() })
      toast({ tone: 'ok', title: on ? `${providerLabel(p.name)} switched on` : `${providerLabel(p.name)} switched off`, description: on ? 'Shoppers can choose it at checkout once it is ready.' : 'Shoppers no longer see it at checkout. Payments already started still finish.' })
    },
    onError: (e) => toast({ tone: 'down', title: `Could not change ${providerLabel(p.name)}`, description: problemMessage(e) }),
  })
}

export function ProviderShell({ p, blurb, children, showDefault, badge }: { p: PaymentProvider; blurb: ReactNode; children: ReactNode; showDefault?: boolean; badge?: ReactNode }) {
  return (
    <Card className="overflow-hidden">
      <div className="flex flex-wrap items-start justify-between gap-3 px-5 pb-4 pt-5">
        <div className="min-w-0 max-w-xl">
          <h2 className="font-display text-xl font-semibold text-fg">{providerLabel(p.name)}</h2>
          <p className="mt-1 text-sm text-fg-muted">{blurb}</p>
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          {p.default && showDefault ? <Badge tone="accent">Default online provider</Badge> : null}
          {badge}
          <ModeBadge mode={p.mode} withHint />
        </div>
      </div>
      {children}
    </Card>
  )
}

const PAUSED_BY_OPS = 'Paused by Owletly’s operations team; your setting is kept and applies again when they resume it.'

export function EnableRow({ p, canManage, label }: { p: PaymentProvider; canManage: boolean; label: string }) {
  const toggle = useToggle(p)
  const id = `enable-${p.name}`
  return (
    <div className="flex items-center justify-between gap-4 border-t border-line px-5 py-3.5">
      <div className="min-w-0">
        <label htmlFor={id} className="text-sm font-medium text-fg">
          {label}
        </label>
        <Readiness p={p} />
      </div>
      <Tooltip content={!canManage ? NO_PERMISSION : p.killed ? PAUSED_BY_OPS : undefined}>
        <span tabIndex={canManage && !p.killed ? undefined : 0} className="inline-flex">
          <Switch id={id} checked={p.enabled} disabled={!canManage || toggle.isPending || p.killed} onCheckedChange={(on) => toggle.mutate(on)} />
        </span>
      </Tooltip>
    </div>
  )
}

// ── bKash and Nagad (both first-class in Bangladesh, founders 2026-12-02) ───────────────────────

const WALLET_TEXT: Record<WalletProvider, { blurb: string; enable: string; testEnv: string }> = {
  bkash: {
    blurb: 'Shoppers pay in the bKash app on your own bKash merchant account. The money settles to you from bKash; Owletly never holds it.',
    enable: 'Take bKash payments at checkout',
    testEnv: 'Test (bKash sandbox)',
  },
  nagad: {
    blurb: 'Shoppers pay in the Nagad app on your own Nagad merchant account. The money settles to you from Nagad; Owletly never holds it.',
    enable: 'Take Nagad payments at checkout',
    testEnv: 'Test (Nagad sandbox)',
  },
}

export function BkashCard(props: { p: PaymentProvider; settings: PaymentSettings | undefined; canManage: boolean; showDefault?: boolean }) {
  return <WalletCard {...props} provider="bkash" />
}

export function NagadCard(props: { p: PaymentProvider; settings: PaymentSettings | undefined; canManage: boolean; showDefault?: boolean }) {
  return <WalletCard {...props} provider="nagad" />
}

function WalletCard({
  p,
  settings,
  canManage,
  showDefault,
  provider,
}: {
  p: PaymentProvider
  settings: PaymentSettings | undefined
  canManage: boolean
  showDefault?: boolean
  provider: WalletProvider
}) {
  const [editing, setEditing] = useState(false)
  const stored = storedWallet(settings, provider)
  const rows = walletRows(provider, stored)
  const simulated = p.mode === 'simulator'
  const t = WALLET_TEXT[provider]
  const name = providerLabel(provider)
  const manualRefunds = p.refund_mode === 'manual' || provider === 'nagad'
  return (
    <ProviderShell p={p} showDefault={showDefault} blurb={t.blurb}>
      <EnableRow p={p} canManage={canManage} label={t.enable} />
      <section aria-labelledby={`${provider}-creds`} className="border-t border-line px-5 py-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h3 id={`${provider}-creds`} className="text-sm font-medium text-fg">
              Merchant credentials
            </h3>
            <p className="text-sm text-fg-muted">{credentialSummary(rows, stored?.complete)}</p>
          </div>
          <Tooltip content={canManage ? undefined : NO_PERMISSION}>
            <span tabIndex={canManage ? undefined : 0} className="inline-flex">
              <Button
                variant="secondary"
                size="sm"
                icon={<KeyRound />}
                disabled={!canManage || !settings}
                onClick={() => setEditing(true)}
                aria-label={`${stored?.complete ? 'Change' : 'Add'} ${name} credentials`}
              >
                {stored?.complete ? 'Change credentials' : 'Add credentials'}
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
              <dd className="text-fg">{stored?.mode === 'live' ? 'Live' : t.testEnv}</dd>
            </div>
          </dl>
        ) : (
          <Skeleton className="mt-3 h-16 w-full" />
        )}
        {simulated ? (
          <p className="mt-3 rounded-md bg-sunken px-3 py-2 text-sm text-fg-muted">
            Payments run on the Owletly simulator right now, so {name} works without credentials and no money moves. Add your merchant credentials before going
            live.
          </p>
        ) : null}
        {manualRefunds ? (
          <p className="mt-3 text-sm text-fg-muted">
            Refunds: {name} has no refund API. You refund in your {name} merchant panel, then confirm the refund in Owletly with {name}&rsquo;s transaction
            reference so your books and the order stay right.
          </p>
        ) : null}
      </section>
      <Capabilities p={p} />
      {settings ? <CredentialsDialog settings={settings} open={editing} onClose={() => setEditing(false)} provider={provider} /> : null}
    </ProviderShell>
  )
}

// ── Stripe ──────────────────────────────────────────────────────────────────────────────────────

function Flag({ on, label }: { on: boolean; label: string }) {
  const Icon = on ? CircleCheck : CircleX
  return (
    <Badge tone={on ? 'ok' : 'neutral'} icon={<Icon aria-hidden="true" />}>
      {label}: {on ? 'yes' : 'no'}
    </Badge>
  )
}

export function StripeCard({ p, canManage, timeZone, showDefault }: { p: PaymentProvider; canManage: boolean; timeZone: string; showDefault?: boolean }) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const [confirmDisconnect, setConfirmDisconnect] = useState(false)
  const account: ProviderAccount | undefined = p.account && p.account.status !== 'disabled' ? p.account : undefined
  // Stripe answered 404 for the stored account: a status pull (which records last_error not_found), or the onboarding
  // link Connect Stripe makes for it. The simulator-mode placeholder has no account id; its 404 means onboarding never
  // started. Both say what the card says: contact support (BUG-1003)
  const goneAtStripe = (e: unknown) => e instanceof ProblemError && e.code === 'not_found' && Boolean(p.account?.external_account_id)

  const connect = useOwletlyMutation((c) => payments.connectStripe(c), {
    onSuccess: (r) => window.location.assign(r.onboarding_url),
    // after Disconnect the card offers Connect Stripe, which reuses an account Stripe no longer finds (BUG-1003). The
    // server records the account as connecting again before Stripe refuses its onboarding link: the card is reloaded
    onError: (e) => {
      const gone = goneAtStripe(e)
      if (gone) void qc.invalidateQueries({ queryKey: paymentsKeys.providers() })
      toast({ tone: 'down', title: 'Could not open Stripe', description: gone ? accountErrorText('not_found') : problemMessage(e) })
    },
  })
  const refresh = useOwletlyMutation((c) => payments.stripeStatus(c), {
    onSuccess: (acc) => {
      void qc.invalidateQueries({ queryKey: paymentsKeys.providers() })
      toast({ tone: acc.charges_enabled ? 'ok' : 'info', title: 'Stripe status updated', description: stripeStatusLine(acc) })
    },
    onError: (e) => {
      // another environment's account: Stripe was not asked; the pull records why on the account (BUG-0493), and the
      // card then offers "Connect Stripe again" (BUG-1004). One Stripe no longer finds is recorded too (BUG-1003)
      if (e instanceof ProblemError && (e.code === 'account_other_environment' || goneAtStripe(e))) {
        void qc.invalidateQueries({ queryKey: paymentsKeys.providers() })
        toast({ tone: 'down', title: 'This Stripe account cannot be used here', description: accountErrorText(e.code) })
        return
      }
      toast({ tone: 'down', title: 'Could not reach Stripe', description: problemMessage(e) })
    },
  })
  // C-15 option 2: link the merchant's EXISTING Stripe account (Stripe Connect OAuth) instead of creating a new one
  const link = useOwletlyMutation((c) => payments.linkStripe(c), {
    onSuccess: (r) => window.location.assign(r.authorize_url),
    onError: (e) => toast({ tone: 'down', title: 'Could not open Stripe', description: problemMessage(e) }),
  })
  const disconnect = useOwletlyMutation((c) => payments.disconnectStripe(c), {
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: paymentsKeys.all })
      toast({ tone: 'ok', title: 'Stripe disconnected', description: 'Your Stripe account stays yours; Owletly no longer uses it for checkout.' })
    },
  })

  const platformMissing = p.reason === 'platform_not_configured'
  const setupDone = Boolean(account?.details_submitted)
  // an account Owletly never charges on (another environment's, or not the merchant's own) may be active with charges
  // on: Connect Stripe replaces it, so the card must offer it (BUG-1004: only Disconnect then Connect got out)
  const reconnect = Boolean(account) && stripeNeedsReconnect({ reason: p.reason, account })
  const ctaLabel = !account ? 'Connect Stripe' : reconnect ? 'Connect Stripe again' : setupDone ? 'Update details in Stripe' : 'Continue Stripe setup'
  // an account Stripe no longer finds: Connect Stripe would reuse it and its onboarding link fail the same way, so the
  // card offers no setup button and its text sends the merchant to support (BUG-1003)
  const gone = Boolean(account) && !reconnect && stripeAccountGone(account)
  const showCta = !gone && (reconnect || !account || !account.charges_enabled || account.requirements.length > 0)

  return (
    <ProviderShell
      p={p}
      showDefault={showDefault}
      blurb="Shoppers pay by card (Visa, Mastercard and the methods Stripe offers in your country) on Stripe's own secure page. Card numbers never reach Owletly, and the money goes to your own Stripe account."
    >
      <EnableRow p={p} canManage={canManage} label="Take card payments at checkout" />
      <section aria-labelledby="stripe-account" className="border-t border-line px-5 py-4">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="min-w-0">
            <h3 id="stripe-account" className="text-sm font-medium text-fg">
              Your Stripe account
            </h3>
            <p className="text-sm text-fg-muted">{account ? ACCOUNT_STATUS[account.status]?.label ?? humanize(account.status) : 'Not connected yet.'}</p>
          </div>
          <div className="flex flex-wrap gap-2">
            {account ? (
              <>
                <Tooltip content={canManage ? undefined : NO_PERMISSION}>
                  <span tabIndex={canManage ? undefined : 0} className="inline-flex">
                    <Button size="sm" variant="ghost" icon={<Link2Off />} disabled={!canManage} onClick={() => setConfirmDisconnect(true)}>
                      Disconnect
                    </Button>
                  </span>
                </Tooltip>
                <Button size="sm" variant="secondary" icon={<RefreshCw />} loading={refresh.isPending} onClick={() => refresh.mutate()}>
                  Refresh status
                </Button>
              </>
            ) : null}
            {!account && !platformMissing ? (
              <Tooltip content={!canManage ? NO_PERMISSION : undefined}>
                <span tabIndex={!canManage ? 0 : undefined} className="inline-flex">
                  <Button size="sm" variant="secondary" icon={<Link2 />} iconEnd={<ExternalLink />} loading={link.isPending} disabled={!canManage} onClick={() => link.mutate()}>
                    Link an existing account
                  </Button>
                </span>
              </Tooltip>
            ) : null}
            {showCta ? (
              <Tooltip content={!canManage ? NO_PERMISSION : platformMissing ? reasonText(p.reason) : undefined}>
                <span tabIndex={!canManage || platformMissing ? 0 : undefined} className="inline-flex">
                  <Button
                    size="sm"
                    variant={account ? 'primary' : 'accent'}
                    iconEnd={<ExternalLink />}
                    loading={connect.isPending}
                    disabled={!canManage || platformMissing}
                    onClick={() => connect.mutate()}
                  >
                    {ctaLabel}
                  </Button>
                </span>
              </Tooltip>
            ) : null}
          </div>
        </div>

        {account ? (
          <>
            <div className="mt-3 flex flex-wrap gap-1.5" aria-label="Stripe account checks">
              <Flag on={account.charges_enabled} label="Charges" />
              <Flag on={account.details_submitted} label="Details submitted" />
              <Flag on={account.payouts_enabled} label="Payouts" />
            </div>
            <dl className="mt-3 grid gap-x-8 gap-y-2 text-sm sm:grid-cols-2">
              {account.external_account_id ? <Row label="Account">{<Mono className="text-fg">{account.external_account_id}</Mono>}</Row> : null}
              {account.country ? <Row label="Country">{account.country}</Row> : null}
              {account.default_currency ? <Row label="Payout currency">{account.default_currency.toUpperCase()}</Row> : null}
              {account.connected_at ? (
                <Row label="Connected">
                  <When value={account.connected_at} timeZone={timeZone} format="date" />
                </Row>
              ) : null}
              {account.last_synced_at ? (
                <Row label="Checked with Stripe">
                  <When value={account.last_synced_at} timeZone={timeZone} format="relative" />
                </Row>
              ) : null}
            </dl>
            {account.requirements.length ? (
              <div className="mt-3 rounded-md border border-degraded/30 bg-degraded/6 px-3 py-2 text-sm">
                <p className="font-medium text-fg">Stripe still needs:</p>
                <ul className="mt-1 list-disc pl-5 text-fg-muted">
                  {account.requirements.slice(0, 8).map((r) => (
                    <li key={r}>{requirementText(r)}</li>
                  ))}
                </ul>
              </div>
            ) : null}
            {account.last_error ? <p className="mt-2 text-sm text-down">{accountErrorText(account.last_error)}</p> : null}
          </>
        ) : (
          <p className="mt-3 text-sm text-fg-muted">
            {platformMissing
              ? 'Card payments are not available on Owletly in your country yet. Nothing to do on your side.'
              : 'Connect Stripe creates your own Stripe account (business details and a bank account for payouts). Already sell with Stripe? Link that account instead: it stays yours, and Stripe, not Owletly, pays it out.'}
          </p>
        )}
      </section>
      <Capabilities p={p} />
      <ConfirmDialog
        open={confirmDisconnect}
        onClose={() => setConfirmDisconnect(false)}
        title="Disconnect Stripe?"
        description="Shoppers can no longer pay by card at checkout. Payments already made stay in your Stripe account, and you can connect again later."
        confirmLabel="Disconnect Stripe"
        tone="danger"
        onConfirm={async () => {
          try {
            await disconnect.mutateAsync()
          } catch (e) {
            throw new Error(problemMessage(e), { cause: e })
          }
        }}
      />
    </ProviderShell>
  )
}

const COUNT_WORD = ['none', 'one', 'both', 'all three', 'all four', 'all five']

/** "All four are saved." / "None saved yet." / "2 of 4 still missing." */
export function credentialSummary(rows: { masked: string | null }[], complete: boolean | undefined): string {
  const missing = rows.filter((r) => !r.masked).length
  if (complete || missing === 0) {
    const w = COUNT_WORD[rows.length] ?? `all ${rows.length}`
    return `${w.charAt(0).toUpperCase()}${w.slice(1)} are saved.`
  }
  if (missing === rows.length) return 'None saved yet.'
  return `${missing} of ${rows.length} still missing.`
}

function Row({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex items-baseline justify-between gap-3">
      <dt className="text-fg-subtle">{label}</dt>
      <dd className="min-w-0 text-right text-fg">{children}</dd>
    </div>
  )
}

/** "individual.verification.document" → "Individual verification document". */
export function requirementText(r: string): string {
  return humanize(r.replace(/\./g, ' '))
}

export function stripeStatusLine(acc: ProviderAccount): string {
  if (acc.charges_enabled) return 'Card payments are switched on for your Stripe account.'
  if (!acc.details_submitted) return 'Stripe is waiting for your business details. Continue the Stripe setup.'
  if (acc.requirements.length) return 'Stripe needs a few more details before card payments can start.'
  return 'Stripe is reviewing your account. This usually takes a few minutes.'
}

export function Capabilities({ p }: { p: PaymentProvider }) {
  const c = p.capabilities
  if (!c) return null
  const items = [
    c.refund_partial ? 'Full and partial refunds' : 'Full refunds only',
    c.settlements ? 'Settlement reports in Owletly' : `Settlement reports in your ${providerLabel(p.name)} portal`,
    c.signed_webhooks ? 'Signed notifications' : 'Every notice double-checked with the provider',
  ]
  if (c.currencies?.length) items.push(`Currencies: ${c.currencies.join(', ')}`)
  return (
    <ul className="flex flex-wrap gap-x-5 gap-y-1 border-t border-line bg-surface-2/50 px-5 py-3 text-xs text-fg-muted">
      {items.map((t) => (
        <li key={t}>{t}</li>
      ))}
    </ul>
  )
}
