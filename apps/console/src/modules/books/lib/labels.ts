import { Ban, CircleCheck, CircleDashed, CircleDot, CircleSlash, FilePen, FileCheck2, Link2, RotateCcw, Undo2, type LucideIcon } from 'lucide-react'
import type { Tone } from '@owletly/ui'
import type {
  AccountType,
  AgeBucket,
  EntryState,
  InvoiceKind,
  InvoiceState,
  JournalType,
  PaymentDirection,
  PaymentMethod,
  StatementLineState,
} from '@owletly/sdk/modules/books'

export const ACCOUNT_TYPES: AccountType[] = ['asset', 'liability', 'equity', 'income', 'expense']

export const ACCOUNT_TYPE: Record<AccountType, { label: string; plural: string; hint: string; normal: 'debit' | 'credit' }> = {
  asset: {
    label: 'Asset',
    plural: 'Assets',
    hint: 'What the business owns or is owed',
    normal: 'debit',
  },
  liability: {
    label: 'Liability',
    plural: 'Liabilities',
    hint: 'What the business owes',
    normal: 'credit',
  },
  equity: {
    label: 'Equity',
    plural: 'Equity',
    hint: 'Owner’s stake and retained earnings',
    normal: 'credit',
  },
  income: {
    label: 'Income',
    plural: 'Income',
    hint: 'Revenue and other income',
    normal: 'credit',
  },
  expense: {
    label: 'Expense',
    plural: 'Expenses',
    hint: 'Cost of sales and running costs',
    normal: 'debit',
  },
}

/** Subtypes merchants recognise; anything else is shown as words. */
const SUBTYPE: Record<string, string> = {
  cash: 'Cash',
  bank: 'Bank',
  wallet: 'Mobile wallet',
  receivable: 'Receivable',
  courier_receivable: 'Courier COD receivable',
  courier_clearing: 'Courier payouts in transit',
  gateway_clearing: 'Gateway clearing',
  inventory: 'Inventory',
  prepayment: 'Prepayment',
  tax_input: 'VAT input',
  tax_output: 'VAT output',
  tax_prepaid: 'Advance tax',
  tax_withholding: 'Tax withheld',
  deposit: 'Deposit',
  fixed_asset: 'Fixed asset',
  accumulated_depreciation: 'Accumulated depreciation',
  payable: 'Payable',
  grni: 'Goods received not invoiced',
  courier_payable: 'Courier payable',
  customer_advances: 'Customer advances',
  refund_payable: 'Refunds payable',
  accrued: 'Accrued',
  loan: 'Loan',
  equity: 'Capital',
  drawings: 'Drawings',
  retained_earnings: 'Retained earnings',
  opening_balance: 'Opening balance',
  revenue: 'Revenue',
  discount: 'Discounts',
  delivery_income: 'Delivery income',
  other_income: 'Other income',
  fx_gain: 'FX gain',
  cogs: 'Cost of goods sold',
  delivery_expense: 'Delivery expense',
  cod_charge: 'COD charge',
  rto_loss: 'Refusal & return losses',
  inventory_writeoff: 'Inventory write-off',
  advertising: 'Advertising',
  gateway_fees: 'Gateway fees',
  bank_charges: 'Bank charges',
  payroll: 'Payroll',
  rent: 'Rent',
  utilities: 'Utilities',
  packaging: 'Packaging',
  software: 'Software',
  depreciation: 'Depreciation',
  other_expense: 'Other expense',
  fx_loss: 'FX loss',
  rounding: 'Rounding',
}

export function words(s: string): string {
  const t = s.replace(/[_.]+/g, ' ').trim()
  return t ? t.charAt(0).toUpperCase() + t.slice(1) : t
}

export function subtypeLabel(subtype: string): string {
  return SUBTYPE[subtype] ?? words(subtype)
}

