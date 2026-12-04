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

describe('the card contingency on the advance page (SSLCommerz, the shop’s own store)', () => {
  const note = 'You pay the shop directly on SSLCommerz\'s secure page. Your card details never pass through this page.'
  const options = [
    { name: 'bkash', label: 'bKash', label_bn: 'বিকাশ', refund_mode: 'api' as const },
    { name: 'nagad', label: 'Nagad', label_bn: 'নগদ', refund_mode: 'manual' as const },
    { name: 'sslcommerz', label: 'Card (Visa / Mastercard)', label_bn: 'কার্ড (ভিসা / মাস্টারকার্ড)', refund_mode: 'api' as const, note, note_bn: 'সরাসরি দোকানকে' },
  ]

  it('offers the card after the wallets, with the server’s note on who is paid', () => {
    const choices = advanceChoices({ providers: ['bkash', 'nagad', 'sslcommerz' as never], provider: 'bkash', provider_options: options }, [])
    expect(choices).toEqual([
      { provider: 'bkash', primary: true },
      { provider: 'nagad', primary: false },
      { provider: 'sslcommerz', primary: false, card: true, note, note_bn: 'সরাসরি দোকানকে' },
    ])
  })

  it('resumes an open card attempt first', () => {
    const choices = advanceChoices(
      { providers: ['bkash', 'nagad', 'sslcommerz' as never], provider: 'sslcommerz' as never, provider_options: options, next_action: { type: 'redirect', url: 'http://x/pay/sim/sim_9.z' } },
      [],
    )
    expect(choices[0]).toMatchObject({ provider: 'sslcommerz', primary: true, card: true, resumeUrl: 'http://x/pay/sim/sim_9.z' })
  })

  it('stays wallets only while the contingency is dormant', () => {
    const choices = advanceChoices({ providers: ['bkash', 'nagad'], provider: 'bkash', provider_options: options.slice(0, 2) }, [])
    expect(choices.some((c) => c.card)).toBe(false)
  })

  it('has the card strings in Bengali and English, naming SSLCommerz but not the platform in the fallback note (D-587)', () => {
    for (const lang of ['en', 'bn'] as const) {
      const t = STATUS_COPY[lang]
      expect(t.advCard).toBeTruthy()
      expect(t.advCardContinue).toBeTruthy()
      expect(t.advCardStarted).toBeTruthy()
      expect(t.advCardNote).toMatch(/SSLCommerz/)
      expect(t.advCardNote).not.toMatch(/sola|owletly/i)
      expect(t.wallet.card).toBeTruthy()
    }
    expect(STATUS_COPY.en.advCard).toBe('Pay by card (Visa / Mastercard)')
  })
})
