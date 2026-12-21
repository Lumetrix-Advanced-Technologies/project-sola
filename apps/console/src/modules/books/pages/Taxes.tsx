import { useState, type FormEvent } from 'react'
import { BadgeCheck, CircleAlert, ExternalLink, Lock, Pencil, Plus } from 'lucide-react'
import { books, type CompanyTaxPatch, type Tax, type TaxScope, type WorkspaceTaxView } from '@owletly/sdk/modules/books'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { Badge, Button, Checkbox, Dialog, Field, IconButton, Input, Select, Skeleton, Switch, Textarea, Tooltip, cn, useToast } from '@owletly/ui'
import { AccountSelect } from '../components/controls'
import { BooksPage, Bn, Note, Panel, SectionTitle } from '../components/ui'
import { PERM, usePermissions } from '../lib/permissions'
import { ProblemNotice, fieldError } from '../lib/problem'
import { useAccountIndex, useAccounts, useBooksWritten, useCompany, useTaxRegime, useTaxes } from '../lib/queries'
import {
  CONFIDENCE_LABEL,
  TREATMENT_LABEL,
  addableRates,
  codeState,
  codesOf,
  countryName,
  rateLabel,
  regimeTitle,
  registrationLabel,
  registrationOptions,
  returnLabel,
  returnLabelTitle,
  type CodeRow,
} from '../lib/tax'

/**
 * Tax codes, locked to the workspace's country (founders' request 2026-12-02). The regime (Bangladesh VAT,
 * Australian GST, none elsewhere) comes from the country; merchants declare their registration and pick among the
 * regime's codes. Rates are the regime's: a new rate is an operator change, never a merchant edit.
 */
