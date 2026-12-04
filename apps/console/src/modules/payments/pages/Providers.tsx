import { useEffect, useRef, useState } from 'react'
import { useSearchParams } from 'react-router'
import { Banknote, Info } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { payments, paymentsKeys, type PaymentSettings, type PaymentSettingsPatch } from '@owletly/sdk/modules/payments'
import { Badge, Button, Card, CardBody, CardHeader, Field, Input, Skeleton, useToast } from '@owletly/ui'
import { PaymentsPage } from '../components/PaymentsPage'
import { BkashCard, NagadCard, StripeCard, stripeStatusLine } from '../components/ProviderCards'
import { SSLCommerzCard } from '../components/SSLCommerzCard'
import { PAYMENTS_PERM, useWorkspace } from '../lib/access'
import { ProblemNotice, fieldError, problemMessage } from '../lib/problem'
import { availableProviders, usePaymentSettings, useProviders } from '../lib/queries'

/**
 * The payment providers the workspace's COUNTRY PACK offers, and nothing else: Bangladesh sees bKash and Nagad (both
 * first-class and on by default, with cash on delivery as the default method) — plus SSLCommerz for cards while owletly's
 * operators have the Bangladesh card contingency on (D-585 / D-586) — every other country sees Stripe. Every provider
 * pays into the shop's own account. Handles the return from Stripe onboarding
 * (`?stripe=return` / `?stripe=refresh`, set by the server's connect_return_url).
 */
export function Component() {
  const ws = useWorkspace()
  const providers = useProviders()
  const settings = usePaymentSettings()
  const offered = availableProviders(providers.data?.data)
  const canManage = ws.can(PAYMENTS_PERM.manage)
  const returnNotice = useStripeReturn()

  return (
    <PaymentsPage title="Providers" description="Where shoppers' online payments go. Each provider pays into your own account.">
      {returnNotice}
      {providers.error ? <ProblemNotice error={providers.error} onRetry={() => void providers.refetch()} /> : null}

      {ws.pack?.cash_on_delivery ? (
        <div className="flex items-start gap-3 rounded-lg border border-line bg-surface px-5 py-4">
          <Banknote className="mt-0.5 size-5 shrink-0 text-fg-subtle" aria-hidden="true" strokeWidth={1.75} />
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-2">
              <h2 className="text-sm font-medium text-fg">Cash on delivery</h2>
              {ws.pack.default_checkout_method === 'cod' ? <Badge tone="accent">Default at checkout</Badge> : null}
            </div>
            <p className="text-sm text-fg-muted">Always on. The courier collects the money; nothing to set up here.</p>
          </div>
        </div>
      ) : null}

      {providers.isPending ? (
        <>
          <Skeleton className="h-64 w-full" />
        </>
      ) : (
        offered.map((p) =>
          p.name === 'bkash' ? (
            <BkashCard key={p.name} p={p} settings={settings.data} canManage={canManage} showDefault={offered.length > 1} />
          ) : (p.name as string) === 'nagad' ? (
            <NagadCard key={p.name} p={p} settings={settings.data} canManage={canManage} showDefault={offered.length > 1} />
          ) : p.name === 'stripe' ? (
            <StripeCard key={p.name} p={p} canManage={canManage} timeZone={ws.timeZone} showDefault={offered.length > 1} />
          ) : (p.name as string) === 'sslcommerz' ? (
            <SSLCommerzCard key={p.name} p={p} settings={settings.data} canManage={canManage} showDefault={offered.length > 1} />
          ) : null,
        )
      )}

      {!providers.isPending && offered.length === 0 && !providers.error ? (
        <p className="rounded-lg border border-line bg-surface px-5 py-4 text-sm text-fg-muted">No online payment provider is offered in your country yet.</p>
      ) : null}

      {ws.pack ? (
        <PackNote
          cards={ws.pack.cards_at_checkout || offered.some((p) => (p.name as string) === 'sslcommerz')}
          cod={ws.pack.cash_on_delivery}
          name={ws.pack.name}
        />
      ) : null}

      {settings.data ? <CheckoutSettings settings={settings.data} canManage={canManage} businessName={ws.me?.tenant?.name} /> : null}
    </PaymentsPage>
  )
}

function PackNote({ cards, cod, name }: { cards: boolean; cod: boolean; name: string }) {
  return (
    <p className="flex items-start gap-2 text-sm text-fg-subtle">
      <Info className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
      <span>
        Providers follow your workspace&rsquo;s country ({name}).
        {cod && !cards ? ' Card payments are not offered to shoppers in Bangladesh yet: cash on delivery, bKash and Nagad cover them.' : ''}
      </span>
    </p>
  )
}

