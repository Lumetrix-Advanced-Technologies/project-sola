import { useMemo, type ReactNode } from 'react'
import { Download } from 'lucide-react'
import type { AccountType, AccountView } from '@owletly/sdk/modules/books'
import { Button, Input, Select, cn, type SelectProps } from '@owletly/ui'
import { csvFilename, downloadCsv, type CsvRow } from '../lib/csv'
import { formatRange, isDateString, rangePresets, todayDhaka, type DateString } from '../lib/dates'
import { ACCOUNT_TYPE, ACCOUNT_TYPES } from '../lib/labels'
import { useCompany } from '../lib/queries'

/**
 * Account picker: a native select grouped by type (fast with the keyboard, typing "11" jumps to 1101,
 * works on every phone). `value` is the account id unless `by="code"`.
 */
export function AccountSelect({
  accounts,
  value,
  onValueChange,
  by = 'id',
  types,
  filter,
  placeholder = 'Choose an account',
  ...rest
}: Omit<SelectProps, 'value' | 'onChange' | 'options' | 'children'> & {
  accounts: readonly AccountView[] | undefined
  value: string
  onValueChange: (value: string, account: AccountView | undefined) => void
  by?: 'id' | 'code'
  types?: AccountType[]
  filter?: (a: AccountView) => boolean
}) {
  const groups = useMemo(() => {
    const list = (accounts ?? []).filter((a) => !a.archived_at && (!types || types.includes(a.type)) && (!filter || filter(a)))
    return ACCOUNT_TYPES.filter((t) => !types || types.includes(t)).map((t) => ({
      type: t,
      items: list.filter((a) => a.type === t).sort((a, b) => a.code.localeCompare(b.code, undefined, { numeric: true })),
    }))
  }, [accounts, types, filter])
  const key = (a: AccountView) => (by === 'code' ? a.code : a.id)
  return (
    <Select
      {...rest}
      value={value}
      onChange={(e) => {
        const v = e.target.value
        onValueChange(
          v,
          (accounts ?? []).find((a) => key(a) === v),
        )
      }}
      placeholder={accounts ? placeholder : 'Loading accounts…'}
    >
      {groups
        .filter((g) => g.items.length)
        .map((g) => (
          <optgroup key={g.type} label={ACCOUNT_TYPE[g.type].plural}>
            {g.items.map((a) => (
              <option key={a.id} value={key(a)}>
                {a.code} {a.name}
              </option>
            ))}
          </optgroup>
        ))}
    </Select>
  )
}

/** A filter above a list: its small label over its control (the control carries the same id). */
export function FilterCell({ id, label, className, children }: { id: string; label: ReactNode; className?: string; children: ReactNode }) {
  return (
    <div className={className}>
      <label htmlFor={id} className="mb-1 block text-xs font-medium text-fg-muted">
        {label}
      </label>
      {children}
    </div>
  )
}

/** Date range for reports and lists: two date fields plus the shortcuts accountants use (fiscal year aware). */
export function DateRange({
  from,
  to,
  onChange,
  className,
  allowEmpty = false,
  idPrefix = 'range',
}: {
  from: DateString
  to: DateString
  onChange: (from: DateString, to: DateString) => void
  className?: string
  /** Lists may leave the range open ("any date"). */
  allowEmpty?: boolean
  idPrefix?: string
}) {
  const company = useCompany()
  const today = todayDhaka()
  const presets = rangePresets(today, company.data)
  const current = presets.find((p) => p.from === from && p.to === to)?.id ?? (allowEmpty && !from && !to ? 'any' : 'custom')
  const invalid = Boolean(from && to && from > to)
  return (
    <div className={cn('flex flex-wrap items-end gap-2', className)}>
      <FilterCell id={`${idPrefix}-preset`} label="Period" className="w-full min-[420px]:w-auto">
        <Select
          id={`${idPrefix}-preset`}
          value={current}
          className="min-[420px]:w-48"
          onChange={(e) => {
            const v = e.target.value
            if (v === 'any') onChange('', '')
            const p = presets.find((x) => x.id === v)
            if (p) onChange(p.from, p.to)
          }}
        >
          {allowEmpty ? <option value="any">Any date</option> : null}
          {presets.map((p) => (
            <option key={p.id} value={p.id}>
              {p.label}
            </option>
          ))}
          <option value="custom" disabled={current !== 'custom'}>
            Custom range
          </option>
        </Select>
      </FilterCell>
      <div className="flex min-w-0 flex-1 items-end gap-2 min-[420px]:flex-none">
        <FilterCell id={`${idPrefix}-from`} label="From" className="min-w-0 flex-1">
          <Input
            id={`${idPrefix}-from`}
            type="date"
            value={from}
            max={to || undefined}
            aria-invalid={invalid || undefined}
            onChange={(e) => onChange(e.target.value, to)}
            className="min-[420px]:w-40"
          />
        </FilterCell>
        <FilterCell id={`${idPrefix}-to`} label="To" className="min-w-0 flex-1">
          <Input
            id={`${idPrefix}-to`}
            type="date"
            value={to}
            min={from || undefined}
            aria-invalid={invalid || undefined}
            onChange={(e) => onChange(from, e.target.value)}
            className="min-[420px]:w-40"
          />
        </FilterCell>
      </div>
      {invalid ? (
        <p role="alert" className="w-full text-xs font-medium text-down">
          The start date is after the end date.
        </p>
      ) : null}
    </div>
  )
}

/** Single "as of" date for point-in-time reports (balance sheet, ageing). */
export function AsOfDate({
  value,
  onChange,
  id = 'as-of',
  label = 'As of',
}: {
  value: DateString
  onChange: (v: DateString) => void
  id?: string
  label?: string
}) {
  const today = todayDhaka()
  return (
    <div className="flex flex-wrap items-end gap-2">
      <FilterCell id={id} label={label}>
        <Input id={id} type="date" value={value} max={today} onChange={(e) => onChange(e.target.value)} className="w-44" />
      </FilterCell>
      {value !== today ? (
        <Button variant="ghost" onClick={() => onChange(today)}>
          Today
        </Button>
      ) : null}
    </div>
  )
}

/** Valid range or null (keeps half-typed dates from firing report queries). */
export function validRange(from: string, to: string): { from: DateString; to: DateString } | null {
  return isDateString(from) && isDateString(to) && from <= to ? { from, to } : null
}

export function rangeLabel(from: string, to: string): string {
  return isDateString(from) && isDateString(to) ? formatRange(from, to) : ''
}

/** CSV export button: rows are built only when clicked. */
export function CsvButton({
  report,
  parts = [],
  rows,
  disabled,
  children = 'Export CSV',
}: {
  report: string
  parts?: string[]
  rows: () => CsvRow[]
  disabled?: boolean
  children?: ReactNode
}) {
  return (
    <Button variant="secondary" icon={<Download />} disabled={disabled} onClick={() => downloadCsv(csvFilename(report, ...parts), rows())}>
      {children}
    </Button>
  )
}