export function Component() {
  const perms = usePermissions()
  const regime = useTaxRegime()
  const taxes = useTaxes()
  const index = useAccountIndex()
  const [edit, setEdit] = useState<Tax | null>(null)
  const [adding, setAdding] = useState(false)
  const [registering, setRegistering] = useState(false)
  const [showArchived, setShowArchived] = useState(false)
  const can = perms.can(PERM.settings)
  const view = regime.data
  const codes: CodeRow[] = view?.codes ?? (taxes.data ?? []).map((t) => ({ ...t, in_regime: true, locked: false, regime_rate_bps: null }))
  const taxName = view?.configured ? view.regime.tax_name || 'Tax' : 'Tax'
  const addable = addableRates(view?.regime, taxes.data ?? codes)
  const country = view?.country ?? ''

  const SCOPES: { scope: TaxScope; title: string; hint: string }[] = [
    {
      scope: 'sales',
      title: `Sales ${taxName} (output)`,
      hint: country === 'BD' ? 'Charged on what you sell; reported in Mushak-9.1 part 3.' : 'Charged on what you sell.',
    },
    {
      scope: 'purchase',
      title: `Purchase ${taxName} (input)`,
      hint: country === 'BD' ? 'Paid on what you buy; claimed as input credit in part 4.' : 'Paid on what you buy; claimed as a credit.',
    },
  ]

  return (
    <BooksPage
      title="Taxes"
      description={`The ${taxName} codes your invoices and bills use. They come from ${countryName(country)}’s regime, because tax follows your workspace’s country.`}
      actions={
        can && view?.configured ? (
          <Button variant="primary" icon={<Plus />} onClick={() => setAdding(true)} disabled={addable.length === 0}>
            Add a code
          </Button>
        ) : null
      }
    >
      <div className="flex flex-col gap-8">
        {regime.isError ? (
          <ProblemNotice error={regime.error} title="Your tax regime could not be loaded" onRetry={() => void regime.refetch()} />
        ) : !view ? (
          <Skeleton className="h-56 rounded-lg" />
        ) : (
          <RegimePanel view={view} canEdit={can} onEditRegistration={() => setRegistering(true)} />
        )}

        <div className="-mb-4 flex justify-end">
          <label className="flex items-center gap-2 text-sm text-fg-muted">
            <Switch checked={showArchived} onCheckedChange={setShowArchived} tone="product" size="sm" />
            Show archived
          </label>
        </div>
        {taxes.isError && !view ? (
          <ProblemNotice error={taxes.error} title="Taxes could not be loaded" onRetry={() => void taxes.refetch()} />
        ) : (
          SCOPES.map((s) => {
            const rows = codesOf(codes, s.scope, showArchived)
            return (
              <section key={s.scope} aria-labelledby={`tax-${s.scope}`}>
                <SectionTitle id={`tax-${s.scope}`} aside={<span className="text-sm text-fg-subtle">{s.hint}</span>} className="mb-3">
                  {s.title}
                </SectionTitle>
                <Panel className="overflow-hidden">
                  <div className="owletly-scroll relative overflow-x-auto">
                    <table className="w-full border-collapse text-sm">
                      <thead>
                        <tr className="border-b border-line bg-surface-2/60 text-xs text-fg-subtle">
                          <th scope="col" className="h-9 px-4 text-left font-medium">
                            Tax
                          </th>
                          <th scope="col" className="h-9 px-4 text-right font-medium">
                            Rate
                          </th>
                          <th scope="col" className="hidden h-9 px-4 text-left font-medium md:table-cell">
                            Prices
                          </th>
                          <th scope="col" className="hidden h-9 px-4 text-left font-medium md:table-cell">
                            Posts to
                          </th>
                          <th scope="col" className="h-9 px-4 text-left font-medium">
                            {returnLabelTitle(country)}
                          </th>
                          <th scope="col" className="h-9 w-12 px-2">
                            <span className="sr-only">Edit</span>
                          </th>
                        </tr>
                      </thead>
                      <tbody>
                        {(regime.isPending && taxes.isPending) || (!view && taxes.isPending)
                          ? Array.from({ length: 3 }, (_, i) => (
                              <tr key={i} className="border-b border-line">
                                <td colSpan={6} className="px-4 py-3">
                                  <Skeleton className="h-4 w-2/3" />
                                </td>
                              </tr>
                            ))
                          : rows.map((t) => {
                              const acc = t.account_id ? index.byId.get(t.account_id) : undefined
                              const state = codeState(t)
                              return (
                                <tr key={t.id} className={cn('border-b border-line last:border-0', (t.archived_at || state === 'locked') && 'text-fg-subtle')}>
                                  <td className="px-4 py-2.5">
                                    <span className="mr-2 font-mono text-xs text-fg-subtle">{t.code}</span>
                                    <span className="text-fg">{t.name}</span>
                                    {t.archived_at ? (
                                      <Badge tone="neutral" className="ml-2">
                                        Archived
                                      </Badge>
                                    ) : null}
                                    {state === 'locked' ? (
                                      <Badge tone="neutral" icon={<Lock />} className="ml-2" title="Another country’s code from before the lock: kept for old documents, unusable">
                                        Locked
                                      </Badge>
                                    ) : state === 'outside' ? (
                                      <Badge tone="degraded" className="ml-2" title={`Not one of ${view ? regimeTitle(view) : 'your regime'}’s codes`}>
                                        Not in your regime
                                      </Badge>
                                    ) : null}
                                    {t.name_bn ? (
                                      <span className="block">
                                        <Bn className="text-fg-subtle">{t.name_bn}</Bn>
                                      </span>
                                    ) : null}
                                  </td>
                                  <td className="px-4 py-2.5 text-right tabular-nums">
                                    {rateLabel(t.rate_bps)}
                                    {state === 'drift' ? (
                                      <span className="block text-xs text-degraded" title="Owletly’s operators changed the regime’s rate; this code keeps its own until it is migrated">
                                        regime now {rateLabel(t.regime_rate_bps)}
                                      </span>
                                    ) : null}
                                    {t.scheduled_rate_bps !== undefined && t.scheduled_from ? (
                                      <span className="block text-xs text-fg-subtle" title="A statutory rate change: Owletly moves this code to the new rate on that date">
                                        {rateLabel(t.scheduled_rate_bps)} from {t.scheduled_from}
                                      </span>
                                    ) : null}
                                  </td>
                                  <td className="hidden px-4 py-2.5 text-fg-muted md:table-cell">{t.inclusive ? `${taxName} included` : `${taxName} added on top`}</td>
                                  <td className="hidden px-4 py-2.5 text-fg-muted md:table-cell">
                                    {acc ? `${acc.code} ${acc.name}` : t.rate_bps ? '—' : 'Nothing to post'}
                                  </td>
                                  <td className="px-4 py-2.5 text-fg-muted">{returnLabel(country, t.mushak_code)}</td>
                                  <td className="px-2 py-1.5 text-right">
                                    {can && state !== 'locked' ? (
                                      <Tooltip content={`Edit ${t.code}`}>
                                        <IconButton aria-label={`Edit ${t.code}`} onClick={() => setEdit(t)}>
                                          <Pencil />
                                        </IconButton>
                                      </Tooltip>
                                    ) : null}
                                  </td>
                                </tr>
                              )
                            })}
                        {!(taxes.isPending && regime.isPending) && rows.length === 0 ? (
                          <tr>
                            <td colSpan={6} className="px-4 py-6 text-center text-sm text-fg-muted">
                              {view && !view.configured ? 'No tax codes: Owletly calculates no tax in your country.' : `No ${s.scope} codes.`}
                            </td>
                          </tr>
                        ) : null}
                      </tbody>
                    </table>
                  </div>
                </Panel>
              </section>
            )
          })
        )}
        {!perms.loading && !can ? <Note>Only roles that manage books settings can add codes or change your tax registration.</Note> : null}
      </div>
      {edit ? <TaxDialog tax={edit} taxName={taxName} country={country} onClose={() => setEdit(null)} /> : null}
      {adding && view ? <AddCodeDialog view={view} existing={taxes.data ?? codes} onClose={() => setAdding(false)} /> : null}
      {registering && view ? <RegistrationDialog view={view} onClose={() => setRegistering(false)} /> : null}
    </BooksPage>
  )
}

