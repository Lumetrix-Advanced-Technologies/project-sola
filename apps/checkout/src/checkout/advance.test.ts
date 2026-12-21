import { describe, expect, it } from 'vitest'
import { advanceChoices, disclosureLines, isSimulatorUrl, lastTryFailed, payStartUrl, providerName } from './advance'
import { STATUS_COPY } from './statusCopy'
import copyEn from './copy.en'
import copyBn from './copy.bn'

describe('advance fee through Owletly payments', () => {
  it('offers bKash, never Nagad (founders 2026-12-07: Nagad pays Owletly’s own subscriptions only); an open attempt is resumed first', () => {
    expect(advanceChoices({ providers: ['bkash'], provider: 'bkash' }, [])).toEqual([{ provider: 'bkash', primary: true }])
    // a stale store setting or an old server that still offers Nagad: the shopper never sees it
    expect(advanceChoices({ providers: ['bkash', 'nagad'], provider: 'bkash' }, [])).toEqual([{ provider: 'bkash', primary: true }])
    expect(
      advanceChoices({ providers: ['bkash', 'nagad'], provider: 'nagad', next_action: { type: 'redirect', url: 'http://x/pay/sim/sim_1.a' } }, []),
    ).toEqual([{ provider: 'bkash', primary: true }])
    expect(advanceChoices({ providers: ['bkash'], provider: 'bkash', next_action: { type: 'redirect', url: 'http://x/pay/sim/sim_1.a' } }, [])).toEqual([
      { provider: 'bkash', primary: true, resumeUrl: 'http://x/pay/sim/sim_1.a' },
    ])
    // no view yet (or an old server): the link's own methods, still without Nagad
    expect(advanceChoices(undefined, ['bkash', 'nagad']).map((c) => c.provider)).toEqual(['bkash'])
    expect(advanceChoices({ providers: [], provider: 'bkash', next_action: { type: 'none' } }, ['nagad'])).toEqual([])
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

  it('has every advance string in Bengali and English, and no Nagad payment string for shoppers', () => {
    for (const lang of ['en', 'bn'] as const) {
      const t = STATUS_COPY[lang]
      expect(t.advContinue('X')).toContain('X')
      expect(t.advBeforePay).toBeTruthy()
      expect(t.wallet.bkash).toBeTruthy()
      expect(t.online.payWith.bkash?.('৳70')).toContain('৳70')
      expect(t.wallet.nagad).toBeUndefined()
      expect(t.online.payWith.nagad).toBeUndefined()
      expect(t.online.paidOnline.nagad).toBeUndefined()
      expect((lang === 'en' ? copyEn : copyBn).onlineText.nagad).toBeUndefined()
      expect(JSON.stringify({ ...t, advContinue: undefined })).not.toMatch(/Nagad|নগদ/)
    }
  })
})

// BUG-0590: the SDK types `providers` / `provider` as AdvanceProvider, so these cases pass 'sslcommerz' with no cast
// (the app's typecheck covers this file)
describe('the card contingency on the advance page (SSLCommerz, the shop’s own store)', () => {
  const note = 'You pay the shop directly on SSLCommerz\'s secure page. Your card details never pass through this page.'
  const options = [
    { name: 'bkash', label: 'bKash', label_bn: 'বিকাশ', refund_mode: 'api' as const },
    { name: 'nagad', label: 'Nagad', label_bn: 'নগদ', refund_mode: 'manual' as const },
    { name: 'sslcommerz', label: 'Card (Visa / Mastercard)', label_bn: 'কার্ড (ভিসা / মাস্টারকার্ড)', refund_mode: 'api' as const, note, note_bn: 'সরাসরি দোকানকে' },
  ]

  it('offers the card after the wallets, with the server’s note on who is paid', () => {
    const choices = advanceChoices({ providers: ['bkash', 'nagad', 'sslcommerz'], provider: 'bkash', provider_options: options }, [])
    expect(choices).toEqual([
      { provider: 'bkash', primary: true },
      { provider: 'sslcommerz', primary: false, card: true, note, note_bn: 'সরাসরি দোকানকে' },
    ])
  })

  it('resumes an open card attempt first', () => {
    const choices = advanceChoices(
      { providers: ['bkash', 'nagad', 'sslcommerz'], provider: 'sslcommerz', provider_options: options, next_action: { type: 'redirect', url: 'http://x/pay/sim/sim_9.z' } },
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
      expect(t.advCardNote).not.toMatch(/owletly/i)
      expect(t.wallet.card).toBeTruthy()
    }
    expect(STATUS_COPY.en.advCard).toBe('Pay by card (Visa / Mastercard)')
  })
})

// BUG-1053: shield lists every usable payments provider of the workspace, with no country filter, so a workspace outside
// Bangladesh offers e.g. 'stripe'. The SDK types it (no casts here) and the button takes the server's label for it.
describe('a payments provider outside Bangladesh on the advance page', () => {
  const options = [{ name: 'stripe', label: 'card', label_bn: 'কার্ড', refund_mode: 'api' as const }]

  it('offers it as one ordinary button, not the SSLCommerz card contingency', () => {
    expect(advanceChoices({ providers: ['stripe'], provider: 'stripe', provider_options: options }, [])).toEqual([{ provider: 'stripe', primary: true }])
    const resumed = advanceChoices({ providers: ['stripe'], provider: 'stripe', provider_options: options, next_action: { type: 'redirect', url: 'https://checkout.stripe.com/c/pay/x' } }, [])
    expect(resumed).toEqual([{ provider: 'stripe', primary: true, resumeUrl: 'https://checkout.stripe.com/c/pay/x' }])
  })

  it('names it with the server’s label when the page has no words for it', () => {
    for (const lang of ['en', 'bn'] as const) {
      const t = STATUS_COPY[lang]
      expect(providerName('bkash', t.wallet, options, lang)).toBe(lang === 'en' ? 'bKash' : 'বিকাশ')
      expect(providerName('stripe', t.wallet, options, lang)).toBe(lang === 'en' ? 'card' : 'কার্ড')
      expect(t.payWith(providerName('stripe', t.wallet, options, lang))).not.toMatch(/stripe/)
    }
    // no label from the server (an old server): the provider's own name, never an empty button
    expect(providerName('stripe', STATUS_COPY.en.wallet, undefined, 'en')).toBe('stripe')
    expect(providerName('constructor', STATUS_COPY.en.wallet, undefined, 'en')).toBe('constructor')
  })
})
