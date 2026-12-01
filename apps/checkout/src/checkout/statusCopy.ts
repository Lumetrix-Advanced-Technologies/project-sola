import type { Lang } from '../lib/lang'
import { useCheckoutCopy, type CheckoutCopy } from './copy'

/**
 * Copy for the order status and advance-payment screens. Kept apart from the form copy so it travels in the
 * lazily loaded status chunk, not in the checkout page's first download.
 */
const en = {
  orderNo: 'Order',
  placedOn: (when: string) => `Placed ${when}`,
  steps: ['Placed', 'Confirmed', 'Shipped', 'Delivered'],
  stepState: { done: 'done', current: 'in progress', todo: 'not yet' },
  stage: {
    received: { title: 'Order received', text: 'The shop has your order and will confirm it shortly.' },
    verifying: { title: 'Confirming your order', text: 'The shop is checking your order. This page updates by itself.' },
    awaiting_payment: { title: 'Pay the advance to confirm', text: 'Pay the advance delivery charge and the shop confirms your order.' },
    confirmed: { title: 'Order confirmed', text: 'The shop is packing your parcel.' },
    shipped: { title: 'On the way', text: 'Your parcel is with the courier.' },
    delivered: { title: 'Delivered', text: 'Your parcel was delivered. Thank you for shopping.' },
    returned: { title: 'Returned to the shop', text: 'This parcel went back to the shop. Message them if this is a surprise.' },
    cancelled: { title: 'Order cancelled', text: 'This order was cancelled. Message the shop if you still want it.' },
  } as Record<string, { title: string; text: string }>,
  callTitle: 'We will call you to confirm',
  callText: 'You will get a short call to confirm this order. Please keep your phone nearby.',
  payTitle: 'Pay the advance delivery charge',
  advAmount: 'Advance delivery charge',
  payText: 'It confirms your order and is deducted from your bill.',
  payWith: (w: string) => `Pay with ${w}`,
  payBy: (when: string) => `Pay by ${when}`,
  payStarting: 'Opening the payment page',
  payFailed: 'The payment page could not be opened. Try again, or use the other wallet.',
  payExpired: 'The payment request for this order has expired. Message the shop for a new payment link.',
  openPayPage: 'Open the payment page',
  autoUpdate: 'This page updates by itself',
  updatedAt: (when: string) => `Updated ${when}`,
  tracking: 'Tracking',
  courier: 'Courier',
  trackingId: 'Tracking number',
  deliverTo: 'Delivering to',
  paid: 'Paid',
  due: 'To pay on delivery',
  dueNow: 'Left to pay',
  paidInFull: 'Paid in full',
  wallet: { bkash: 'bKash', nagad: 'Nagad', cod: 'Cash on delivery', prepaid: 'Advance payment' } as Record<string, string>,
  paymentMethod: 'Payment',

  // advance link
  advTitle: 'Pay the advance delivery charge',
  advText: 'Paying this confirms your order. It is deducted from your bill, so you pay less on delivery.',
  advFor: (n: string) => `For order ${n}`,
  advPaidTitle: 'Advance received',
  advPaidText: 'Thank you. The shop will confirm your order.',
  advReturn: {
    paid: 'Payment received. Thank you.',
    pending: 'We are checking your payment. This page updates by itself.',
    failed: 'The payment did not go through. You can try again.',
    unallocated: 'We received a payment that could not be matched to this order. The shop will contact you.',
  } as Record<string, string>,
  advClosed: 'This payment request is closed. Message the shop if you have questions.',
}

export type StatusCopy = typeof en