// ── the regime and the lock ─────────────────────────────────────────────────────────────────

function RegimePanel({ view, canEdit, onEditRegistration }: { view: WorkspaceTaxView; canEdit: boolean; onEditRegistration: () => void }) {
  const company = useCompany()
  const r = view.regime
  // the server sends the regime's authority too (not in the SDK type yet)
  const authority = (r as { authority?: string }).authority
  const status = view.registration_status ? r.registration?.statuses.find((s) => s.code === view.registration_status) : undefined
  const idLabel = r.registration?.id_label || 'Tax ID'
  const title = view.tax_invoice ? `${view.document_title}${r.invoice?.form ? ` (${r.invoice.form})` : ''}` : view.document_title || 'Invoice'
  return (
    <Panel aria-labelledby="regime-title" className="overflow-hidden">
      <div className="grid lg:grid-cols-[minmax(0,1fr)_320px]">
        <div className="flex flex-col gap-4 px-5 py-5">
          <div className="flex flex-wrap items-center gap-2">
            <h2 id="regime-title" className="font-display text-lg font-medium text-fg">
              {regimeTitle(view)}
            </h2>
            {r.tax_name_local ? <Bn className="text-fg-muted">{r.tax_name_local}</Bn> : null}
            <Badge tone="product" icon={<Lock />}>
              Locked to {countryName(view.country)}
            </Badge>
          </div>
          {view.configured ? (
            <p className="max-w-[70ch] text-sm leading-6 text-fg-muted">
              Tax follows your workspace’s country, {countryName(view.country)}. Your books can only hold {r.tax_name} codes from {countryName(view.country)}’s regime;
              another country’s codes cannot be added and are refused on invoices, bills and journal entries. Rates are set by the regime, not here.
            </p>
          ) : (
            <p className="max-w-[70ch] text-sm leading-6 text-fg-muted">
              Owletly has no tax regime for {countryName(view.country)} yet, so it calculates no tax for this workspace: documents are plain invoices with a note that no tax
              was calculated. Another country’s VAT or GST is never applied instead.
            </p>
          )}
          {view.configured ? (
            <dl className="grid gap-x-6 gap-y-3 text-sm sm:grid-cols-2">
              <div>
                <dt className="text-xs text-fg-subtle">Your registration</dt>
                <dd className="mt-0.5 text-fg">
                  {registrationLabel(view.registration_status)}
                  {status ? <span className="block text-xs text-fg-subtle">{status.meaning}</span> : null}
                </dd>
              </div>
              <div>
                <dt className="text-xs text-fg-subtle">{idLabel}</dt>
                <dd className="mt-0.5">
                  {view.registration_id ? <span className="font-mono text-[13px] text-fg">{view.registration_id}</span> : <span className="text-fg-subtle">Not given</span>}
                  {company.data?.legal_name ? <span className="block text-xs text-fg-subtle">{company.data.legal_name}</span> : null}
                </dd>
              </div>
              <div>
                <dt className="text-xs text-fg-subtle">Your invoices are titled</dt>
                <dd className="mt-0.5 text-fg">
                  {title}
                  {view.tax_invoice && r.invoice?.tax_invoice_title_local ? (
                    <span className="block">
                      <Bn className="text-fg-subtle">{r.invoice.tax_invoice_title_local}</Bn>
                    </span>
                  ) : null}
                </dd>
              </div>
              <div>
                <dt className="text-xs text-fg-subtle">Lines without a code use</dt>
                <dd className="mt-0.5 text-fg">
                  {view.default_sales_code ? (
                    <>
                      <span className="font-mono text-[13px]">{view.default_sales_code}</span> {rateLabel(view.default_sales_rate_bps)} on sales
                    </>
                  ) : view.charges_tax ? (
                    'The workspace default rate'
                  ) : (
                    'No tax'
                  )}
                </dd>
              </div>
            </dl>
          ) : null}
          {view.warnings.length ? (
            <ul className="flex flex-col gap-1.5">
              {view.warnings.map((w) => (
                <li key={w} className="flex items-start gap-2 text-sm text-fg">
                  <CircleAlert className="mt-0.5 size-4 shrink-0 text-degraded" aria-hidden="true" />
                  {w}
                </li>
              ))}
            </ul>
          ) : null}
          {canEdit && view.configured ? (
            <div>
              <Button variant="secondary" size="sm" onClick={onEditRegistration}>
                Edit registration
              </Button>
            </div>
          ) : null}
        </div>
        {view.configured ? (
          <div className="flex flex-col gap-2 border-t border-line bg-surface-2/50 px-5 py-5 text-sm lg:border-l lg:border-t-0">
            <p className="font-medium text-fg">Where these rules come from</p>
            <p className="text-fg-muted">{authority ? `${authority}. ` : ''}Researched configuration, not tax advice.</p>
            <ul className="flex flex-col gap-1 text-xs text-fg-subtle">
              <li>
                Version {r.version}, {r.status === 'proposed' ? 'proposed' : r.status}
              </li>
              {r.verified_at ? <li>Checked against its source on {r.verified_at}</li> : null}
              <li>{r.verified_by_adviser ? 'Verified by a tax adviser' : 'Not yet verified by a tax adviser'}</li>
            </ul>
            {r.source_url ? (
              <a href={r.source_url} target="_blank" rel="noreferrer noopener" className="inline-flex items-center gap-1 text-fg underline decoration-line-strong underline-offset-4 hover:decoration-fg">
                Read the law
                <ExternalLink className="size-3.5" aria-hidden="true" />
              </a>
            ) : null}
          </div>
        ) : null}
      </div>
    </Panel>
  )
}

