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
  payFailed: 'The payment page could not be opened. Try again, or choose another way to pay.',
  /** `advance_expired`: every advance link lapsed unpaid; the shop reviews the order. */
  payExpiredTitle: 'The advance was not paid in time',
  payExpired: 'The payment request for this order has expired. Message the shop for a new payment link.',
  /** `pay_advance` before shield has issued the link (BUG-0563): the page polls until it is there. */
  payPreparing: 'Preparing your payment link. This page updates by itself.',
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
  wallet: { bkash: 'bKash', card: 'Card', cod: 'Cash on delivery', prepaid: 'Advance payment' } as Record<string, string>,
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
    /** Moved here from the old link: shield replaced the advance after a payment was recorded (BUG-1011). */
    changed: 'The advance for this order changed, because a payment was recorded or the order changed. This is the new amount to pay.',
  } as Record<string, string>,
  advClosed: 'This payment request is closed. Message the shop if you have questions.',
  /** Advance fees through owletly payments (2026-12-02): the shopper chooses the wallet. */
  advChoose: 'Choose how to pay',
  advContinue: (w: string) => `Continue paying with ${w}`,
  advStarted: (w: string) => `You started paying with ${w}. Continue there, or choose another way to pay.`,
  advLastFailed: 'The last try did not go through. No money was taken. Try again, or choose another way to pay.',
  /**
   * A payment was recorded (or the order changed) since the link was sent and shield replaced the advance, but gave no
   * link this page can open: the new amount when the server said it (BUG-1011).
   */
  advAmountChanged: (amount: string | null) =>
    amount
      ? `The advance for this order is now ${amount}, because a payment was recorded or the order changed. Check the amount and pay again.`
      : 'The advance for this order changed, because a payment was recorded or the order changed. Check the new amount and pay again.',
  /**
   * The Bangladesh card contingency (D-585 / D-586, from 2026-12-03): the shop's own SSLCommerz store takes Visa and
   * Mastercard. The note says who is paid (the shop, directly); the server sends its own, this is the fallback.
   */
  advCard: 'Pay by card (Visa / Mastercard)',
  advCardContinue: 'Continue paying by card',
  advCardStarted: 'You started paying by card. Continue there, or choose another way to pay.',
  advCardNote: 'You pay the shop directly on SSLCommerz’s secure page. Your card details never pass through this page.',
  advBeforePay: 'Before you pay',
  advTestPage: 'Test mode: the next page is a payment simulator. No real money moves.',

  // pay-first orders (online payment)
  online: {
    payTitle: 'Pay now to confirm your order',
    payText: 'Your order is saved and your items are held for you. It is confirmed as soon as the payment goes through.',
    amount: 'To pay now',
    payWith: {
      bkash: (a: string) => `Pay ${a} with bKash`,
      card: (a: string) => `Pay ${a} by card`,
      sslcommerz: (a: string) => `Pay ${a} by card`,
      other: (a: string) => `Pay ${a}`,
    } as Record<string, (a: string) => string>,
    leaving: {
      bkash: 'You will pay on bKash and come back here.',
      card: 'You will pay on a secure card page and come back here.',
      /** SSLCommerz carries its own brand, so the line says who is paid (D-587). */
      sslcommerz: 'You pay the shop directly on SSLCommerz’s secure page, then come back here. Your card details never pass through this page.',
      other: 'You will pay on the payment page and come back here.',
    } as Record<string, string>,
    payBy: (when: string) => `Pay by ${when}.`,
    checkingTitle: 'Checking your payment',
    checkingText: 'You are back from the payment page. We are confirming the payment with the provider. This page updates by itself.',
    paidTitle: 'Payment received',
    paidText: 'Thank you. The shop is confirming your order now.',
    failedTitle: 'The payment did not go through',
    failed: {
      declined: 'The payment was declined. No money was taken.',
      balance: 'There was not enough balance to pay. No money was taken.',
      expired: 'The time to pay ran out. No money was taken.',
      cancelled: 'The payment was cancelled. No money was taken.',
      unavailable: 'Paying online is not possible right now. No money was taken.',
      amount: 'This amount cannot be paid by card here. No money was taken.',
      generic: 'The payment did not go through. No money was taken.',
    } as Record<string, string>,
    tryAgain: 'Try paying again',
    retrying: 'Opening a new payment',
    useCod: 'Pay cash on delivery instead',
    switching: 'Switching to cash on delivery',
    codHint: 'The shop confirms your order and you pay the rider when it arrives.',
    noRetry: 'This order cannot be paid online any more. Message the shop.',
    reviewTitle: 'Payment received',
    reviewText: 'We received your payment, but the shop needs to check this order. They will contact you. Your money is safe.',
    test: 'Test payment: no real money moves.',
    paidOnline: { bkash: 'Paid with bKash', card: 'Paid by card', other: 'Paid online' } as Record<string, string>,
    payingOnline: {
      bkash: 'bKash, paid online before delivery',
      card: 'Card, paid online before delivery',
      other: 'Paid online before delivery',
    } as Record<string, string>,
    actionErr: {
      insufficient_stock: 'Some items sold out in the meantime. Message the shop about this order.',
      cod_not_available: 'This shop does not take cash on delivery for this order.',
      already_paid: 'This order is already paid.',
      cod_chosen: 'This order is now paid on delivery.',
      order_cancelled: 'This order was cancelled. Message the shop if you still want it.',
      generic: 'That did not work. Check your connection and try again.',
    } as Record<string, string>,
  },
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
  payFailed: 'পেমেন্ট পেজ খোলা যায়নি। আবার চেষ্টা করুন, অথবা অন্যভাবে পেমেন্ট করুন।',
  payExpiredTitle: 'সময়মতো অগ্রিম দেওয়া হয়নি',
  payExpired: 'এই অর্ডারের পেমেন্টের অনুরোধের মেয়াদ শেষ। নতুন পেমেন্ট লিংকের জন্য দোকানকে মেসেজ করুন।',
  payPreparing: 'আপনার পেমেন্ট লিংক তৈরি হচ্ছে। পেজটি নিজে থেকেই আপডেট হবে।',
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
  wallet: { bkash: 'বিকাশ', card: 'কার্ড', cod: 'ক্যাশ অন ডেলিভারি', prepaid: 'অগ্রিম পেমেন্ট' },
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
    changed: 'এই অর্ডারের অগ্রিমের পরিমাণ বদলেছে, কারণ একটি পেমেন্ট রেকর্ড হয়েছে বা অর্ডারটি বদলেছে। এটিই এখন পরিশোধের নতুন পরিমাণ।',
  },
  advClosed: 'এই পেমেন্টের অনুরোধ বন্ধ হয়ে গেছে। কিছু জানার থাকলে দোকানকে মেসেজ করুন।',
  advChoose: 'কীভাবে পেমেন্ট করবেন বেছে নিন',
  advContinue: (w) => `${w}-এ পেমেন্ট চালিয়ে যান`,
  advStarted: (w) => `আপনি ${w}-এ পেমেন্ট শুরু করেছিলেন। সেখানে চালিয়ে যান, অথবা অন্যভাবে পেমেন্ট করুন।`,
  advLastFailed: 'আগের চেষ্টাটি সম্পন্ন হয়নি। কোনো টাকা কাটা হয়নি। আবার চেষ্টা করুন, অথবা অন্যভাবে পেমেন্ট করুন।',
  advAmountChanged: (amount) =>
    amount
      ? `এই অর্ডারের অগ্রিম এখন ${amount}, কারণ একটি পেমেন্ট রেকর্ড হয়েছে বা অর্ডারটি বদলেছে। পরিমাণ দেখে আবার পেমেন্ট করুন।`
      : 'এই অর্ডারের অগ্রিমের পরিমাণ বদলেছে, কারণ একটি পেমেন্ট রেকর্ড হয়েছে বা অর্ডারটি বদলেছে। নতুন পরিমাণ দেখে আবার পেমেন্ট করুন।',
  advCard: 'কার্ডে পেমেন্ট (ভিসা / মাস্টারকার্ড)',
  advCardContinue: 'কার্ডে পেমেন্ট চালিয়ে যান',
  advCardStarted: 'আপনি কার্ডে পেমেন্ট শুরু করেছিলেন। সেখানে চালিয়ে যান, অথবা অন্যভাবে পেমেন্ট করুন।',
  advCardNote: 'আপনি SSLCommerz-এর নিরাপদ পেজে সরাসরি দোকানকে পেমেন্ট করবেন। আপনার কার্ডের তথ্য কখনো এই পেজের মধ্য দিয়ে যায় না।',
  advBeforePay: 'পেমেন্টের আগে জেনে নিন',
  advTestPage: 'টেস্ট মোড: পরের পেজটি একটি পেমেন্ট সিমুলেটর। আসল টাকা কাটা হবে না।',

  online: {
    payTitle: 'অর্ডার কনফার্ম করতে এখন পেমেন্ট করুন',
    payText: 'আপনার অর্ডার সেভ হয়েছে, পণ্যগুলো আপনার জন্য রাখা আছে। পেমেন্ট হলেই অর্ডার কনফার্ম হবে।',
    amount: 'এখন দেবেন',
    payWith: {
      bkash: (a) => `বিকাশে ${a} পেমেন্ট করুন`,
      card: (a) => `কার্ডে ${a} পেমেন্ট করুন`,
      sslcommerz: (a) => `কার্ডে ${a} পেমেন্ট করুন`,
      other: (a) => `${a} পেমেন্ট করুন`,
    },
    leaving: {
      bkash: 'বিকাশে পেমেন্ট করে আবার এই পেজে ফিরে আসবেন।',
      card: 'নিরাপদ কার্ড পেজে পেমেন্ট করে আবার এই পেজে ফিরে আসবেন।',
      sslcommerz: 'SSLCommerz-এর নিরাপদ পেজে সরাসরি দোকানকে পেমেন্ট করে আবার এই পেজে ফিরে আসবেন। আপনার কার্ডের তথ্য কখনো এই পেজের মধ্য দিয়ে যায় না।',
      other: 'পেমেন্ট পেজে পেমেন্ট করে আবার এই পেজে ফিরে আসবেন।',
    },
    payBy: (when) => `${when}-এর মধ্যে পেমেন্ট করুন।`,
    checkingTitle: 'পেমেন্ট যাচাই হচ্ছে',
    checkingText: 'আপনি পেমেন্ট পেজ থেকে ফিরে এসেছেন। আমরা পেমেন্টটি যাচাই করছি। এই পেজ নিজে থেকেই আপডেট হবে।',
    paidTitle: 'পেমেন্ট পেয়েছি',
    paidText: 'ধন্যবাদ। দোকান এখন আপনার অর্ডার কনফার্ম করছে।',
    failedTitle: 'পেমেন্ট সম্পন্ন হয়নি',
    failed: {
      declined: 'পেমেন্টটি গ্রহণ করা হয়নি। কোনো টাকা কাটা হয়নি।',
      balance: 'পেমেন্ট করার মতো ব্যালেন্স ছিল না। কোনো টাকা কাটা হয়নি।',
      expired: 'পেমেন্টের সময় শেষ হয়ে গেছে। কোনো টাকা কাটা হয়নি।',
      cancelled: 'পেমেন্ট বাতিল করা হয়েছে। কোনো টাকা কাটা হয়নি।',
      unavailable: 'এখন অনলাইনে পেমেন্ট করা যাচ্ছে না। কোনো টাকা কাটা হয়নি।',
      amount: 'এই পরিমাণ এখানে কার্ডে পেমেন্ট করা যায় না। কোনো টাকা কাটা হয়নি।',
      generic: 'পেমেন্ট সম্পন্ন হয়নি। কোনো টাকা কাটা হয়নি।',
    },
    tryAgain: 'আবার পেমেন্ট করুন',
    retrying: 'নতুন পেমেন্ট খোলা হচ্ছে',
    useCod: 'এর বদলে ক্যাশ অন ডেলিভারি নিন',
    switching: 'ক্যাশ অন ডেলিভারিতে বদলানো হচ্ছে',
    codHint: 'দোকান অর্ডার কনফার্ম করবে, পার্সেল পেয়ে রাইডারকে টাকা দেবেন।',
    noRetry: 'এই অর্ডারে আর অনলাইনে পেমেন্ট করা যাবে না। দোকানকে মেসেজ করুন।',
    reviewTitle: 'পেমেন্ট পেয়েছি',
    reviewText: 'আপনার পেমেন্ট পেয়েছি, তবে দোকানকে অর্ডারটি একবার দেখে নিতে হবে। তারা আপনার সাথে যোগাযোগ করবে। আপনার টাকা নিরাপদ আছে।',
    test: 'টেস্ট পেমেন্ট: আসল টাকা কাটা হবে না।',
    paidOnline: { bkash: 'বিকাশে পরিশোধ', card: 'কার্ডে পরিশোধ', other: 'অনলাইনে পরিশোধ' },
    payingOnline: { bkash: 'বিকাশ, ডেলিভারির আগে অনলাইনে', card: 'কার্ড, ডেলিভারির আগে অনলাইনে', other: 'ডেলিভারির আগে অনলাইনে' },
    actionErr: {
      insufficient_stock: 'এর মধ্যে কিছু পণ্য স্টক শেষ হয়ে গেছে। এই অর্ডার নিয়ে দোকানকে মেসেজ করুন।',
      cod_not_available: 'এই অর্ডারে দোকান ক্যাশ অন ডেলিভারি নিচ্ছে না।',
      already_paid: 'এই অর্ডারের পেমেন্ট হয়ে গেছে।',
      cod_chosen: 'এই অর্ডারের টাকা এখন ডেলিভারির সময় দেবেন।',
      order_cancelled: 'এই অর্ডারটি বাতিল হয়েছে। এখনো চাইলে দোকানকে মেসেজ করুন।',
      generic: 'কাজটি হয়নি। ইন্টারনেট সংযোগ দেখে আবার চেষ্টা করুন।',
    },
  },
}

export const STATUS_COPY: Record<Lang, StatusCopy> = { en, bn }

/** Status screens use the shared checkout strings (totals, delivery…) plus their own. */
export type FullCopy = CheckoutCopy & StatusCopy

export function useStatusCopy(lang: Lang): FullCopy {
  return { ...useCheckoutCopy(lang), ...STATUS_COPY[lang] }
}
