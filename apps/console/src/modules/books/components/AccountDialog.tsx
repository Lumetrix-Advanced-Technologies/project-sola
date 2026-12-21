import { useState, type FormEvent } from 'react'
import { books, type AccountType, type AccountView } from '@owletly/sdk/modules/books'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { Button, Checkbox, Dialog, Field, Input, Select, Textarea, useToast } from '@owletly/ui'
import { ACCOUNT_TYPE, ACCOUNT_TYPES, SUBTYPE_OPTIONS, subtypeLabel } from '../lib/labels'
import { ProblemNotice, fieldError } from '../lib/problem'
import { useBooksWritten } from '../lib/queries'
import { AccountSelect } from './controls'

/** Create an account, or edit one (code and type are fixed once created; the server refuses changes). */
export function AccountDialog({
  open,
  onClose,
  account,
  accounts,
  defaultType = 'asset',
}: {
  open: boolean
  onClose: () => void
  /** Edit this one; omit to create. */
  account?: AccountView | null
  accounts: AccountView[] | undefined
  defaultType?: AccountType
}) {
  if (!open) return null
  return <AccountDialogBody onClose={onClose} account={account ?? null} accounts={accounts} defaultType={defaultType} />
}

function AccountDialogBody({
  onClose,
  account,
  accounts,
  defaultType,
}: {
  onClose: () => void
  account: AccountView | null
  accounts: AccountView[] | undefined
  defaultType: AccountType
}) {
  const toast = useToast()
  const written = useBooksWritten()
  const editing = Boolean(account)
  const [code, setCode] = useState(account?.code ?? '')
  const [name, setName] = useState(account?.name ?? '')
  const [nameBn, setNameBn] = useState(account?.name_bn ?? '')
  const [type, setType] = useState<AccountType>(account?.type ?? defaultType)
  const [subtype, setSubtype] = useState(account?.subtype ?? '')
  const [parent, setParent] = useState(account?.parent_id ?? '')
  const [reconcilable, setReconcilable] = useState(account?.reconcilable ?? false)
  const [description, setDescription] = useState(account?.description ?? '')

  const save = useOwletlyMutation(
    (c) =>
      account
        ? books.updateAccount(c, account.id, {
            name: name.trim(),
            name_bn: nameBn.trim(),
            subtype: subtype.trim(),
            parent_id: parent || null,
            reconcilable,
            description: description.trim(),
          })
        : books.createAccount(c, {
            code: code.trim(),
            name: name.trim(),
            name_bn: nameBn.trim() || undefined,
            type,
            subtype: subtype.trim() || undefined,
            parent_id: parent || null,
            reconcilable,
            description: description.trim() || undefined,
          }),
    {
      onSuccess: (a) => {
        written()
        toast.toast({
          tone: 'ok',
          title: editing ? `Saved ${a.code} ${a.name}` : `Added ${a.code} ${a.name}`,
        })
        onClose()
      },
    },
  )

  const subtypes = SUBTYPE_OPTIONS[type]
  const customSubtype = subtype !== '' && !subtypes.includes(subtype)
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (!save.isPending) save.mutate()
  }
  const err = save.error
  const canSave = name.trim() !== '' && (editing || code.trim() !== '')

  return (
    <Dialog
      open
      onClose={() => !save.isPending && onClose()}
      title={editing ? `Edit ${account?.code}` : 'New account'}
      description={
        editing
          ? 'The code and type stay as they are: entries already reference them.'
          : 'Codes are numbers by convention: 1xxx assets, 2xxx liabilities, 3xxx equity, 4xxx income, 5–6xxx expenses.'
      }
      size="md"
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={save.isPending}>
            Cancel
          </Button>
          <Button variant="primary" type="submit" form="account-form" loading={save.isPending} disabled={!canSave}>
            {editing ? 'Save account' : 'Add account'}
          </Button>
        </>
      }
    >
      <form id="account-form" onSubmit={submit} className="flex flex-col gap-4">
        {err ? <ProblemNotice error={err} compact /> : null}
        <div className="grid gap-4 sm:grid-cols-[140px_1fr]">
          <Field label="Code" required={!editing} error={fieldError(err, 'code')}>
            <Input value={code} onChange={(e) => setCode(e.target.value)} disabled={editing} inputMode="numeric" autoComplete="off" placeholder="1112" />
          </Field>
          <Field label="Type" error={fieldError(err, 'type')}>
            <Select
              value={type}
              disabled={editing}
              onChange={(e) => {
                setType(e.target.value as AccountType)
                setSubtype('')
                setParent('')
              }}
              options={ACCOUNT_TYPES.map((t) => ({
                value: t,
                label: `${ACCOUNT_TYPE[t].label} (${ACCOUNT_TYPE[t].normal} balance)`,
              }))}
            />
          </Field>
        </div>
        <Field label="Name" required error={fieldError(err, 'name')}>
          <Input value={name} onChange={(e) => setName(e.target.value)} placeholder="Bank — Brac Bank current account" autoComplete="off" />
        </Field>
        <Field label="Name in Bengali" help="Shown to Bengali-speaking staff and on Bengali reports." error={fieldError(err, 'name_bn')}>
          <Input
            lang="bn"
            value={nameBn}
            onChange={(e) => setNameBn(e.target.value)}
            placeholder="ব্যাংক — ব্র্যাক ব্যাংক চলতি হিসাব"
            autoComplete="off"
            className="text-[14px]"
          />
        </Field>
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="Kind" help="Automation and the overview group accounts by kind." error={fieldError(err, 'subtype')}>
            <Select value={customSubtype ? '__custom' : subtype} onChange={(e) => e.target.value !== '__custom' && setSubtype(e.target.value)}>
              <option value="">None</option>
              {subtypes.map((s) => (
                <option key={s} value={s}>
                  {subtypeLabel(s)}
                </option>
              ))}
              {customSubtype ? <option value="__custom">{subtypeLabel(subtype)}</option> : null}
            </Select>
          </Field>
          <Field label="Parent account" help="Optional. Groups it under another account of the same type." error={fieldError(err, 'parent_id')}>
            <AccountSelect
              accounts={accounts}
              types={[type]}
              filter={(a) => a.id !== account?.id}
              value={parent}
              onValueChange={(v) => setParent(v)}
              placeholder="No parent"
            />
          </Field>
        </div>
        <Checkbox
          checked={reconcilable}
          onChange={(e) => setReconcilable(e.target.checked)}
          label="Reconcilable"
          description="Bank, wallet and receivable accounts whose lines are matched against statements."
        />
        <Field label="Notes" error={fieldError(err, 'description')}>
          <Textarea rows={2} value={description} onChange={(e) => setDescription(e.target.value)} />
        </Field>
      </form>
    </Dialog>
  )
}