// ── add one of the regime's codes ───────────────────────────────────────────────────────────

function AddCodeDialog({ view, existing, onClose }: { view: WorkspaceTaxView; existing: readonly Pick<Tax, 'code'>[]; onClose: () => void }) {
  const toast = useToast()
  const written = useBooksWritten()
  const options = addableRates(view.regime, existing)
  const [code, setCode] = useState(options[0]?.code ?? '')
  const rate = options.find((r) => r.code === code)
  const [inclusive, setInclusive] = useState(view.prices_inclusive)
  const save = useOwletlyMutation((c) => books.createTax(c, { code, inclusive }), {
    onSuccess: (t) => {
      written()
      toast.toast({ tone: 'ok', title: `Added ${t.code}` })
      onClose()
    },
  })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (code && !save.isPending) save.mutate()
  }
  const taxName = view.regime.tax_name || 'Tax'
  return (
    <Dialog
      open
      onClose={() => !save.isPending && onClose()}
      title={`Add ${/^[AEIOU]/i.test(regimeTitle(view)) ? 'an' : 'a'} ${regimeTitle(view)} code`}
      description={`Only ${countryName(view.country)}’s codes can be added. Their rate and scope are the regime’s.`}
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={save.isPending}>
            Cancel
          </Button>
          <Button variant="primary" type="submit" form="add-tax-form" loading={save.isPending} disabled={!code}>
            Add {code || 'code'}
          </Button>
        </>
      }
    >
      <form id="add-tax-form" onSubmit={submit} className="flex flex-col gap-4">
        {save.error ? <ProblemNotice error={save.error} compact /> : null}
        {options.length === 0 ? (
          <p className="text-sm text-fg-muted">Every {regimeTitle(view)} code is already in your books.</p>
        ) : (
          <>
            <Field label="Code" error={fieldError(save.error, 'code')}>
              <Select
                value={code}
                onChange={(e) => setCode(e.target.value)}
                options={options.map((r) => ({ value: r.code, label: `${r.code}  ${r.name} (${r.scope === 'sales' ? 'sales' : 'purchases'})` }))}
              />
            </Field>
            {rate ? (
              <div className="flex flex-col gap-2 rounded-lg border border-line bg-surface-2/50 px-4 py-3 text-sm">
                <div className="flex flex-wrap items-baseline justify-between gap-2">
                  <span className="text-fg">
                    {rate.name}
                    {rate.name_local ? (
                      <span className="block">
                        <Bn className="text-fg-subtle">{rate.name_local}</Bn>
                      </span>
                    ) : null}
                  </span>
                  <span className="font-display text-xl font-semibold tabular-nums text-fg">{rateLabel(rate.rate_bps)}</span>
                </div>
                <p className="text-xs text-fg-muted">
                  {TREATMENT_LABEL[rate.treatment] ?? rate.treatment}, {rate.scope === 'sales' ? 'sales' : 'purchases'}
                  {rate.return_labels?.length ? `, ${returnLabelTitle(view.country)} ${rate.return_labels.map((l) => returnLabel(view.country, l)).join(', ')}` : ''}
                </p>
                {rate.applies_to?.length ? <p className="text-xs text-fg-muted">For {rate.applies_to.join('; ')}.</p> : null}
                <p className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-fg-subtle">
                  {rate.confidence ? <span>{CONFIDENCE_LABEL[rate.confidence] ?? rate.confidence}</span> : null}
                  {rate.verified_at ? <span>checked {rate.verified_at}</span> : null}
                  <span className="inline-flex items-center gap-1">
                    {rate.verified_by_adviser ? <BadgeCheck className="size-3.5 text-ok" aria-hidden="true" /> : null}
                    {rate.verified_by_adviser ? 'verified by an adviser' : 'not yet verified by an adviser'}
                  </span>
                  {rate.source_url ? (
                    <a href={rate.source_url} target="_blank" rel="noreferrer noopener" className="inline-flex items-center gap-1 underline decoration-line-strong underline-offset-4 hover:text-fg">
                      source
                      <ExternalLink className="size-3" aria-hidden="true" />
                    </a>
                  ) : null}
                </p>
              </div>
            ) : null}
            <Checkbox
              checked={inclusive}
              onChange={(e) => setInclusive(e.target.checked)}
              label={`Prices include this ${taxName}`}
              description="Used when a line does not say otherwise."
            />
          </>
        )}
        <p className="flex items-start gap-2 text-xs leading-5 text-fg-subtle">
          <Lock className="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
          <span>
            Codes of other countries (for example {view.country === 'AU' ? 'VAT15 from Bangladesh' : 'GST10 from Australia'}) cannot be added: tax is locked to your
            workspace’s country. If you sell abroad, use your own regime’s export or zero-rated code.
          </span>
        </p>
      </form>
    </Dialog>
  )
}

