import { FileText, LayoutGrid, Receipt } from 'lucide-react'
import { defineModule } from '../types'

/**
 * billing — the workspace's Sola plan, subscription and invoices (ADR-0021 Flow A: the merchant pays Sola).
 * Bangladesh pays a monthly invoice by bKash; other countries pay by card through Stripe. Reached from the account
 * menu ("Plan & billing") and the command palette, and from the console-wide billing banner; not a sidebar product.
 * Part of the parent sola family (`productOf('billing')` is `platform`).
 */
export default defineModule({
  id: 'billing',
  nav: [
    {
      to: '/billing',
      label: 'Plan & billing',
      icon: Receipt,
      keywords: ['subscription', 'plan', 'invoice', 'pay sola', 'upgrade', 'trial', 'cancel plan'],
      paletteOnly: true,
    },
    { to: '/billing/plans', label: 'Choose a plan', icon: LayoutGrid, keywords: ['upgrade', 'pricing', 'plans', 'downgrade'], paletteOnly: true },
    { to: '/billing/invoices', label: 'Sola invoices', icon: FileText, keywords: ['invoice', 'receipt', 'billing history'], paletteOnly: true },
  ],
  routes: [
    { path: 'billing', lazy: () => import('./pages/Billing') },
    { path: 'billing/plans', lazy: () => import('./pages/Plans') },
    { path: 'billing/invoices', lazy: () => import('./pages/Invoices') },
    { path: 'billing/invoices/:invoiceId', lazy: () => import('./pages/InvoiceDetail') },
  ],
})
