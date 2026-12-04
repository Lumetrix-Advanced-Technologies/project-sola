import { ArrowLeftRight, CreditCard, Landmark, PlugZap, Scale } from 'lucide-react'
import { defineModule } from '../types'

/**
 * payments — online payments (ADR-0021 Flow B): a shopper pays the merchant straight into the merchant's own bKash
 * merchant account (Bangladesh) or Stripe Connect account (elsewhere); owletly never holds the money. Screens: the
 * overview (what was paid and where it went), transactions with refunds, the providers the workspace's country pack
 * offers, settlements and disputes. Part of the parent owletly family (`productOf('payments')` is `platform`), so its
 * one sidebar entry sits with the workspace items; the rest are tabs inside the area and palette entries.
 */
export default defineModule({
  id: 'payments',
  nav: [
    { to: '/payments', label: 'Payments', icon: CreditCard, keywords: ['online payments', 'bkash', 'stripe', 'card', 'prepaid', 'money', 'volume'] },
    {
      to: '/payments/transactions',
      label: 'Payment transactions',
      icon: ArrowLeftRight,
      keywords: ['refund', 'payment attempts', 'bkash', 'stripe', 'paid orders'],
      paletteOnly: true,
    },
    {
      to: '/payments/providers',
      label: 'Payment providers',
      icon: PlugZap,
      keywords: ['bkash merchant', 'stripe connect', 'credentials', 'connect stripe', 'enable bkash'],
      paletteOnly: true,
    },
    { to: '/payments/settlements', label: 'Settlements', icon: Landmark, keywords: ['payouts', 'bank', 'fees', 'settlement'], paletteOnly: true },
    { to: '/payments/disputes', label: 'Payment disputes', icon: Scale, keywords: ['chargeback', 'dispute'], paletteOnly: true },
  ],
  routes: [
    { path: 'payments', lazy: () => import('./pages/Overview') },
    { path: 'payments/transactions', lazy: () => import('./pages/Transactions') },
    { path: 'payments/transactions/:attemptId', lazy: () => import('./pages/TransactionDetail') },
    { path: 'payments/providers', lazy: () => import('./pages/Providers') },
    { path: 'payments/settlements', lazy: () => import('./pages/Settlements') },
    { path: 'payments/settlements/:settlementId', lazy: () => import('./pages/Settlements') },
    { path: 'payments/disputes', lazy: () => import('./pages/Disputes') },
  ],
})
