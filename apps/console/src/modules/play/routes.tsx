import { Dices, Gift, Plus, Ticket } from 'lucide-react'
import { defineModule } from '../types'

/**
 * play — in-chat games: spin-the-wheel and scratch-card campaigns (list, editor with a live preview, detail with
 * the award distribution, fairness check, vouchers and cost), every play with its audit record, and the vouchers
 * customers won. One sidebar entry; the rest are tabs inside the area and reachable from the command palette.
 */
export default defineModule({
  id: 'play',
  // owlKEEPER: inbox, CRM, sales, checkout links, then games
  order: 4,
  nav: [
    { to: '/play', label: 'Games', icon: Gift, keywords: ['spin', 'wheel', 'scratch', 'voucher', 'gamification', 'campaign'] },
    { to: '/play/new', label: 'New game campaign', icon: Plus, keywords: ['spin the wheel', 'scratch card', 'prizes'], paletteOnly: true },
    { to: '/play/plays', label: 'Game plays', icon: Dices, keywords: ['plays', 'audit', 'fairness', 'draws'], paletteOnly: true },
    { to: '/play/vouchers', label: 'Vouchers', icon: Ticket, keywords: ['voucher codes', 'coupon', 'discount code', 'redeem'], paletteOnly: true },
  ],
  routes: [
    { path: 'play', lazy: () => import('./pages/Campaigns') },
    { path: 'play/new', lazy: () => import('./pages/CampaignEditor') },
    { path: 'play/campaigns/:campaignId', lazy: () => import('./pages/Campaign') },
    { path: 'play/campaigns/:campaignId/edit', lazy: () => import('./pages/CampaignEditor') },
    { path: 'play/plays', lazy: () => import('./pages/Plays') },
    { path: 'play/vouchers', lazy: () => import('./pages/Vouchers') },
  ],
})
