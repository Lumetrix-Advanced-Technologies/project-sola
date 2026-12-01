import { Link2 } from 'lucide-react'
import { defineModule } from '../types'

/**
 * checkout — the merchant side of checkout links: conversion numbers, every link with its history,
 * creating a link for a customer or cart, and revoking one. The customer's page lives in apps/checkout.
 */
export default defineModule({
  id: 'checkout',
  order: 3,
  nav: [{ to: '/checkout', label: 'Checkout links', icon: Link2, keywords: ['checkout', 'payment link', 'order page', 'conversion', 'funnel'] }],
  routes: [
    { path: 'checkout', lazy: () => import('./pages/Links') },
    { path: 'checkout/l/:linkId', lazy: () => import('./pages/Links') },
  ],
})
