import { describe, expect, it } from 'vitest'
import { WALLET_FIELDS, walletPatch, walletRows } from './credentials'
import { credentialSummary } from '../components/ProviderCards'
import { providerLabel } from './labels'

describe('wallet credentials (bKash and Nagad)', () => {
  const nagadStored = { merchant_id: '••••6789', merchant_number: '', merchant_private_key: '', pg_public_key: '', mode: 'test' as const, complete: false }

  it('lists the credentials each wallet issues', () => {
    expect(WALLET_FIELDS.nagad.map((f) => f.key)).toEqual(['merchant_id', 'merchant_number', 'merchant_private_key', 'pg_public_key'])
    expect(WALLET_FIELDS.nagad.find((f) => f.key === 'merchant_private_key')?.secret).toBe(true)
    expect(walletRows('nagad', nagadStored).map((r) => [r.key, r.masked])).toEqual([
      ['merchant_id', '••••6789'],
      ['merchant_number', null],
      ['merchant_private_key', null],
      ['pg_public_key', null],
    ])
  })

  it('sends only what was typed, trimmed, under the wallet’s own key', () => {
    expect(walletPatch('nagad', { merchant_id: '', merchant_number: ' 0170 ' }, 'test', nagadStored)).toEqual({ credentials: { nagad: { merchant_number: '0170' } } })
    expect(walletPatch('nagad', {}, 'live', nagadStored)).toEqual({ credentials: { nagad: { mode: 'live' } } })
    expect(walletPatch('nagad', { merchant_id: '  ' }, 'test', nagadStored)).toBeNull()
    expect(walletPatch('bkash', { app_key: 'k' }, 'test', undefined)).toEqual({ credentials: { bkash: { app_key: 'k' } } })
  })

  it('summarises how many are saved and names Nagad', () => {
    expect(credentialSummary([{ masked: 'x' }, { masked: 'y' }, { masked: 'z' }, { masked: 'w' }], false)).toBe('All four are saved.')
    expect(credentialSummary([{ masked: null }, { masked: null }], false)).toBe('None saved yet.')
    expect(credentialSummary([{ masked: 'x' }, { masked: null }, { masked: null }, { masked: null }], false)).toBe('3 of 4 still missing.')
    expect(providerLabel('nagad')).toBe('Nagad')
  })
})

describe('refund references and what is kept', () => {
  it('reads a manual refund’s provider reference from either field', async () => {
    const { manualRef } = await import('./refunds')
    expect(manualRef({ origin: 'manual', provider_refund_id: 'NGD1' })).toBe('NGD1')
    expect(manualRef({ origin: 'manual', external_ref: 'NGD2', provider_refund_id: 'x' })).toBe('NGD2')
    expect(manualRef({ origin: 'sola', provider_refund_id: 'r1' })).toBeUndefined()
  })

  it('takes refunds and lost disputes off what is kept', async () => {
    const { keptOf } = await import('../pages/TransactionDetail')
    const m = (minor: number) => ({ minor, currency: 'BDT' })
    expect(keptOf({ amount: m(7000), amount_captured: m(7000), amount_refunded: m(7000), amount_dispute_lost: m(0), fee: m(105), net: m(6895) })).toEqual(m(-105))
    expect(keptOf({ amount: m(7000), amount_captured: m(7000), amount_refunded: m(0), amount_dispute_lost: m(0), net: m(6895) })).toEqual(m(6895))
  })
})