const bn: StatusCopy = {
  orderNo: 'অর্ডার',
  placedOn: (when) => `অর্ডার করা হয়েছে ${when}`,
  steps: ['অর্ডার হয়েছে', 'কনফার্ম', 'পাঠানো হয়েছে', 'ডেলিভারি'],
  stepState: { done: 'সম্পন্ন', current: 'চলছে', todo: 'বাকি' },
  stage: {
    received: { title: 'অর্ডার পেয়েছি', text: 'দোকান আপনার অর্ডার পেয়েছে, শিগগিরই কনফার্ম করবে।' },
    verifying: { title: 'অর্ডার কনফার্ম হচ্ছে', text: 'দোকান আপনার অর্ডারটি দেখছে। এই পেজ নিজে থেকেই আপডেট হবে।' },
    awaiting_payment: { title: 'কনফার্ম করতে অগ্রিম দিন', text: 'অগ্রিম ডেলিভারি চার্জ দিলেই দোকান অর্ডার কনফার্ম করবে।' },
    confirmed: { title: 'অর্ডার কনফার্ম হয়েছে', text: 'দোকান আপনার পার্সেল প্যাক করছে।' },
    shipped: { title: 'পথে আছে', text: 'আপনার পার্সেল কুরিয়ারের কাছে।' },
    delivered: { title: 'ডেলিভারি হয়েছে', text: 'আপনার পার্সেল পৌঁছে গেছে। কেনাকাটার জন্য ধন্যবাদ।' },
    returned: { title: 'দোকানে ফেরত গেছে', text: 'পার্সেলটি দোকানে ফেরত গেছে। কিছু জানার থাকলে দোকানকে মেসেজ করুন।' },
    cancelled: { title: 'অর্ডার বাতিল হয়েছে', text: 'এই অর্ডারটি বাতিল হয়েছে। এখনো চাইলে দোকানকে মেসেজ করুন।' },
  },
  callTitle: 'কনফার্ম করতে আমরা কল করব',
  callText: 'অর্ডার কনফার্ম করতে আপনাকে একটি ছোট কল করা হবে। ফোনটি কাছে রাখুন।',
  payTitle: 'অগ্রিম ডেলিভারি চার্জ দিন',
  advAmount: 'অগ্রিম ডেলিভারি চার্জ',
  payText: 'এতে অর্ডার কনফার্ম হবে, আর টাকাটা আপনার বিল থেকে বাদ যাবে।',
  payWith: (w) => `${w} দিয়ে পেমেন্ট`,
  payBy: (when) => `${when}-এর মধ্যে দিন`,
  payStarting: 'পেমেন্ট পেজ খোলা হচ্ছে',
  payFailed: 'পেমেন্ট পেজ খোলা যায়নি। আবার চেষ্টা করুন, বা অন্য ওয়ালেট ব্যবহার করুন।',
  payExpired: 'এই অর্ডারের পেমেন্টের অনুরোধের মেয়াদ শেষ। নতুন পেমেন্ট লিংকের জন্য দোকানকে মেসেজ করুন।',
  openPayPage: 'পেমেন্ট পেজ খুলুন',
  autoUpdate: 'এই পেজ নিজে থেকেই আপডেট হয়',
  updatedAt: (when) => `আপডেট ${when}`,
  tracking: 'ট্র্যাকিং',
  courier: 'কুরিয়ার',
  trackingId: 'ট্র্যাকিং নম্বর',
  deliverTo: 'ডেলিভারি',
  paid: 'পরিশোধ হয়েছে',
  due: 'ডেলিভারির সময় দেবেন',
  dueNow: 'বাকি',
  paidInFull: 'সম্পূর্ণ পরিশোধ',
  wallet: { bkash: 'বিকাশ', nagad: 'নগদ', cod: 'ক্যাশ অন ডেলিভারি', prepaid: 'অগ্রিম পেমেন্ট' },
  paymentMethod: 'পেমেন্ট',

  advTitle: 'অগ্রিম ডেলিভারি চার্জ দিন',
  advText: 'এটি দিলে আপনার অর্ডার কনফার্ম হবে। টাকাটা বিল থেকে বাদ যাবে, তাই ডেলিভারির সময় কম দেবেন।',
  advFor: (n) => `অর্ডার ${n}-এর জন্য`,
  advPaidTitle: 'অগ্রিম পেয়েছি',
  advPaidText: 'ধন্যবাদ। দোকান আপনার অর্ডার কনফার্ম করবে।',
  advReturn: {
    paid: 'পেমেন্ট পেয়েছি। ধন্যবাদ।',
    pending: 'আপনার পেমেন্ট যাচাই হচ্ছে। এই পেজ নিজে থেকেই আপডেট হবে।',
    failed: 'পেমেন্ট সম্পন্ন হয়নি। আবার চেষ্টা করতে পারেন।',
    unallocated: 'একটি পেমেন্ট পেয়েছি, কিন্তু এই অর্ডারের সাথে মেলানো যায়নি। দোকান আপনার সাথে যোগাযোগ করবে।',
  },
  advClosed: 'এই পেমেন্টের অনুরোধ বন্ধ হয়ে গেছে। কিছু জানার থাকলে দোকানকে মেসেজ করুন।',
}

export const STATUS_COPY: Record<Lang, StatusCopy> = { en, bn }

/** Status screens use the shared checkout strings (totals, delivery…) plus their own. */
export type FullCopy = CheckoutCopy & StatusCopy

export function useStatusCopy(lang: Lang): FullCopy {
  return { ...useCheckoutCopy(lang), ...STATUS_COPY[lang] }
}
