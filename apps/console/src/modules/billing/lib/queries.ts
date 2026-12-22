import { keepPreviousData, useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { billing, billingKeys, type BillingProvider, type Invoice, type ModulesInput, type Subscription } from '@owletly/sdk/modules/billing'
import { useToast } from '@owletly/ui'
import { problemMessage } from '../../payments/lib/problem'
import { payChoice, providerProblemText } from './pay'

/** The subscription with banner, open invoice, entitlements and notices (starts the trial on first read). */
export function useSubscription(enabled = true) {
  return useOwletlyQuery(billingKeys.subscription(), (c, { signal }) => billing.getSubscription(c, { signal }), { enabled, staleTime: 60_000 })
}

export function usePlans(enabled = true) {
  return useOwletlyQuery(billingKeys.plans(), (c, { signal }) => billing.listPlans(c, { signal }), { enabled, staleTime: 5 * 60_000 })
}

/** The module catalogue in the workspace's currency, with its current modules (per-module billing, P2a). */
export function useModuleCatalog(enabled = true) {
  return useOwletlyQuery(billingKeys.catalog(), (c, { signal }) => billing.getCatalog(c, { signal }), { enabled, staleTime: 5 * 60_000, retry: false })
}

/** Refunds Owletly owes or made to this workspace (duplicate payments, P2-09). */
export function useBillingRefunds(enabled = true) {
  return useOwletlyQuery(billingKeys.refunds(), (c, { signal }) => billing.listRefunds(c, { signal }), { enabled, staleTime: 60_000 })
}

/** Refetch everything billing shows (after a plan change, payment return or dismissal). */
export function useRefreshBilling() {
  const qc = useQueryClient()
  return () => qc.invalidateQueries({ queryKey: billingKeys.all })
}

/** Send the browser to a provider page (bKash, Stripe Checkout, the Stripe portal or the simulator's TEST page). */
export function goTo(url: string) {
  window.location.assign(url)
}

/**
 * Open (or resume) the payment of an open invoice with the payer's choice of wallet (Bangladesh: bKash or Nagad)
 * and leave for its page. `pending` is the provider being opened ('' on the card rail) so only that button spins.
 */
export function usePayInvoice(sub?: Pick<Subscription, 'pay_providers'> | null) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const m = useOwletlyMutation((c, v: { invoice: Invoice; provider?: BillingProvider }) => billing.payInvoice(c, v.invoice.id, { provider: v.provider }), {
    onSuccess: (r) => {
      if (r.next_action.type === 'redirect' && r.next_action.url) goTo(r.next_action.url)
      else {
        void qc.invalidateQueries({ queryKey: billingKeys.all })
        toast({ tone: 'ok', title: 'Nothing to pay', description: 'This invoice is already settled.' })
      }
    },
    onError: (e, v) =>
      toast({
        tone: 'down',
        title: 'Could not open the payment page',
        description: providerProblemText(e.code, v.provider, payChoice(v.invoice, sub)) ?? problemMessage(e),
      }),
  })
  const pending: BillingProvider | '' | null = m.isPending ? (m.variables?.provider ?? '') : null
  return { pay: (invoice: Invoice, provider?: BillingProvider) => m.mutate({ invoice, provider }), pending, error: m.error }
}

// ── action tokens (ADR-0027, from 2026-12-11) ─────────────────────────────────────────────────

/** The token balance, buckets, tiers, the last 30 days by action and the packs on sale. */
export function useTokens(enabled = true) {
  return useOwletlyQuery(billingKeys.tokens(), (c, { signal }) => billing.getTokens(c, { signal }), { enabled, staleTime: 60_000, retry: false })
}

/** Token use per action and day over a span (YYYY-MM-DD in the workspace's zone). */
export function useTokenUsage(span: { from: string; to: string }, enabled = true) {
  return useOwletlyQuery(billingKeys.tokenUsage(span), (c, { signal }) => billing.getTokenUsage(c, span, { signal }), {
    enabled,
    staleTime: 60_000,
    retry: false,
  })
}

/** The ledger rows (what was added, used, held, expired) over a span. */
export function useTokenStatement(span: { from: string; to: string; limit?: number }, enabled = true) {
  return useOwletlyQuery(billingKeys.tokenStatement(span), (c, { signal }) => billing.getTokenStatement(c, span, { signal }), {
    enabled,
    staleTime: 60_000,
    retry: false,
  })
}

/**
 * A quote of product tiers (the plan picker): the selection priced for this workspace with its tax. On sale since the
 * founders' approval (D-1130); quoted only while an unapproved price edit made the catalogue a proposal again.
 */
export function useTierQuote(input: Pick<ModulesInput, 'tiers' | 'interval' | 'extra_seats'>, enabled = true) {
  return useOwletlyQuery(billingKeys.quote(input), (c, { signal }) => billing.quote(c, { modules: [], ...input }, { signal }), {
    enabled: enabled && Boolean(input.tiers?.length),
    staleTime: 30_000,
    retry: false,
    placeholderData: keepPreviousData,
  })
}

/**
 * Ask for the refund of an untouched token pack (owner; D-1133: within the catalogue's window of buying it,
 * TokensView.pack_refund_business_days). Its tokens leave the balance at once and the money goes back to the wallet or
 * card that paid.
 */
export function useRequestPackRefund() {
  const qc = useQueryClient()
  return useOwletlyMutation((c, v: { bucketId: string; reason?: string }) => billing.requestPackRefund(c, v.bucketId, v.reason), {
    onSuccess: () => void qc.invalidateQueries({ queryKey: billingKeys.all }),
  })
}

/**
 * Buy a token pack (owner): billing issues a tax-inclusive invoice of kind `tokens` (or reuses the open one for the same
 * pack) and answers where to pay it; the browser leaves for that page. The tokens arrive when the payment is verified.
 * `pending` is the pack and provider being opened, so only that button spins.
 */
export function useBuyPack(leave: (url: string) => void = goTo) {
  const qc = useQueryClient()
  const { toast } = useToast()
  const m = useOwletlyMutation((c, v: { code: string; provider?: BillingProvider }) => billing.buyTokenPack(c, v.code, { provider: v.provider }), {
    onSuccess: (r) => {
      if (r.next_action.type === 'redirect' && r.next_action.url) leave(r.next_action.url)
      else {
        void qc.invalidateQueries({ queryKey: billingKeys.all })
        toast({ tone: 'ok', title: 'Tokens added', description: 'The pack is paid and its tokens are in your balance.' })
      }
    },
    onError: (e) => toast({ tone: 'down', title: 'Could not open the payment page', description: problemMessage(e) }),
  })
  const pending = m.isPending ? { code: m.variables?.code ?? '', provider: m.variables?.provider ?? '' } : null
  return { buy: (code: string, provider?: BillingProvider) => m.mutate({ code, provider }), pending }
}
