import type { Lang } from '../lib/lang'

/**
 * Copy of the payment simulator's TEST page (`/pay/sim/<token>`). The page exists only in simulator mode: it stands
 * in for a provider's hosted page (bKash, Nagad, SSLCommerz's card page, a Stripe card page, Stripe onboarding, a
 * renewal's card confirmation, Stripe's billing portal) so the whole flow can be walked
 * without money. Every sentence says so; nothing on it may look like a real bank, wallet or card page.
 */
const en = {
  tape: 'TEST PAYMENT SIMULATOR',
  tapeShort: 'TEST',
  docTitle: 'Test payment (simulator)',
  title: {
    payment: 'Test payment',
    subscription: 'Test subscription',
    onboarding: 'Test payout account',
    invoice: 'Test card confirmation',
    portal: 'Test billing portal',
  } as Record<string, string>,
  lede: 'This page stands in for a payment provider while Owletly runs in simulator mode. No money moves, and no card or wallet details are asked for.',
  payee: 'Paid to',
  platform: 'Owletly (subscription)',
  workspace: 'Workspace',
  header: 'Owletly simulator',
  testChip: 'TEST',
  amount: 'Amount',
  currency: 'Currency',
  standsIn: 'Stands in for',
  simulated: (p: string) => `${p} (simulated)`,
  forWhat: 'For',
  plan: 'Plan',
  every: { month: 'per month', year: 'per year' } as Record<string, string>,
  trial: (n: string) => `${n}-day free trial first`,
  openUntil: 'Open until',
  methods: 'Methods it simulates',
  method: { bkash: 'bKash wallet', nagad: 'Nagad wallet', card: 'Card', cod: 'Cash on delivery' } as Record<string, string>,
  question: {
    payment: 'What should this test payment do?',
    subscription: 'What should this test subscription do?',
    onboarding: 'What should this test account setup do?',
    invoice: 'What should this test card confirmation do?',
    portal: 'Nothing to manage here',
  } as Record<string, string>,
  portalText: 'In simulator mode there is no card or invoice to manage at the provider. Change, cancel or resume your plan on the billing page in Owletly.',
  portalBack: 'Back to Owletly',
  outcome: { approve: 'Approve', decline: 'Decline', cancel: 'Cancel' } as Record<string, string>,
  outcomeHint: {
    approve: 'The provider reports the payment as successful.',
    decline: 'The provider refuses it, as a declined card or an empty wallet would.',
    cancel: 'The payer gives up and goes back.',
  } as Record<string, string>,
  onboardingHint: {
    approve: 'The account finishes onboarding and can take payments.',
    cancel: 'The merchant leaves onboarding unfinished.',
  } as Record<string, string>,
  working: 'Telling the provider',
  done: { approve: 'Approved', decline: 'Declined', cancel: 'Cancelled', other: 'Finished' } as Record<string, string>,
  doneText: {
    approve: 'The simulator reported a successful test payment.',
    decline: 'The simulator reported a declined test payment. No money moved.',
    cancel: 'The simulator reported that the payer cancelled. No money moved.',
    other: 'This test session is already finished.',
  } as Record<string, string>,
  returning: 'Taking you back',
  returnNow: 'Go back now',
  closeHint: 'You can close this page.',
  finishedTitle: 'This test session is finished',
  reference: 'Session',
  notFoundTitle: 'No test payment here',
  notFoundText: 'This test link does not exist, has expired, or Owletly is not running in simulator mode. Real payments never use this page.',
  errorText: 'The simulator did not answer. Check that the Owletly API (owletly-core) is running, then try again.',
  retry: 'Try again',
  expired: 'This test session has expired. Start the payment again from the shop or the console.',
  expiredPortal: 'This test billing portal link has expired. Go back to Owletly and open the billing portal again if you need it.',
  expiredOnboarding: 'This test setup link has expired. Get a new one from Owletly to finish setting up the payout account.',
  newLink: 'Get a new link',
}

export type SimCopy = typeof en

