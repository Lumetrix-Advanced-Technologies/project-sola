import type { Lang } from './lang'

/**
 * The shopper fraud-check notice (D-1686, beta plan D1): the EN and BN text of the legal footer draft §3, "How your
 * information is used" (kb/legal/drafts/shopper-page-footer.md), shown on every shopper page — checkout, advance fee,
 * order tracking, try and play — through the page frame (`Shell`). Unlike the rest of the shopper copy it names
 * Owletly: the notice is about the Owletly network, so it is shown whatever the shop chose for "Powered by" (D-587
 * governs the brand line, not this notice).
 *
 * The checkout page sends `NETWORK_NOTICE_VERSION` with the order (and the advance page with its consent); checkout
 * records it on the order's consent, and shield shares an order with the network only when it is the version Owletly's
 * team recorded as current. A new text is a new version: this file, `contracts.ShopperNoticeVersion` and shield's copy
 * (notice.go) change together, which core's TestShopperNoticeMatchesThePagesAndTheDraft checks, strings included.
 * Version 2026-12-25 (beta D6) also names the device code the checkout page keeps (`deviceKey.ts`) where the shop has
 * turned the device check on (shield.device_reuse): only a page showing it, for such a shop, makes and sends one.
 */
export const NETWORK_NOTICE_VERSION = '2026-12-25'

/** Owletly's privacy policy (the public site, /legal/privacy). */
export const NOTICE_PRIVACY_URL = 'https://owletly.com/legal/privacy'

export interface NoticeCopy {
  heading: string
  /** `{shop}` stands for the shop's name (shown bold). */
  text: string
  link: string
  /** The shop's name when the page does not know it. */
  thisShop: string
}

export const NETWORK_NOTICE: Record<Lang, NoticeCopy> = {
  en: {
    heading: 'How your information is used',
    text: '{shop} uses Owletly to manage its orders. Your name, phone number and address are used to deliver your order and to contact you about it, and are shared with the courier that delivers it. To prevent fake orders, your order is checked for risk using your phone number in a protected (pseudonymised) form, past delivery results from shops that use Owletly and, if {shop} has turned on the device check of its Owletly checkout page, a random code that page keeps in your browser to recognise the device (also in a protected form, kept for 30 days); no other shop sees your number, name, address or this code. Questions about your information: ask {shop}, or write to privacy@owletly.com.',
    link: 'Owletly privacy policy',
    thisShop: 'This shop',
  },
  bn: {
    heading: 'আপনার তথ্য কীভাবে ব্যবহার হয়',
    text: '{shop} অর্ডার পরিচালনার জন্য Owletly ব্যবহার করে। আপনার নাম, ফোন নম্বর ও ঠিকানা আপনার অর্ডার পৌঁছে দিতে এবং এ বিষয়ে আপনার সঙ্গে যোগাযোগ করতে ব্যবহার করা হয়, আর যে কুরিয়ার অর্ডারটি পৌঁছে দেবে তাকে দেওয়া হয়। ভুয়া অর্ডার ঠেকাতে আপনার অর্ডারটির ঝুঁকি যাচাই করা হয়; এতে আপনার ফোন নম্বর সুরক্ষিত (ছদ্মনাম) আকারে, Owletly ব্যবহারকারী দোকানগুলোর আগের ডেলিভারির ফলাফল এবং {shop} তার Owletly চেকআউট পেজে ডিভাইস যাচাই চালু রাখলে ডিভাইসটি চেনার জন্য সেই পেজ আপনার ব্রাউজারে যে এলোমেলো কোড রাখে তা (এটিও সুরক্ষিত আকারে, ৩০ দিন রাখা হয়) ব্যবহার করা হয়। অন্য কোনো দোকান আপনার নম্বর, নাম, ঠিকানা বা এই কোড দেখতে পায় না। আপনার তথ্য নিয়ে প্রশ্ন থাকলে {shop}-কে জিজ্ঞেস করুন, অথবা privacy@owletly.com-এ লিখুন।',
    link: 'Owletly গোপনীয়তা নীতি',
    thisShop: 'এই দোকান',
  },
}

/** One piece of the notice: plain text, or the shop's name. */
export type NoticePart = { kind: 'text'; text: string } | { kind: 'shop'; text: string }

/** The notice for a shop, split around its name so the page can set the name in bold. Pure, so it is unit tested. */
export function noticeParts(lang: Lang, shop: string | undefined): NoticePart[] {
  const copy = NETWORK_NOTICE[lang]
  const name = shop?.trim() || copy.thisShop
  const out: NoticePart[] = []
  copy.text.split('{shop}').forEach((t, i) => {
    if (i > 0) out.push({ kind: 'shop', text: name })
    if (t) out.push({ kind: 'text', text: t })
  })
  return out
}
