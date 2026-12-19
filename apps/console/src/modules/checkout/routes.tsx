import { FileText, Link2 } from 'lucide-react'
import { defineModule } from '../types'

/**
 * checkout — the merchant side of checkout links: conversion numbers, every link with its history,
 * creating a link for a customer or cart, and revoking one; and the shop's details and policies its pages show
 * (`/checkout/shop`, BUG-0600). The customer's page lives in apps/checkout.
 */
export default defineModule({
  id: 'checkout',
  order: 3,
  nav: [
    { to: '/checkout', label: 'Checkout links', icon: Link2, keywords: ['checkout', 'payment link', 'order page', 'conversion', 'funnel'] },
    // the shop's details and policies on its pages (BUG-0600)
    {
      to: '/checkout/shop',
      label: 'Shop details and policies',
      icon: FileText,
      keywords: ['terms', 'refund policy', 'return policy', 'privacy policy', 'delivery time', 'trade licence', 'consent', 'sslcommerz'],
      paletteOnly: true,
    },
  ],
  routes: [
    { path: 'checkout', lazy: () => import('./pages/Links') },
    { path: 'checkout/l/:linkId', lazy: () => import('./pages/Links') },
    { path: 'checkout/shop', lazy: () => import('./pages/Shop') },
  ],
})
