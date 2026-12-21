import type { PolicyKind } from '@owletly/sdk/modules/checkout'
import type { Lang } from './lang'

/**
 * Copy of the shop's own content on its pages (BUG-0600): the footer with the seller's details and policies, the
 * policy sheet, and the consent box before paying online. The texts themselves are the shop's (as it published them);
 * this is only the frame around them, and it never names the software vendor (D-587).
 */
const en = {
  policy: { terms: 'Terms and conditions', refund: 'Refund and return policy', privacy: 'Privacy policy', delivery: 'Delivery information' } satisfies Record<PolicyKind, string>,
  /** The policies as the consent sentence names them. */
  policyInSentence: { terms: 'terms and conditions', refund: 'refund and return policy', privacy: 'privacy policy', delivery: 'delivery information' } satisfies Record<
    PolicyKind,
    string
  >,
  footerPolicies: 'Shop policies',
  soldBy: 'Sold by',
  phone: 'Phone',
  email: 'E-mail',
  /** "I have read and agree to the shop's terms and conditions, refund and return policy and privacy policy." */
  consentBefore: 'I have read and agree to the shop’s ',
  consentAfter: '.',
  listAnd: ' and ',
  consentRequired: 'Tick the box to agree to the shop’s policies before you pay.',
  consentFailed: 'Your agreement could not be saved. Check your connection and try again.',
  /** The shop changed a policy while the page was open (409 policies_changed): the box is unticked again. */
  consentChanged: 'The shop has just updated its policies. Please read them again and tick the box to agree.',
  updated: (date: string) => `Last updated ${date}`,
  loadingPolicy: 'Loading the policy',
  policyFailed: 'This policy could not be loaded.',
  retry: 'Try again',
  close: 'Close',
}

export type SiteCopy = typeof en

const bn: SiteCopy = {
  policy: { terms: 'শর্তাবলি', refund: 'রিফান্ড ও রিটার্ন নীতি', privacy: 'গোপনীয়তা নীতি', delivery: 'ডেলিভারি তথ্য' },
  policyInSentence: { terms: 'শর্তাবলি', refund: 'রিফান্ড ও রিটার্ন নীতি', privacy: 'গোপনীয়তা নীতি', delivery: 'ডেলিভারি তথ্য' },
  footerPolicies: 'দোকানের নীতিমালা',
  soldBy: 'বিক্রেতা',
  phone: 'ফোন',
  email: 'ই-মেইল',
  consentBefore: 'আমি দোকানের ',
  consentAfter: ' পড়েছি এবং এতে সম্মত।',
  listAnd: ' ও ',
  consentRequired: 'পেমেন্টের আগে দোকানের নীতিমালায় সম্মতি দিতে বক্সে টিক দিন।',
  consentFailed: 'আপনার সম্মতি সংরক্ষণ করা যায়নি। ইন্টারনেট সংযোগ দেখে আবার চেষ্টা করুন।',
  consentChanged: 'দোকান এইমাত্র তাদের নীতিমালা হালনাগাদ করেছে। অনুগ্রহ করে আবার পড়ুন এবং সম্মতি দিতে বক্সে টিক দিন।',
  updated: (date: string) => `সর্বশেষ হালনাগাদ ${date}`,
  loadingPolicy: 'নীতিটি লোড হচ্ছে',
  policyFailed: 'নীতিটি লোড করা যায়নি।',
  retry: 'আবার চেষ্টা করুন',
  close: 'বন্ধ করুন',
}

export const SITE: Record<Lang, SiteCopy> = { en, bn }

/** "A, B and C" in the page's language. */
export function listOf(items: string[], lang: Lang): string {
  if (items.length < 2) return items.join('')
  return `${items.slice(0, -1).join(', ')}${SITE[lang].listAnd}${items[items.length - 1]}`
}
