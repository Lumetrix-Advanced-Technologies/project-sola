import { BadgeCheck, CircleAlert, ExternalLink, Lock } from 'lucide-react'
import type { TaxDocument } from '@owletly/sdk/modules/books'
import { Badge, Money } from '@owletly/ui'
import { CONFIDENCE_LABEL, countryName, rateLabel, registrationLabel } from '../lib/tax'
import { Bn, Panel, SectionTitle } from './ui'

/**
 * The regime's view of a customer invoice or credit note (Invoice.tax_document): what the document is titled
 * (Bangladesh: "Tax Invoice", কর চালানপত্র, Mushak-6.3; Australia: "Tax invoice"), who issues it with which
 * registration, the tax per code, what the regime requires it to show, and what is still missing. Not tax advice.
 */
export function TaxDocumentPanel({ doc, currency, partnerName }: { doc: TaxDocument; currency: string; partnerName?: string }) {
  const missing = doc.missing ?? []
  const required = doc.required_fields ?? []
  const p = doc.provenance
  return (
    <Panel className="px-5 py-4" aria-labelledby="taxdoc-title">
      <SectionTitle id="taxdoc-title" className="mb-1" aside={<Badge tone="neutral" icon={<Lock />}>{doc.country}</Badge>}>
        {doc.title}
      </SectionTitle>
      {doc.title_local ? (
        <p>
          <Bn className="text-fg-muted">{doc.title_local}</Bn>
        </p>
      ) : null}
      <p className="mt-1 text-xs text-fg-subtle">
        {doc.form ? `Form ${doc.form}, ` : ''}
        {countryName(doc.country)} {doc.tax_name || 'tax'}
        {doc.regime_version ? `, regime ${doc.regime_version}` : ''}
      </p>

      {missing.length ? (
        <div role="note" className="mt-3 flex items-start gap-2 rounded-md border border-degraded/30 bg-degraded/6 px-3 py-2 text-sm">
          <CircleAlert className="mt-0.5 size-4 shrink-0 text-degraded" aria-hidden="true" />
          <span className="text-fg">
            Still missing: {missing.join(', ')}.
            <span className="block text-xs text-fg-muted">Add it to your tax registration or the customer before you send this document.</span>
          </span>
        </div>
      ) : null}

      <dl className="mt-3 grid gap-3 border-t border-line pt-3 text-sm">
        <div>
          <dt className="text-xs text-fg-subtle">Issued by</dt>
          <dd className="text-fg">
            {doc.issuer.legal_name || doc.issuer.name}
            {doc.issuer.address ? <span className="block text-xs text-fg-muted">{doc.issuer.address}</span> : null}
            <span className="block text-xs text-fg-muted">
              {doc.issuer.registration_label || 'Tax ID'}{' '}
              {doc.issuer.registration_id ? <span className="font-mono">{doc.issuer.registration_id}</span> : <span className="text-degraded">not given</span>}
              {doc.issuer.registration_status ? `, ${registrationLabel(doc.issuer.registration_status).toLowerCase()}` : ''}
            </span>
          </dd>
        </div>
        <div>
          <dt className="text-xs text-fg-subtle">Customer</dt>
          <dd className="text-fg">
            {doc.buyer.name || partnerName || '—'}
            <span className="block text-xs text-fg-muted">
              {doc.buyer.tax_id ? (
                <>
                  {doc.issuer.registration_label || 'Tax ID'} <span className="font-mono">{doc.buyer.tax_id}</span>
                </>
              ) : doc.buyer.details_required ? (
                <span className="text-degraded">Their {doc.issuer.registration_label || 'tax ID'} is required at this amount</span>
              ) : (
                'No tax ID needed at this amount'
              )}
            </span>
          </dd>
        </div>
        {doc.rates.length ? (
          <div>
            <dt className="text-xs text-fg-subtle">{doc.tax_name || 'Tax'} by rate</dt>
            <dd>
              <ul className="mt-0.5 flex flex-col gap-0.5">
                {doc.rates.map((r) => (
                  <li key={r.code || r.label} className="flex items-baseline justify-between gap-3 text-sm">
                    <span className="text-fg-muted">
                      <span className="font-mono text-xs">{r.code || '—'}</span> {rateLabel(r.rate_bps)} on <Money minor={r.net_minor} currency={currency} />
                    </span>
                    <Money minor={r.tax_minor} currency={currency} />
                  </li>
                ))}
              </ul>
            </dd>
          </div>
        ) : null}
      </dl>

      {required.length ? (
        <details className="group mt-3 border-t border-line pt-3 text-sm">
          <summary className="cursor-pointer list-none rounded-sm text-fg outline-none marker:hidden focus-visible:ring-2 focus-visible:ring-focus">
            <span className="underline decoration-line-strong underline-offset-4 group-open:no-underline">
              What {doc.form ? `a ${doc.form}` : 'this document'} must show ({required.length})
            </span>
          </summary>
          <ul className="mt-2 flex list-disc flex-col gap-1 pl-5 text-xs text-fg-muted marker:text-fg-faint">
            {required.map((f) => (
              <li key={f}>{f}</li>
            ))}
          </ul>
        </details>
      ) : null}

      {doc.footer ? <p className="mt-3 border-t border-line pt-3 text-xs text-fg-muted">{doc.footer}</p> : null}
      {doc.warnings?.length ? (
        <ul className="mt-2 flex flex-col gap-1 text-xs text-fg-muted">
          {doc.warnings.map((w) => (
            <li key={w} className="flex items-start gap-1.5">
              <CircleAlert className="mt-0.5 size-3.5 shrink-0 text-degraded" aria-hidden="true" />
              {w}
            </li>
          ))}
        </ul>
      ) : null}
      <p className="mt-3 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-fg-subtle">
        <span className="inline-flex items-center gap-1">
          {p?.verified_by_adviser ? <BadgeCheck className="size-3.5 text-ok" aria-hidden="true" /> : null}
          {p?.verified_by_adviser ? 'Rules verified by an adviser' : 'Rules not yet verified by an adviser'}
        </span>
        {p?.confidence ? <span>{CONFIDENCE_LABEL[p.confidence] ?? p.confidence}</span> : null}
        {p?.source_url ? (
          <a href={p.source_url} target="_blank" rel="noreferrer noopener" className="inline-flex items-center gap-1 underline decoration-line-strong underline-offset-4 hover:text-fg">
            Source
            <ExternalLink className="size-3" aria-hidden="true" />
          </a>
        ) : null}
      </p>
    </Panel>
  )
}
