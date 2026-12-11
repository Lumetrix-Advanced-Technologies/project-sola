import { Blocks, Coins, FileText, LayoutGrid, Layers, Receipt } from 'lucide-react'
import { defineModule } from '../types'

/**
 * billing — the workspace's owletly plan, subscription and invoices (ADR-0021 Flow A: the merchant pays owletly), and
 * its action tokens (ADR-0027: the prepaid balance, packs, usage and statement) and the product plans to compare.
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
      to: '/billing/tokens',
      label: 'Action tokens',
      icon: Coins,
      keywords: ['tokens', 'balance', 'top up', 'token pack', 'usage', 'AI chats', 'statement', 'pay as you go', 'credits'],
      // reached from Plan & billing (its token card), the balance notice and the palette: the sidebar foot stays short
      paletteOnly: true,
    },
    {
      to: '/billing/products',
      label: 'Plans',
      icon: Layers,
      keywords: ['plans', 'free start', 'pay as you go', 'keeper', 'keeper pro', 'erp', 'pricing', 'compare plans', 'bundles'],
      paletteOnly: true,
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
    { path: 'billing/tokens', lazy: () => import('./pages/Tokens') },
    { path: 'billing/products', lazy: () => import('./pages/Products') },
    { path: 'billing/modules', lazy: () => import('./pages/Modules') },
    { path: 'billing/plans', lazy: () => import('./pages/Plans') },
    { path: 'billing/invoices', lazy: () => import('./pages/Invoices') },
    { path: 'billing/invoices/:invoiceId', lazy: () => import('./pages/InvoiceDetail') },
  ],
})