// ── registration ────────────────────────────────────────────────────────────────────────────

function RegistrationDialog({ view, onClose }: { view: WorkspaceTaxView; onClose: () => void }) {
  const toast = useToast()
  const written = useBooksWritten()
  const company = useCompany()
  const c = company.data
  const options = registrationOptions(view.regime)
  const [legalName, setLegalName] = useState(c?.legal_name ?? '')
  const [taxId, setTaxId] = useState(c?.tax_id ?? view.registration_id ?? '')
  const [status, setStatus] = useState<string>(c?.tax_status ?? view.registration_status ?? '')
  const [address, setAddress] = useState(c?.address ?? '')
  const idLabel = view.regime.registration?.id_label || 'Tax ID'
  const chosen = options.find((o) => o.value === status)
  const save = useOwletlyMutation(
    (cl) => {
      const patch: CompanyTaxPatch = { legal_name: legalName.trim(), tax_id: taxId.trim(), tax_status: status as CompanyTaxPatch['tax_status'], address: address.trim() }
      return books.updateCompanyTax(cl, patch)
    },
    {
      onSuccess: () => {
        written()
        toast.toast({ tone: 'ok', title: 'Registration saved', description: 'New documents use it from now on.' })
        onClose()
      },
    },
  )
  return (
    <Dialog
      open
      onClose={() => !save.isPending && onClose()}
      title="Tax registration"
      description={`How your business is registered for ${view.regime.tax_name} in ${countryName(view.country)}. It decides your invoice title and default code.`}
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={save.isPending}>
            Cancel
          </Button>
          <Button variant="primary" type="submit" form="registration-form" loading={save.isPending}>
            Save registration
          </Button>
        </>
      }
    >
      <form
        id="registration-form"
        onSubmit={(e) => {
          e.preventDefault()
          if (!save.isPending) save.mutate()
        }}
        className="flex flex-col gap-4"
      >
        {save.error ? <ProblemNotice error={save.error} compact /> : null}
        <Field label="Status" error={fieldError(save.error, 'tax_status')} help={chosen?.meaning}>
          <Select value={status} onChange={(e) => setStatus(e.target.value)} placeholder="Not declared" options={options.map((o) => ({ value: o.value, label: o.label }))} />
        </Field>
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Legal name" error={fieldError(save.error, 'legal_name')}>
            <Input value={legalName} onChange={(e) => setLegalName(e.target.value)} />
          </Field>
          <Field label={idLabel} help={view.regime.registration?.id_format} error={fieldError(save.error, 'tax_id')}>
            <Input value={taxId} onChange={(e) => setTaxId(e.target.value)} className="font-mono" inputMode="numeric" />
          </Field>
        </div>
        <Field label="Registered address" error={fieldError(save.error, 'address')}>
          <Textarea rows={2} value={address} onChange={(e) => setAddress(e.target.value)} />
        </Field>
        <p className="text-xs leading-5 text-fg-subtle">Only {countryName(view.country)}’s statuses are offered. This is not tax advice: confirm your status with your adviser.</p>
      </form>
    </Dialog>
  )
}