/** Subtypes we suggest when creating an account, per type. */
export const SUBTYPE_OPTIONS: Record<AccountType, string[]> = {
  asset: [
    'cash',
    'bank',
    'wallet',
    'receivable',
    'courier_receivable',
    'inventory',
    'prepayment',
    'deposit',
    'fixed_asset',
    'accumulated_depreciation',
    'tax_input',
  ],
  liability: ['payable', 'accrued', 'loan', 'customer_advances', 'refund_payable', 'tax_output', 'tax_withholding'],
  equity: ['equity', 'drawings', 'retained_earnings'],
  income: ['revenue', 'delivery_income', 'discount', 'other_income'],
  expense: [
    'cogs',
    'advertising',
    'delivery_expense',
    'payroll',
    'rent',
    'utilities',
    'packaging',
    'software',
    'bank_charges',
    'gateway_fees',
    'depreciation',
    'other_expense',
  ],
}

export const JOURNAL_TYPE: Record<JournalType, string> = {
  sale: 'Sales',
  purchase: 'Purchases',
  bank: 'Bank',
  cash: 'Cash',
  wallet: 'Wallets',
  cod: 'Courier COD',
  general: 'Miscellaneous',
}

/** Where an entry came from, in plain words. */
const SOURCE_TYPE: Record<string, string> = {
  manual: 'Manual entry',
  invoice: 'Invoice',
  credit_note: 'Credit note',
  bill: 'Vendor bill',
  bill_refund: 'Bill refund',
  payment: 'Payment',
  allocation: 'Allocation',
  cogs: 'Cost of goods',
  cogs_return: 'Goods returned',
  reversal: 'Reversal',
  opening_balance: 'Opening balance',
  bank_statement: 'Bank statement',
  cod: 'COD collection',
  return_fee: 'Return fee',
  settlement: 'Courier settlement',
  advance: 'Advance',
  refund: 'Refund',
  forfeit: 'Forfeited advance',
  goods_received: 'Goods received',
  write_off: 'Write-off',
  payment_refund: 'Payment refund',
  advance_forfeit: 'Forfeited advance',
  fx_difference: 'Exchange difference',
}

export function sourceTypeLabel(t: string): string {
  return SOURCE_TYPE[t] ?? words(t)
}

/** "system:consumer:books__invoice_on_dispatch" → "Automatic (invoice on dispatch)". */
export function createdByLabel(createdBy: string): string {
  if (!createdBy) return '—'
  const user = /^user:\S+\s+\((.+)\)$/.exec(createdBy)
  if (user) return user[1]!
  if (/^user:/.test(createdBy)) return 'A team member'
  if (/(^|[:.])seed$/.test(createdBy)) return 'Sample data'
  if (createdBy.startsWith('system:consumer:')) {
    const h = createdBy.slice('system:consumer:'.length).replace(/^[a-z]+__/, '')
    return `Automatic (${words(h).toLowerCase()})`
  }
  if (createdBy.startsWith('system:')) return `System (${words(createdBy.slice(7)).toLowerCase()})`
  return createdBy
}

export const ENTRY_STATE: Record<EntryState, { label: string; tone: Tone; icon: LucideIcon }> = {
  posted: { label: 'Posted', tone: 'ok', icon: CircleCheck },
  reversed: { label: 'Reversed', tone: 'neutral', icon: RotateCcw },
}

export const INVOICE_KIND: Record<InvoiceKind, { label: string; short: string; plural: string; customer: boolean }> = {
  out_invoice: {
    label: 'Customer invoice',
    short: 'Invoice',
    plural: 'Customer invoices',
    customer: true,
  },
  out_refund: {
    label: 'Credit note',
    short: 'Credit note',
    plural: 'Credit notes',
    customer: true,
  },
  in_invoice: {
    label: 'Vendor bill',
    short: 'Bill',
    plural: 'Vendor bills',
    customer: false,
  },
  in_refund: {
    label: 'Bill refund',
    short: 'Bill refund',
    plural: 'Bill refunds',
    customer: false,
  },
}

