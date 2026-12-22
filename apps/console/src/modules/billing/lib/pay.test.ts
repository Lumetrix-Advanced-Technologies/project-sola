import { describe, expect, it } from 'vitest'
import type { PayProvider } from '@owletly/sdk/modules/billing'
import { payChoice, providerProblemText, railPayText } from './pay'

const wallet = (name: 'bkash' | 'nagad', over: Partial<PayProvider> = {}): PayProvider => ({
  name,
  label: name === 'bkash' ? 'bKash' : 'Nagad',
  label_bn: '',
  account_label: '',
  holder: 'lumetrix',
  holder_entity: 'Lumetrix · Owletly team',
  default: name === 'bkash',
  enabled: true,
  ready: true,
  usable: true,
  mode: 'simulator',
  ...over,
})

const inv = { rail: 'bkash' as const, pay_url: 'https://x/pay/t', pay_urls: { bkash: 'https://x/pay/t?provider=bkash', nagad: 'https://x/pay/t?provider=nagad' } }

describe('pay choice', () => {
  it('offers bKash and Nagad to a Bangladeshi workspace, default first, each with its own public link', () => {
    const c = payChoice(inv, { pay_providers: [wallet('nagad'), wallet('bkash')] })
    expect(c.options.map((o) => [o.label, o.primary, o.href])).toEqual([
      ['Pay with bKash', true, 'https://x/pay/t?provider=bkash'],
      ['Pay with Nagad', false, 'https://x/pay/t?provider=nagad'],
    ])
    expect(c.blocked).toBe(false)
  })

  it('leaves out a wallet that cannot collect and says why', () => {
    const c = payChoice(inv, { pay_providers: [wallet('bkash', { usable: false, enabled: false, reason: 'killed' }), wallet('nagad')] })
    expect(c.options.map((o) => o.provider)).toEqual(['nagad'])
    expect(c.options[0]?.primary).toBe(true)
    expect(c.unavailable).toEqual([{ provider: 'bkash', name: 'bKash', reason: 'switched off for now' }])
  })

  it('is blocked when no wallet can collect', () => {
    const c = payChoice(inv, { pay_providers: [wallet('bkash', { usable: false, reason: 'credentials_missing' }), wallet('nagad', { usable: false })] })
    expect(c.blocked).toBe(true)
    expect(c.unavailable.map((u) => u.reason)).toEqual(['not set up yet', 'unavailable for now'])
  })

  it('falls back to bKash with an older server, and to one card button elsewhere', () => {
    expect(payChoice({ rail: 'bkash', pay_url: 'u' }).options).toEqual([{ provider: 'bkash', label: 'Pay with bKash', name: 'bKash', primary: true, href: 'u' }])
    expect(payChoice({ rail: 'stripe', pay_url: 'u' }, { pay_providers: [wallet('bkash')] }).options.map((o) => [o.label, o.provider])).toEqual([['Pay now', undefined]])
  })

  it('names the rail’s wallets in running text', () => {
    expect(railPayText('bkash', { pay_providers: [wallet('bkash'), wallet('nagad')] })).toBe('bKash or Nagad')
    expect(railPayText('bkash')).toBe('bKash')
    expect(railPayText('stripe')).toBe('card')
  })

  it('points to the other wallet when the chosen one is switched off', () => {
    const c = payChoice(inv, { pay_providers: [wallet('bkash'), wallet('nagad')] })
    expect(providerProblemText('provider_disabled', 'nagad', c)).toBe('Nagad cannot take payments right now. Pay with bKash instead.')
    expect(providerProblemText('provider_not_ready', 'bkash', payChoice(inv, { pay_providers: [wallet('bkash')] }))).toBe('bKash cannot take payments right now. Try again in a little while.')
    expect(providerProblemText('invoice_not_open', 'bkash', c)).toBeNull()
  })
})
