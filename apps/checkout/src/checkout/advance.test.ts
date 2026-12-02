import { describe, expect, it } from 'vitest'
import { advanceChoices, disclosureLines, isSimulatorUrl, lastTryFailed, payStartUrl } from './advance'
import { STATUS_COPY } from './statusCopy'
import copyEn from './copy.en'
import copyBn from './copy.bn'

describe('advance fee through sola payments', () => {
  it('offers bKash and Nagad, default first; an open attempt is resumed on its own wallet, first', () => {
    expect(advanceChoices({ providers: ['bkash', 'nagad'], provider: 'bkash' }, [])).toEqual([
      { provider: 'bkash', primary: true },
      { provider: 'nagad', primary: false },
    ])
    expect(
      advanceChoices({ providers: ['bkash', 'nagad'], provider: 'nagad', next_action: { type: 'redirect', url: 'http://x/pay/sim/sim_1.a' } }, []),
    ).toEqual([
      { provider: 'nagad', primary: true, resumeUrl: 'http://x/pay/sim/sim_1.a' },
      { provider: 'bkash', primary: false },
    ])
    // no view yet (or an old server): the link's own methods
    expect(advanceChoices(undefined, ['bkash', 'nagad']).map((c) => c.provider)).toEqual(['bkash', 'nagad'])
    expect(advanceChoices({ providers: [], provider: 'bkash', next_action: { type: 'none' } }, ['nagad'])).toEqual([{ provider: 'nagad', primary: true }])
  })

  it('follows the payments next_action, else the legacy wallet redirect', () => {
    expect(payStartUrl({ redirect_url: 'http://wallet', next_action: { type: 'redirect', url: 'http://x/pay/sim/t' } })).toBe('http://x/pay/sim/t')
    expect(payStartUrl({ redirect_url: 'http://wallet' })).toBe('http://wallet')
    expect(payStartUrl({ redirect_url: '', next_action: { type: 'none' } })).toBeNull()
    expect(isSimulatorUrl('http://localhost:5175/pay/sim/sim_abc.def')).toBe(true)
    expect(isSimulatorUrl('https://checkout.sandbox.bka.sh/x')).toBe(false)
    expect(isSimulatorUrl(undefined)).toBe(false)
  })

  it('shows Bangladesh’s statements Bangla first, with the English reading only on the English page', () => {
    const d = [
      { key: 'seller', bn: 'বিক্রেতা: Dhaka Threads।', en: 'Seller: Dhaka Threads.', source: 's' },
      { key: 'refund', bn: '', en: 'Refunded within 3 days.', source: 's' },
    ]
    expect(disclosureLines(d, 'en')).toEqual([
      { key: 'seller', bn: 'বিক্রেতা: Dhaka Threads।', en: 'Seller: Dhaka Threads.' },
      { key: 'refund', bn: 'Refunded within 3 days.' },
    ])
    expect(disclosureLines(d, 'bn')[0]).toEqual({ key: 'seller', bn: 'বিক্রেতা: Dhaka Threads।' })
    expect(disclosureLines(undefined, 'en')).toEqual([])
  })

  it('tells the shopper when the last try failed', () => {
    expect(lastTryFailed({ failure_code: 'insufficient_balance' })).toBe(true)
    expect(lastTryFailed({ attempt_status: 'expired' })).toBe(true)
    expect(lastTryFailed({ attempt_status: 'requires_action' })).toBe(false)
  })

  it('has every advance and Nagad string in Bengali and English', () => {
    for (const lang of ['en', 'bn'] as const) {
      const t = STATUS_COPY[lang]
      expect(t.advContinue('X')).toContain('X')
      expect(t.advBeforePay).toBeTruthy()
      expect(t.wallet.nagad).toBeTruthy()
      expect(t.online.payWith.nagad?.('৳70')).toContain('৳70')
      expect(t.online.paidOnline.nagad).toBeTruthy()
      expect((lang === 'en' ? copyEn : copyBn).onlineText.nagad).toBeTruthy()
    }
    expect(STATUS_COPY.bn.wallet.nagad).toBe('নগদ')
  })
})
