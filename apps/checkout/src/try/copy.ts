import type { Lang } from '../lib/lang'

const en = {
  docTitle: 'See it in 3D',
  mode3d: '3D',
  mode360: '360°',
  modes: 'View',
  dragHint: 'Drag to turn',
  spinHint: 'Drag to spin',
  arButton: 'See it in your room',
  arDesktop: 'Open this link on your phone to place it in your room.',
  loadingModel: (pct: string) => `Loading the 3D model, ${pct}%`,
  modelFailed: 'The 3D model could not load. The photos and price are below.',
  noAssets: 'A 3D view of this product is not ready yet.',
  unavailableTitle: 'This product is no longer available',
  unavailableText: 'Ask the shop in the chat about similar items.',
  offTag: (pct: string) => `${pct}% off`,
  was: 'Regular price',
  until: (when: string) => `Offer price until ${when}`,
  preOrder: 'Pre-order: ships when it arrives',
  order: 'Order now',
  ordering: 'Opening checkout',
  orderOff: {
    disabled: 'Ordering from this page is turned off. Message the shop to order.',
    links_unavailable: 'Ordering is not available right now. Message the shop to order.',
    not_sellable: 'This product cannot be ordered right now.',
  } as Record<string, string>,
  orderFailed: 'Checkout could not be opened. Try again, or message the shop.',
  variants: (n: string) => `${n} options available at checkout`,
}

export type TryCopy = typeof en

const bn: TryCopy = {
  docTitle: '৩ডি-তে দেখুন',
  mode3d: '৩ডি',
  mode360: '৩৬০°',
  modes: 'দেখার ধরন',
  dragHint: 'ঘোরাতে টানুন',
  spinHint: 'ঘোরাতে টানুন',
  arButton: 'ঘরে রেখে দেখুন',
  arDesktop: 'ঘরে রেখে দেখতে এই লিংকটি ফোনে খুলুন।',
  loadingModel: (pct) => `৩ডি মডেল লোড হচ্ছে, ${pct}%`,
  modelFailed: '৩ডি মডেলটি লোড হয়নি। ছবি আর দাম নিচে আছে।',
  noAssets: 'এই পণ্যের ৩ডি ভিউ এখনো তৈরি হয়নি।',
  unavailableTitle: 'এই পণ্যটি এখন আর পাওয়া যাচ্ছে না',
  unavailableText: 'একই রকম পণ্যের জন্য চ্যাটে দোকানকে জিজ্ঞেস করুন।',
  offTag: (pct) => `${pct}% ছাড়`,
  was: 'নিয়মিত দাম',
  until: (when) => `অফার দাম ${when} পর্যন্ত`,
  preOrder: 'প্রি-অর্ডার: পণ্য এলে পাঠানো হবে',
  order: 'অর্ডার করুন',
  ordering: 'চেকআউট খোলা হচ্ছে',
  orderOff: {
    disabled: 'এই পেজ থেকে অর্ডার বন্ধ আছে। অর্ডার করতে দোকানকে মেসেজ করুন।',
    links_unavailable: 'এখন অর্ডার নেওয়া যাচ্ছে না। অর্ডার করতে দোকানকে মেসেজ করুন।',
    not_sellable: 'এই পণ্যটি এখন অর্ডার করা যাচ্ছে না।',
  },
  orderFailed: 'চেকআউট খোলা যায়নি। আবার চেষ্টা করুন, বা দোকানকে মেসেজ করুন।',
  variants: (n) => `চেকআউটে ${n}টি অপশন থেকে বেছে নিতে পারবেন`,
}

export const TRY_COPY: Record<Lang, TryCopy> = { en, bn }
