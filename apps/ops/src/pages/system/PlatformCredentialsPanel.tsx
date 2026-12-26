import { useState } from 'react'
import { ChevronDown, ChevronRight, KeyRound } from 'lucide-react'
import { ops, opsKeys, type PlatformCredentialProvider, type PlatformCredentialVariable } from '@owletly/sdk/modules/ops'
import { useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, Skeleton, cn } from '@owletly/ui'
import { ProblemNotice, SectionTitle } from '../../components/QueryState'

/** Plain names for the credentials sections (config.Provider*), in the words the founders use. */
export const PROVIDER_LABEL: Record<string, string> = {
  meta: 'Meta app (Facebook, Instagram, WhatsApp)',
  stripe: 'Stripe (Lumetrix account)',
  bkash: 'bKash (Owletly’s subscriptions)',
  nagad: 'Nagad (Owletly’s subscriptions)',
  sslcommerz: 'SSLCommerz (card contingency)',
  shopify: 'Shopify app',
  woocommerce: 'WooCommerce webhook master secret',
  daraz: 'Daraz app',
  amazon: 'Amazon SP-API application',
  whop: 'Whop app',
  google: 'Google Cloud OAuth client (Merchant Center)',
  aliexpress: 'AliExpress app',
  sms_sslwireless: 'SMS — SSL Wireless',
  sms_alphasms: 'SMS — Alpha SMS',
  sms_twilio: 'SMS — Twilio',
  sip: 'SIP trunk (voice calls)',
  voice_gateway: 'Voice gateway (automated confirmation calls)',
}

/** One provider's state in a word: configured, half set (refused by owletly-core at start), or not set. */
export function providerState(p: PlatformCredentialProvider): { label: string; tone: 'ok' | 'down' | 'neutral' } {
  if (p.configured) return { label: 'Configured', tone: 'ok' }
  if (p.variables.some((v) => v.set)) return { label: 'Half set', tone: 'down' }
  return { label: 'Not set', tone: 'neutral' }
}

/** What a variable row says about itself: set with its hint or public value, missing, or optional and empty. */
export function variableState(v: PlatformCredentialVariable): string {
  if (v.set) return v.public && v.value ? v.value : (v.hint ?? 'set')
  return v.optional ? 'optional, empty' : 'missing'
}

/**
 * Owletly's own credentials at external providers (D-1676): set in the server's deploy/prod/.env (the template's
 * §5.7), read once at start, never stored or typed into ops. This panel shows PRESENCE only — which provider is
 * configured and which variable is still missing — from GET /ops/v1/credentials; a secret shows as its last
 * four characters, a public identifier (app id, client id, publishable key) in full.
 */
export function PlatformCredentialsPanel() {
  const q = useOwletlyQuery(opsKeys.platformCredentials(), (c, { signal }) => ops.platformCredentials(c, { signal }), { staleTime: 60_000 })
  const v = q.data
  const [open, setOpen] = useState<string | null>(null)
  return (
    <section id="platform-credentials" aria-labelledby="pcred-h" className="scroll-mt-20">
      <SectionTitle
        id="pcred-h"
        description={`Owletly’s own accounts at external providers live in the server environment (deploy/prod/.env, ${v?.template ?? 'template §5.7'}) and are read once at start. Values never leave the server: a secret shows its last four characters, a public identifier in full. Change them in the file and restart owletly-core.`}
      >
        Platform credentials
      </SectionTitle>
      {q.isError ? <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} className="mb-3" /> : null}
      {q.isPending ? (
        <Skeleton className="h-40" />
      ) : v ? (
        <>
          <p className="mb-3 text-sm text-fg-muted">
            {v.configured.length ? `${v.configured.length} of ${v.providers.length} providers configured.` : 'No provider configured yet: every integration that needs Owletly’s own account runs on the simulator or stays off.'}
          </p>
          <ul className="divide-y divide-line rounded-lg border border-line bg-surface">
            {v.providers.map((p) => {
              const st = providerState(p)
              const expanded = open === p.provider
              return (
                <li key={p.provider} id={`cred-${p.provider}`}>
                  <button
                    type="button"
                    className="flex w-full items-center gap-3 px-4 py-3 text-left hover:bg-fg/3"
                    aria-expanded={expanded}
                    aria-controls={`cred-${p.provider}-vars`}
                    onClick={() => setOpen(expanded ? null : p.provider)}
                  >
                    {expanded ? <ChevronDown className="size-4 shrink-0 text-fg-subtle" aria-hidden="true" /> : <ChevronRight className="size-4 shrink-0 text-fg-subtle" aria-hidden="true" />}
                    <KeyRound className="size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
                    <span className="min-w-0 flex-1">
                      <span className="block text-sm font-medium text-fg">{PROVIDER_LABEL[p.provider] ?? p.provider}</span>
                      <span className="block font-mono text-2xs text-fg-subtle">{p.variables.map((x) => x.env).join(' · ')}</span>
                    </span>
                    <Badge tone={st.tone}>{st.label}</Badge>
                  </button>
                  {expanded ? (
                    <dl id={`cred-${p.provider}-vars`} className="grid grid-cols-1 gap-x-6 gap-y-2 border-t border-line bg-fg/2 px-4 py-3 sm:grid-cols-2">
                      {p.variables.map((x) => (
                        <div key={x.env} className="min-w-0">
                          <dt className="font-mono text-xs text-fg">{x.env}</dt>
                          <dd className={cn('break-all font-mono text-xs', x.set ? 'text-fg' : x.optional ? 'text-fg-subtle' : 'text-down')}>{variableState(x)}</dd>
                        </div>
                      ))}
                    </dl>
                  ) : null}
                </li>
              )
            })}
          </ul>
        </>
      ) : null}
    </section>
  )
}