// ── edit an existing code (rate, code and scope stay fixed) ─────────────────────────────────

function TaxDialog({ tax, taxName, country, onClose }: { tax: Tax; taxName: string; country: string; onClose: () => void }) {
  const toast = useToast()
  const written = useBooksWritten()
  const accounts = useAccounts()
  const index = useAccountIndex()
  const [name, setName] = useState(tax.name)
  const [nameBn, setNameBn] = useState(tax.name_bn ?? '')
  const [inclusive, setInclusive] = useState(tax.inclusive)
  const [account, setAccount] = useState((tax.account_id && index.byId.get(tax.account_id)?.code) || '')
  const [mushak, setMushak] = useState(tax.mushak_code ?? '')
  const [archived, setArchived] = useState(Boolean(tax.archived_at))
  const save = useOwletlyMutation(
    (c) =>
      books.updateTax(c, tax.id, {
        name: name.trim(),
        name_bn: nameBn.trim(),
        inclusive,
        account_code: account || undefined,
        mushak_code: mushak.trim(),
        archived,
      }),
    {
      onSuccess: (t) => {
        written()
        toast.toast({ tone: 'ok', title: `Saved ${t.code}` })
        onClose()
      },
    },
  )
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (!save.isPending && name.trim()) save.mutate()
  }
  return (
    <Dialog
      open
      onClose={() => !save.isPending && onClose()}
      title={`Edit ${tax.code}`}
      description="The code, rate and scope stay fixed: posted documents use them, and the rate is your regime’s."
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={save.isPending}>
            Cancel
          </Button>
          <Button variant="primary" type="submit" form="tax-form" loading={save.isPending} disabled={!name.trim()}>
            Save tax
          </Button>
        </>
      }
    >
      <form id="tax-form" onSubmit={submit} className="flex flex-col gap-4">
        {save.error ? <ProblemNotice error={save.error} compact /> : null}
        <div className="grid gap-4 sm:grid-cols-3">
          <Field label="Code">
            <Input value={tax.code} disabled className="font-mono" />
          </Field>
          <Field label="Rate">
            <Input value={rateLabel(tax.rate_bps)} disabled className="text-right tabular-nums" />
          </Field>
          <Field label="Scope">
            <Input value={tax.scope === 'sales' ? 'Sales' : 'Purchases'} disabled />
          </Field>
        </div>
        <Field label="Name" required error={fieldError(save.error, 'name')}>
          <Input value={name} onChange={(e) => setName(e.target.value)} />
        </Field>
        <Field label="Name in Bengali" error={fieldError(save.error, 'name_bn')}>
          <Input lang="bn" value={nameBn} onChange={(e) => setNameBn(e.target.value)} className="text-[14px]" />
        </Field>
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label={`${taxName} account`} help={tax.scope === 'sales' ? 'Usually 2210' : 'Usually 1170'} error={fieldError(save.error, 'account_code')}>
            <AccountSelect
              accounts={accounts.data}
              by="code"
              types={tax.scope === 'sales' ? ['liability'] : ['asset']}
              value={account}
              onValueChange={(v) => setAccount(v)}
              placeholder="Default"
            />
          </Field>
          <Field label={returnLabelTitle(country)} help={country === 'BD' ? 'For example 9.1-note-4' : undefined} error={fieldError(save.error, 'mushak_code')}>
            <Input value={mushak} onChange={(e) => setMushak(e.target.value)} className="font-mono text-xs" />
          </Field>
        </div>
        <Checkbox checked={inclusive} onChange={(e) => setInclusive(e.target.checked)} label={`Prices include this ${taxName}`} description="Used when a line does not say otherwise." />
        <Checkbox checked={archived} onChange={(e) => setArchived(e.target.checked)} label="Archived" description="Hidden from new invoices and bills; old documents keep it." />
      </form>
    </Dialog>
  )
}