export const INVOICE_STATE: Record<InvoiceState, { label: string; tone: Tone; icon: LucideIcon; hint: string }> = {
  draft: {
    label: 'Draft',
    tone: 'neutral',
    icon: FilePen,
    hint: 'Not posted yet: no number, nothing in the ledger',
  },
  posted: {
    label: 'Open',
    tone: 'info',
    icon: FileCheck2,
    hint: 'Posted and waiting for payment',
  },
  partial: {
    label: 'Partly paid',
    tone: 'degraded',
    icon: CircleDot,
    hint: 'Some of it is paid',
  },
  paid: { label: 'Paid', tone: 'ok', icon: CircleCheck, hint: 'Fully settled' },
  credited: {
    label: 'Credited',
    tone: 'neutral',
    icon: Undo2,
    hint: 'Settled by credit notes',
  },
  cancelled: {
    label: 'Cancelled',
    tone: 'neutral',
    icon: Ban,
    hint: 'Cancelled; its entry was reversed',
  },
}

export const INVOICE_STATES: InvoiceState[] = ['draft', 'posted', 'partial', 'paid', 'credited', 'cancelled']

export const PAYMENT_METHOD: Record<PaymentMethod, string> = {
  cash: 'Cash',
  bank: 'Bank transfer',
  bkash: 'bKash',
  nagad: 'Nagad',
  cod_courier: 'Courier COD',
  card: 'Card',
}

export const PAYMENT_METHODS: PaymentMethod[] = ['cash', 'bank', 'bkash', 'nagad', 'cod_courier', 'card']

export const DIRECTION: Record<PaymentDirection, string> = {
  inbound: 'Money in',
  outbound: 'Money out',
}

export const LINE_STATE: Record<StatementLineState, { label: string; tone: Tone; icon: LucideIcon }> = {
  unmatched: { label: 'To reconcile', tone: 'degraded', icon: CircleDashed },
  reconciled: { label: 'Reconciled', tone: 'ok', icon: Link2 },
  ignored: { label: 'Ignored', tone: 'neutral', icon: CircleSlash },
}

export const AGE_BUCKET: Record<AgeBucket, string> = {
  current: 'Not yet due',
  '1_30': '1–30 days',
  '31_60': '31–60 days',
  '61_90': '61–90 days',
  '90_plus': 'Over 90 days',
}

export const AGE_BUCKETS: AgeBucket[] = ['current', '1_30', '31_60', '61_90', '90_plus']

/** 1500 → "15%" · 750 → "7.5%". */
export function formatRate(bps: number): string {
  const v = bps / 100
  return `${Number.isInteger(v) ? v : v.toFixed(2).replace(/0+$/, '')}%`
}

/** "9.1-note-4" → "Note 4". */
export function mushakNote(code: string): string {
  const m = /note-(\d+)/i.exec(code)
  return m ? `Note ${m[1]}` : code || '—'
}

/** Entry source types owned by a document: the generic reverse refuses them (server: documentSourceTypes). */
export const DOCUMENT_SOURCE_TYPES = new Set([
  'invoice',
  'credit_note',
  'bill',
  'bill_refund',
  'payment',
  'payment_refund',
  'allocation',
  'advance_forfeit',
  'cogs',
  'fx_difference',
  'bank_statement',
])

/** Source types offered as a journal filter, in the order an accountant thinks of them. */
export const SOURCE_TYPE_FILTERS = [
  'manual',
  'invoice',
  'credit_note',
  'bill',
  'payment',
  'allocation',
  'cogs',
  'cogs_return',
  'cod',
  'settlement',
  'return_fee',
  'advance',
  'refund',
  'reversal',
  'bank_statement',
  'opening_balance',
]

/** Where an entry's source lives in the console (null when there is no page for it). */
export function sourceLink(e: { source_type: string; source_id: string | null; source_ref: string | null; source_module: string }): string | null {
  if (e.source_id && ['invoice', 'credit_note', 'bill', 'bill_refund'].includes(e.source_type)) return `/books/invoices/${e.source_id}`
  if (e.source_id && ['payment', 'payment_refund'].includes(e.source_type)) return `/books/payments?id=${e.source_id}`
  const m = /^order:([0-9a-f-]{36})/i.exec(e.source_ref ?? '')
  if (m) return `/sales/orders/${m[1]}`
  return null
}
