import { useState, type FormEvent } from 'react'
import { Pencil, Plus } from 'lucide-react'
import { books, type Tax, type TaxScope } from '@sola/sdk/modules/books'
import { useSolaMutation } from '@sola/sdk/react'
import { Badge, Button, Checkbox, Dialog, Field, IconButton, Input, Select, Skeleton, Switch, Tooltip, cn, useToast } from '@sola/ui'
import { AccountSelect } from '../components/controls'
import { BooksPage, Bn, Note, Panel, SectionTitle } from '../components/ui'
import { formatRate, mushakNote } from '../lib/labels'
import { PERM, usePermissions } from '../lib/permissions'
import { ProblemNotice, fieldError } from '../lib/problem'
import { useAccountIndex, useAccounts, useBooksWritten, useTaxes } from '../lib/queries'

const SCOPES: { scope: TaxScope; title: string; hint: string }[] = [
  {
    scope: 'sales',
    title: 'Sales VAT (output)',
    hint: 'Charged on what you sell; reported in Mushak-9.1 part 3.',
  },
  {
    scope: 'purchase',
    title: 'Purchase VAT (input)',
    hint: 'Paid on what you buy; claimed as input credit in part 4.',
  },
]

/** VAT codes for Bangladesh (Mushak-9.1 notes). Codes and rates are fixed once created; archive instead. */
export function Component() {
  const perms = usePermissions()
  const taxes = useTaxes()
  const index = useAccountIndex()
  const [edit, setEdit] = useState<Tax | 'new' | null>(null)
  const [showArchived, setShowArchived] = useState(false)
  const can = perms.can(PERM.settings)
  const list = (taxes.data ?? []).filter((t) => showArchived || !t.archived_at)
  return (
    <BooksPage
      title="Taxes"
      description="VAT rates used on invoices and bills. Each code reports under a Mushak-9.1 note, so the VAT summary lines up with the return you file."
      actions={
        can ? (
          <Button variant="primary" icon={<Plus />} onClick={() => setEdit('new')}>
            New tax
          </Button>
        ) : null
      }
    >
      <div className="mb-4 flex justify-end">
        <label className="flex items-center gap-2 text-sm text-fg-muted">
          <Switch checked={showArchived} onCheckedChange={setShowArchived} tone="product" size="sm" />
          Show archived
        </label>
      </div>
      {taxes.isError ? (
        <ProblemNotice error={taxes.error} title="Taxes could not be loaded" onRetry={() => void taxes.refetch()} />
      ) : (
        <div className="flex flex-col gap-8">
          {SCOPES.map((s) => {
            const rows = list.filter((t) => t.scope === s.scope).sort((a, b) => b.rate_bps - a.rate_bps || a.code.localeCompare(b.code))
            return (
              <section key={s.scope} aria-labelledby={`tax-${s.scope}`}>
                <SectionTitle id={`tax-${s.scope}`} aside={<span className="text-sm text-fg-subtle">{s.hint}</span>} className="mb-3">
                  {s.title}
                </SectionTitle>
                <Panel className="overflow-hidden">
                  <div className="sola-scroll overflow-x-auto">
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
                            Mushak-9.1
                          </th>
                          <th scope="col" className="h-9 w-12 px-2">
                            <span className="sr-only">Edit</span>
                          </th>
                        </tr>
                      </thead>
                      <tbody>
                        {taxes.isPending
                          ? Array.from({ length: 3 }, (_, i) => (
                              <tr key={i} className="border-b border-line">
                                <td colSpan={6} className="px-4 py-3">
                                  <Skeleton className="h-4 w-2/3" />
                                </td>
                              </tr>
                            ))
                          : rows.map((t) => {
                              const acc = t.account_id ? index.byId.get(t.account_id) : undefined
                              return (
                                <tr key={t.id} className={cn('border-b border-line last:border-0', t.archived_at && 'text-fg-subtle')}>
                                  <td className="px-4 py-2.5">
                                    <span className="mr-2 font-mono text-xs text-fg-subtle">{t.code}</span>
                                    <span className="text-fg">{t.name}</span>
                                    {t.archived_at ? (
                                      <Badge tone="neutral" className="ml-2">
                                        Archived
                                      </Badge>
                                    ) : null}
                                    {t.name_bn ? (
                                      <span className="block">
                                        <Bn className="text-fg-subtle">{t.name_bn}</Bn>
                                      </span>
                                    ) : null}
                                  </td>
                                  <td className="px-4 py-2.5 text-right tabular-nums">{t.rate_bps ? formatRate(t.rate_bps) : '0%'}</td>
                                  <td className="hidden px-4 py-2.5 text-fg-muted md:table-cell">{t.inclusive ? 'VAT included' : 'VAT added on top'}</td>
                                  <td className="hidden px-4 py-2.5 text-fg-muted md:table-cell">
                                    {acc ? `${acc.code} ${acc.name}` : t.rate_bps ? '—' : 'Nothing to post'}
                                  </td>
                                  <td className="px-4 py-2.5 text-fg-muted">{mushakNote(t.mushak_code)}</td>
                                  <td className="px-2 py-1.5 text-right">
                                    {can ? (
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
                        {!taxes.isPending && rows.length === 0 ? (
                          <tr>
                            <td colSpan={6} className="px-4 py-6 text-center text-sm text-fg-muted">
                              No {s.scope} taxes.
                            </td>
                          </tr>
                        ) : null}
                      </tbody>
                    </table>
                  </div>
                </Panel>
              </section>
            )
          })}
          {!perms.loading && !can ? <Note>Only roles that manage books settings can add or change taxes.</Note> : null}
        </div>
      )}
      {edit ? <TaxDialog tax={edit === 'new' ? null : edit} onClose={() => setEdit(null)} /> : null}
    </BooksPage>
  )
}

function TaxDialog({ tax, onClose }: { tax: Tax | null; onClose: () => void }) {
  const toast = useToast()
  const written = useBooksWritten()
  const accounts = useAccounts()
  const index = useAccountIndex()
  const [code, setCode] = useState(tax?.code ?? '')
  const [name, setName] = useState(tax?.name ?? '')
  const [nameBn, setNameBn] = useState(tax?.name_bn ?? '')
  const [rate, setRate] = useState(tax ? String(tax.rate_bps / 100) : '15')
  const [scope, setScope] = useState<TaxScope>(tax?.scope ?? 'sales')
  const [inclusive, setInclusive] = useState(tax?.inclusive ?? false)
  const [account, setAccount] = useState((tax?.account_id && index.byId.get(tax.account_id)?.code) || '')
  const [mushak, setMushak] = useState(tax?.mushak_code ?? '')
  const [archived, setArchived] = useState(Boolean(tax?.archived_at))
  const rateBps = Math.round(Number(rate) * 100)
  const rateOk = rate.trim() !== '' && Number.isFinite(Number(rate)) && rateBps >= 0 && rateBps <= 10000
  const save = useSolaMutation(
    (c) =>
      tax
        ? books.updateTax(c, tax.id, {
            name: name.trim(),
            name_bn: nameBn.trim(),
            inclusive,
            account_code: account || undefined,
            mushak_code: mushak.trim(),
            archived,
          })
        : books.createTax(c, {
            code: code.trim().toUpperCase(),
            name: name.trim(),
            name_bn: nameBn.trim() || undefined,
            rate_bps: rateBps,
            scope,
            inclusive,
            account_code: account || undefined,
            mushak_code: mushak.trim() || undefined,
          }),
    {
      onSuccess: (t) => {
        written()
        toast.toast({
          tone: 'ok',
          title: tax ? `Saved ${t.code}` : `Added ${t.code}`,
        })
        onClose()
      },
    },
  )
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (!save.isPending && name.trim() && (tax || (code.trim() && rateOk))) save.mutate()
  }
  return (
    <Dialog
      open
      onClose={() => !save.isPending && onClose()}
      title={tax ? `Edit ${tax.code}` : 'New tax'}
      description={
        tax ? 'The code, rate and scope stay fixed because posted documents use them. For a new rate, add a new tax and archive this one.' : undefined
      }
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={save.isPending}>
            Cancel
          </Button>
          <Button variant="primary" type="submit" form="tax-form" loading={save.isPending} disabled={!name.trim() || (!tax && (!code.trim() || !rateOk))}>
            {tax ? 'Save tax' : 'Add tax'}
          </Button>
        </>
      }
    >
      <form id="tax-form" onSubmit={submit} className="flex flex-col gap-4">
        {save.error ? <ProblemNotice error={save.error} compact /> : null}
        <div className="grid gap-4 sm:grid-cols-3">
          <Field label="Code" required={!tax} error={fieldError(save.error, 'code')}>
            <Input value={code} disabled={Boolean(tax)} onChange={(e) => setCode(e.target.value)} placeholder="VAT10" className="font-mono" />
          </Field>
          <Field label="Rate (%)" required={!tax} error={!rateOk && rate.trim() ? 'Between 0 and 100.' : fieldError(save.error, 'rate_bps')}>
            <Input value={rate} disabled={Boolean(tax)} inputMode="decimal" onChange={(e) => setRate(e.target.value)} className="text-right tabular-nums" />
          </Field>
          <Field label="Scope" error={fieldError(save.error, 'scope')}>
            <Select
              value={scope}
              disabled={Boolean(tax)}
              onChange={(e) => setScope(e.target.value as TaxScope)}
              options={[
                { value: 'sales', label: 'Sales' },
                { value: 'purchase', label: 'Purchases' },
              ]}
            />
          </Field>
        </div>
        <Field label="Name" required error={fieldError(save.error, 'name')}>
          <Input value={name} onChange={(e) => setName(e.target.value)} placeholder="VAT 10% (truncated base)" />
        </Field>
        <Field label="Name in Bengali" error={fieldError(save.error, 'name_bn')}>
          <Input lang="bn" value={nameBn} onChange={(e) => setNameBn(e.target.value)} className="text-[14px]" />
        </Field>
        <div className="grid gap-4 sm:grid-cols-2">
          <Field
            label="VAT account"
            help={scope === 'sales' ? 'Usually 2210 VAT output payable' : 'Usually 1170 VAT input'}
            error={fieldError(save.error, 'account_code')}
          >
            <AccountSelect
              accounts={accounts.data}
              by="code"
              types={scope === 'sales' ? ['liability'] : ['asset']}
              value={account}
              onValueChange={(v) => setAccount(v)}
              placeholder="Default"
            />
          </Field>
          <Field label="Mushak-9.1 note" help="For example 9.1-note-4" error={fieldError(save.error, 'mushak_code')}>
            <Input value={mushak} onChange={(e) => setMushak(e.target.value)} className="font-mono text-xs" />
          </Field>
        </div>
        <Checkbox
          checked={inclusive}
          onChange={(e) => setInclusive(e.target.checked)}
          label="Prices include this VAT"
          description="Used when a line does not say otherwise."
        />
        {tax ? (
          <Checkbox
            checked={archived}
            onChange={(e) => setArchived(e.target.checked)}
            label="Archived"
            description="Hidden from new invoices and bills; old documents keep it."
          />
        ) : null}
      </form>
    </Dialog>
  )
}