const bn: SimCopy = {
  tape: 'টেস্ট পেমেন্ট সিমুলেটর',
  tapeShort: 'টেস্ট',
  docTitle: 'টেস্ট পেমেন্ট (সিমুলেটর)',
  title: {
    payment: 'টেস্ট পেমেন্ট',
    subscription: 'টেস্ট সাবস্ক্রিপশন',
    onboarding: 'টেস্ট পেআউট অ্যাকাউন্ট',
    invoice: 'টেস্ট কার্ড কনফার্মেশন',
    portal: 'টেস্ট বিলিং পোর্টাল',
  },
  lede: 'Owletly সিমুলেটর মোডে চলার সময় এই পেজটি আসল পেমেন্ট পেজের জায়গায় ব্যবহার হয়। কোনো টাকা লেনদেন হয় না, কার্ড বা ওয়ালেটের কোনো তথ্যও চাওয়া হয় না।',
  payee: 'যাকে দেওয়া হচ্ছে',
  platform: 'Owletly (সাবস্ক্রিপশন)',
  workspace: 'ওয়ার্কস্পেস',
  header: 'Owletly সিমুলেটর',
  testChip: 'টেস্ট',
  amount: 'পরিমাণ',
  currency: 'মুদ্রা',
  standsIn: 'যার বদলে',
  simulated: (p) => `${p} (সিমুলেটেড)`,
  forWhat: 'কীসের জন্য',
  plan: 'প্ল্যান',
  every: { month: 'প্রতি মাসে', year: 'প্রতি বছরে' },
  trial: (n) => `প্রথমে ${n} দিনের ফ্রি ট্রায়াল`,
  openUntil: 'চালু থাকবে',
  methods: 'যেসব পদ্ধতি সিমুলেট করে',
  method: { bkash: 'বিকাশ ওয়ালেট', nagad: 'নগদ ওয়ালেট', card: 'কার্ড', cod: 'ক্যাশ অন ডেলিভারি' },
  question: {
    payment: 'এই টেস্ট পেমেন্টে কী হবে?',
    subscription: 'এই টেস্ট সাবস্ক্রিপশনে কী হবে?',
    onboarding: 'এই টেস্ট অ্যাকাউন্ট সেটআপে কী হবে?',
    invoice: 'এই টেস্ট কার্ড কনফার্মেশনে কী হবে?',
    portal: 'এখানে পরিচালনা করার কিছু নেই',
  },
  portalText: 'সিমুলেটর মোডে প্রোভাইডারের কাছে পরিচালনা করার মতো কোনো কার্ড বা ইনভয়েস নেই। প্ল্যান বদলানো, বাতিল বা আবার চালু করা Owletly-র বিলিং পেজ থেকে করুন।',
  portalBack: 'Owletly-তে ফিরে যান',
  outcome: { approve: 'অনুমোদন', decline: 'প্রত্যাখ্যান', cancel: 'বাতিল' },
  outcomeHint: {
    approve: 'প্রোভাইডার পেমেন্টটি সফল বলে জানাবে।',
    decline: 'প্রোভাইডার পেমেন্টটি নেবে না, যেমন কার্ড ডিক্লাইন বা ওয়ালেটে টাকা না থাকলে হয়।',
    cancel: 'পেমেন্টকারী মাঝপথে ফিরে যাবেন।',
  },
  onboardingHint: {
    approve: 'অ্যাকাউন্টের সেটআপ শেষ হবে, পেমেন্ট নিতে পারবে।',
    cancel: 'মার্চেন্ট সেটআপ অসম্পূর্ণ রেখে ফিরে যাবেন।',
  },
  working: 'প্রোভাইডারকে জানানো হচ্ছে',
  done: { approve: 'অনুমোদিত', decline: 'প্রত্যাখ্যাত', cancel: 'বাতিল', other: 'শেষ' },
  doneText: {
    approve: 'সিমুলেটর একটি সফল টেস্ট পেমেন্ট জানিয়েছে।',
    decline: 'সিমুলেটর পেমেন্টটি প্রত্যাখ্যাত বলে জানিয়েছে। কোনো টাকা লেনদেন হয়নি।',
    cancel: 'সিমুলেটর জানিয়েছে পেমেন্টকারী বাতিল করেছেন। কোনো টাকা লেনদেন হয়নি।',
    other: 'এই টেস্ট সেশনটি আগেই শেষ হয়েছে।',
  },
  returning: 'ফিরিয়ে নেওয়া হচ্ছে',
  returnNow: 'এখনই ফিরে যান',
  closeHint: 'এই পেজটি বন্ধ করতে পারেন।',
  finishedTitle: 'এই টেস্ট সেশনটি শেষ',
  reference: 'সেশন',
  notFoundTitle: 'এখানে কোনো টেস্ট পেমেন্ট নেই',
  notFoundText: 'এই টেস্ট লিংকটি নেই, মেয়াদ শেষ, অথবা Owletly সিমুলেটর মোডে চলছে না। আসল পেমেন্টে এই পেজ কখনো ব্যবহার হয় না।',
  errorText: 'সিমুলেটর সাড়া দেয়নি। Owletly API (owletly-core) চালু আছে কি না দেখে আবার চেষ্টা করুন।',
  retry: 'আবার চেষ্টা করুন',
  expired: 'এই টেস্ট সেশনের মেয়াদ শেষ। দোকান বা কনসোল থেকে আবার পেমেন্ট শুরু করুন।',
  expiredPortal: 'এই টেস্ট বিলিং পোর্টাল লিংকের মেয়াদ শেষ। দরকার হলে Owletly-তে ফিরে গিয়ে আবার বিলিং পোর্টাল খুলুন।',
  expiredOnboarding: 'এই টেস্ট সেটআপ লিংকের মেয়াদ শেষ। পেআউট অ্যাকাউন্টের সেটআপ শেষ করতে Owletly থেকে নতুন লিংক নিন।',
  newLink: 'নতুন লিংক নিন',
}

export const SIM_COPY: Record<Lang, SimCopy> = { en, bn }

/** Provider names as testers know them (plain text only: the page never carries a provider's logo or colours). */
export function providerName(p: string): string {
  if (p === 'bkash') return 'bKash'
  if (p === 'nagad') return 'Nagad'
  if (p === 'stripe') return 'Stripe'
  if (p === 'sslcommerz') return 'SSLCommerz'
  if (p === 'simulator') return 'Simulator'
  return p
}

/** Where the TEST page may send the payer when it is done: an absolute http(s) URL the server issued, else null. */
export function safeReturnUrl(url: string | undefined | null): string | null {
  if (!url) return null
  try {
    const u = new URL(url)
    return u.protocol === 'http:' || u.protocol === 'https:' ? u.toString() : null
  } catch {
    return null
  }
}

/** The outcome a finished session reports (`approve`, `decline`, `cancel`), from its simulator status. */
export function outcomeOfStatus(status: string): 'approve' | 'decline' | 'cancel' | 'other' {
  switch (status) {
    case 'captured':
    case 'authorised':
    case 'active':
    case 'trialing':
    case 'enabled':
    case 'succeeded':
      return 'approve'
    case 'declined':
      return 'decline'
    case 'cancelled':
    case 'canceled':
      return 'cancel'
    default:
      return 'other'
  }
}
