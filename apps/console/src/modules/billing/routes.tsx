import { Blocks, FileText, LayoutGrid, Receipt } from 'lucide-react'
import { defineModule } from '../types'

/**
 * billing — the workspace's owletly plan, subscription and invoices (ADR-0021 Flow A: the merchant pays owletly).
 * Bangladesh pays a monthly invoice by bKash; other countries pay by card through Stripe. Listed under the owletly
 * parent in the sidebar (for roles that can read billing), in the account menu and the command palette, and reached
 * from the console-wide billing banner. Part of the owletly parent (`productOf('billing')` is `platform`).
 */
export default defineModule({
  id: 'billing',
  order: 1,
  nav: [
    {
      to: '/billing',
      label: 'Plan & billing',
      icon: Receipt,
      keywords: ['subscription', 'plan', 'invoice', 'pay Owletly', 'upgrade', 'trial', 'cancel plan'],
    },
    {
      to: '/billing/modules',
      label: 'Choose modules',
      icon: Blocks,
      keywords: ['modules', 'upgrade', 'pricing', 'add module', 'remove module', 'downgrade', 'configurator', 'owlEDU'],
      paletteOnly: true,
    },
    { to: '/billing/plans', label: 'Choose a plan', icon: LayoutGrid, keywords: ['plans', 'legacy plans'], paletteOnly: true },
    { to: '/billing/invoices', label: 'Owletly invoices', icon: FileText, keywords: ['invoice', 'receipt', 'billing history'], paletteOnly: true },
  ],
  routes: [
    { path: 'billing', lazy: () => import('./pages/Billing') },
    { path: 'billing/modules', lazy: () => import('./pages/Modules') },
    { path: 'billing/plans', lazy: () => import('./pages/Plans') },
    { path: 'billing/invoices', lazy: () => import('./pages/Invoices') },
    { path: 'billing/invoices/:invoiceId', lazy: () => import('./pages/InvoiceDetail') },
  ],
})
