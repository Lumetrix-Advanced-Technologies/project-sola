import { Coins } from 'lucide-react'
import { Badge, Money } from '@owletly/ui'
import { SectionTitle } from './QueryState'
import { count } from '../lib/format'
import { accountInfo, holderTitle } from '../lib/revenue'
import { GRANT_KIND_LABEL, SOURCE_LABEL, tokenTotals, type TokenRevenue } from '../lib/tokens'

/** "bKash", "Stripe"; a simulated bucket (no settlement account) says so. */
function accountLabel(account: string): string {
  if (account === 'simulator') return 'Simulator'
  return account ? accountInfo(account).label : '—'
}

/**
 * Revenue → Prepaid action tokens (ADR-0027 §9): Owletly's deferred revenue for packs sold, what spending recognised
 * (usage revenue), what expired unused (breakage), what refunds reversed, and the liability still held at the period
 * end, per holder, settlement account and currency (never converted or added across currencies). Free start, ops grants
 * and plan tokens carry no value: counted as promotional tokens. Figures are net of VAT / GST (tax is charged when tokens
 * are bought).
 */
export function TokenRevenueSection({ tokens }: { tokens: TokenRevenue | null }) {
  if (!tokens) return null
  const totals = tokenTotals(tokens.rows)
  const money = (minor: number, currency: string) => <Money minor={minor} currency={currency} fraction="auto" />
  return (
    <section aria-labelledby="tokens-rev-h" className="flex flex-col gap-3">
      <SectionTitle
        id="tokens-rev-h"
        description="Packs are deferred revenue until their tokens are used (usage revenue) or expire (breakage). The liability is what is still owed in tokens at the end of the period. Net of tax."
        aside={<Coins className="size-4 text-fg-subtle" aria-hidden="true" />}
      >
        Prepaid action tokens
      </SectionTitle>
      {totals.length ? (
        <div className="grid gap-3 md:grid-cols-2 xl:grid-cols-3">
          {totals.map((t) => (
            <div key={t.currency} className="rounded-lg border border-line bg-surface px-4 py-3">
              <p className="flex items-center justify-between text-xs text-fg-subtle">
                <span>Liability at period end</span>
                <Badge tone="neutral">{t.currency}</Badge>
              </p>
              <p className="mt-1 font-display text-2xl font-semibold tabular-nums text-fg">{money(t.liability_minor, t.currency)}</p>
              <p className="mt-1 text-xs text-fg-muted">
                Sold {money(t.deferred_in_minor, t.currency)} · used {money(t.usage_revenue_minor, t.currency)} · expired {money(t.breakage_minor, t.currency)}
                {t.refunded_minor ? <> · refunded {money(t.refunded_minor, t.currency)}</> : null}
              </p>
            </div>
          ))}
        </div>
      ) : (
        <p className="rounded-lg border border-dashed border-line px-4 py-4 text-sm text-fg-muted">No paid token packs in this scope yet.</p>
      )}
      {tokens.rows.length ? (
        <div className="overflow-x-auto rounded-lg border border-line bg-surface">
          <table className="w-full min-w-[52rem] text-sm" aria-label="Prepaid tokens by settlement account">
            <thead>
              <tr className="border-b border-line text-left text-xs text-fg-subtle">
                <th scope="col" className="px-4 py-2 font-medium">Holder · account</th>
                <th scope="col" className="px-3 py-2 text-right font-medium">Packs sold (deferred)</th>
                <th scope="col" className="px-3 py-2 text-right font-medium">Usage revenue</th>
                <th scope="col" className="px-3 py-2 text-right font-medium">Breakage</th>
                <th scope="col" className="px-3 py-2 text-right font-medium">Refunded</th>
                <th scope="col" className="px-3 py-2 text-right font-medium">Liability</th>
                <th scope="col" className="px-3 py-2 text-right font-medium">Tokens sold / used / expired</th>
              </tr>
            </thead>
            <tbody>
              {tokens.rows.map((r) => (
                <tr key={`${r.holder}:${r.account}:${r.currency}`} className="border-b border-line last:border-0">
                  <th scope="row" className="px-4 py-2 text-left font-normal text-fg">
                    {holderTitle(r.holder) || '—'} · {accountLabel(r.account)} <span className="text-fg-subtle">({r.currency})</span>
                  </th>
                  <td className="px-3 py-2 text-right tabular-nums">{money(r.deferred_in_minor, r.currency)}</td>
                  <td className="px-3 py-2 text-right tabular-nums">{money(r.usage_revenue_minor, r.currency)}</td>
                  <td className="px-3 py-2 text-right tabular-nums">{money(r.breakage_minor, r.currency)}</td>
                  <td className="px-3 py-2 text-right tabular-nums">{money(r.refunded_minor, r.currency)}</td>
                  <td className="px-3 py-2 text-right font-medium tabular-nums">{money(r.liability_minor, r.currency)}</td>
                  <td className="px-3 py-2 text-right tabular-nums text-fg-muted">
                    {count(r.tokens_sold)} / {count(r.tokens_used)} / {count(r.tokens_expired)}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : null}
      {tokens.promotional.length ? (
        <div className="rounded-lg border border-line bg-surface px-4 py-3">
          <p className="text-sm font-medium text-fg">Promotional tokens granted in the period (no value, no revenue)</p>
          <ul className="mt-2 flex flex-wrap gap-2" aria-label="Promotional tokens">
            {tokens.promotional.map((p) => (
              <li key={`${p.source}:${p.grant_kind ?? ''}`}>
                <Badge tone="neutral">
                  {SOURCE_LABEL[p.source] ?? p.source}
                  {p.grant_kind ? ` · ${GRANT_KIND_LABEL[p.grant_kind as keyof typeof GRANT_KIND_LABEL] ?? p.grant_kind}` : ''}: {count(p.tokens)} tokens in {count(p.buckets)}{' '}
                  {p.buckets === 1 ? 'bucket' : 'buckets'}
                </Badge>
              </li>
            ))}
          </ul>
        </div>
      ) : null}
      {tokens.notes.length ? (
        <ul className="flex list-disc flex-col gap-1 pl-5 text-xs text-fg-subtle">
          {tokens.notes.map((n) => (
            <li key={n}>{n}</li>
          ))}
        </ul>
      ) : null}
    </section>
  )
}