/** After Stripe onboarding: refresh the account once and say where it stands; offer a new link when it expired. */
function useStripeReturn() {
  const [search, setSearch] = useSearchParams()
  const marker = search.get('stripe')
  const qc = useQueryClient()
  const { toast } = useToast()
  const handled = useRef(false)
  // the refresh_url means the onboarding link expired: offer a fresh one (read once on arrival)
  const [expired] = useState(() => marker === 'refresh')
  const status = useOwletlyMutation((c) => payments.stripeStatus(c), {
    onSuccess: (acc) => {
      void qc.invalidateQueries({ queryKey: paymentsKeys.providers() })
      toast({ tone: acc.charges_enabled ? 'ok' : 'info', title: 'Back from Stripe', description: stripeStatusLine(acc) })
    },
    onError: (e) => toast({ tone: 'down', title: 'Could not check your Stripe account', description: problemMessage(e) }),
  })
  const connect = useOwletlyMutation((c) => payments.connectStripe(c), {
    onSuccess: (r) => window.location.assign(r.onboarding_url),
    onError: (e) => toast({ tone: 'down', title: 'Could not open Stripe', description: problemMessage(e) }),
  })
  useEffect(() => {
    if (!marker || handled.current) return
    handled.current = true
    if (marker === 'return') status.mutate()
    const next = new URLSearchParams(search)
    next.delete('stripe')
    setSearch(next, { replace: true })
  }, [marker]) // eslint-disable-line react-hooks/exhaustive-deps

  if (!expired) return null
  return (
    <div role="status" className="flex flex-wrap items-center gap-3 rounded-lg border border-info/30 bg-info/6 px-4 py-3 text-sm">
      <p className="min-w-0 flex-1 text-fg">The Stripe setup link expired before you finished. Open a fresh one to carry on where you left off.</p>
      <Button size="sm" variant="primary" loading={connect.isPending} onClick={() => connect.mutate()}>
        Continue Stripe setup
      </Button>
    </div>
  )
}

/** What shoppers see on the provider page and how long a payment link stays open. */
function CheckoutSettings({ settings, canManage, businessName }: { settings: PaymentSettings; canManage: boolean; businessName?: string }) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const [descriptor, setDescriptor] = useState(settings.statement_descriptor)
  const [ttl, setTtl] = useState(String(settings.attempt_ttl_minutes))
  const ttlNum = Number(ttl)
  const ttlError = !/^\d+$/.test(ttl) || ttlNum < 5 || ttlNum > 1440 ? 'Between 5 and 1440 minutes.' : undefined
  const descError = descriptor.length > 22 ? 'At most 22 characters.' : descriptor && !/[A-Za-z]/.test(descriptor) ? 'Include at least one letter.' : undefined
  const dirty = descriptor !== settings.statement_descriptor || ttl !== String(settings.attempt_ttl_minutes)

  const save = useOwletlyMutation((c, p: PaymentSettingsPatch) => payments.updateSettings(c, p), {
    onSuccess: (next) => {
      qc.setQueryData(paymentsKeys.settings(), next)
      setDescriptor(next.statement_descriptor)
      setTtl(String(next.attempt_ttl_minutes))
      toast({ tone: 'ok', title: 'Payment settings saved' })
    },
  })

  return (
    <Card>
      <CardHeader title="Payment page" description="How your business appears on the provider's payment page and how long a payment link stays open." />
      <CardBody>
        <form
          className="grid gap-4 sm:grid-cols-2"
          onSubmit={(e) => {
            e.preventDefault()
            if (ttlError || descError || !dirty) return
            save.mutate({ statement_descriptor: descriptor.trim(), attempt_ttl_minutes: ttlNum })
          }}
        >
          <Field label="Business name shown to shoppers" help="Up to 22 characters." error={descError ?? fieldError(save.error, 'statement_descriptor')} disabled={!canManage}>
            <Input value={descriptor} maxLength={30} onChange={(e) => setDescriptor(e.target.value)} placeholder={(businessName ?? '').toUpperCase().slice(0, 22)} />
          </Field>
          <Field label="Payment link stays open for" help="In minutes, 5 to 1440." error={ttlError ?? fieldError(save.error, 'attempt_ttl_minutes')} disabled={!canManage}>
            <Input value={ttl} inputMode="numeric" onChange={(e) => setTtl(e.target.value)} trailing={<span className="text-fg-subtle">min</span>} />
          </Field>
          {save.error ? <ProblemNotice error={save.error} compact className="sm:col-span-2" /> : null}
          <div className="flex justify-end sm:col-span-2">
            <Button type="submit" variant="primary" disabled={!canManage || !dirty || Boolean(ttlError || descError)} loading={save.isPending}>
              Save
            </Button>
          </div>
        </form>
      </CardBody>
    </Card>
  )
}
