import { BookOpen, CalendarCheck, ChartColumn, FilePlus, FileText, Landmark, Percent, ScrollText, SquarePen, Wallet } from 'lucide-react'
import { defineModule } from '../types'

/**
 * books — sola books (accounting). The sidebar lists one "Accounts" entry; the area's own tabs (BooksNav)
 * lead to the chart, journal, invoices, payments, bank, reports, taxes and periods. Every page is lazy so
 * books stays out of the main bundle.
 */
export default defineModule({
  id: 'books',
  nav: [
    {
      to: '/books',
      label: 'Accounts',
      icon: BookOpen,
      keywords: ['books', 'accounting', 'balances', 'cash', 'bkash', 'nagad', 'cod receivable', 'ledger'],
    },
    {
      to: '/books/accounts',
      label: 'Chart of accounts',
      icon: BookOpen,
      keywords: ['coa', 'accounts', 'chart'],
      paletteOnly: true,
    },
    {
      to: '/books/entries',
      label: 'Journal entries',
      icon: ScrollText,
      keywords: ['journal', 'entries', 'postings', 'reverse'],
      paletteOnly: true,
    },
    {
      to: '/books/entries/new',
      label: 'New journal entry',
      icon: SquarePen,
      keywords: ['manual entry', 'journal voucher', 'jv', 'adjustment'],
      paletteOnly: true,
    },
    {
      to: '/books/invoices',
      label: 'Invoices and bills',
      icon: FileText,
      keywords: ['invoice', 'bill', 'credit note', 'receivable'],
      paletteOnly: true,
    },
    {
      to: '/books/invoices/new',
      label: 'New invoice',
      icon: FilePlus,
      keywords: ['create invoice', 'vendor bill', 'wholesale'],
      paletteOnly: true,
    },
    {
      to: '/books/payments',
      label: 'Payments',
      icon: Wallet,
      keywords: ['payment', 'bkash', 'nagad', 'cod', 'advance', 'refund'],
      paletteOnly: true,
    },
    {
      to: '/books/bank',
      label: 'Bank reconciliation',
      icon: Landmark,
      keywords: ['bank', 'statement', 'reconcile', 'import'],
      paletteOnly: true,
    },
    {
      to: '/books/reports',
      label: 'Financial reports',
      icon: ChartColumn,
      keywords: ['p&l', 'profit and loss', 'balance sheet', 'trial balance', 'vat', 'mushak', 'ageing'],
      paletteOnly: true,
    },
    {
      to: '/books/reports/vat-summary',
      label: 'VAT summary (Mushak-9.1)',
      icon: Percent,
      keywords: ['vat', 'mushak', '9.1', 'nbr'],
      paletteOnly: true,
    },
    {
      to: '/books/taxes',
      label: 'Taxes',
      icon: Percent,
      keywords: ['vat rates', 'tax codes'],
      paletteOnly: true,
    },
    {
      to: '/books/periods',
      label: 'Fiscal periods',
      icon: CalendarCheck,
      keywords: ['lock', 'close month', 'fiscal year', 'period'],
      paletteOnly: true,
    },
  ],
  routes: [
    { path: 'books', lazy: () => import('./pages/Overview') },
    { path: 'books/accounts', lazy: () => import('./pages/Accounts') },
    { path: 'books/entries', lazy: () => import('./pages/Entries') },
    { path: 'books/entries/new', lazy: () => import('./pages/NewEntry') },
    { path: 'books/entries/:id', lazy: () => import('./pages/EntryDetail') },
    { path: 'books/invoices', lazy: () => import('./pages/Invoices') },
    { path: 'books/invoices/new', lazy: () => import('./pages/InvoiceForm') },
    { path: 'books/invoices/:id', lazy: () => import('./pages/InvoiceDetail') },
    {
      path: 'books/invoices/:id/edit',
      lazy: () => import('./pages/InvoiceForm'),
    },
    { path: 'books/payments', lazy: () => import('./pages/Payments') },
    { path: 'books/bank', lazy: () => import('./pages/Bank') },
    { path: 'books/bank/:id', lazy: () => import('./pages/Statement') },
    { path: 'books/reports', lazy: () => import('./pages/Reports') },
    { path: 'books/reports/:report', lazy: () => import('./pages/Reports') },
    { path: 'books/taxes', lazy: () => import('./pages/Taxes') },
    { path: 'books/periods', lazy: () => import('./pages/Periods') },
  ],
})
