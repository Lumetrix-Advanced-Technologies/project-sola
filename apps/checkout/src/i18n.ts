export type Lang = 'en' | 'bn'

const en = {
  langName: 'English',
  title: 'Confirm your order',
  subtitle: 'Check your items, tell us where to deliver, and choose how to pay.',
  items: 'Your items',
  remove1: 'One less',
  add1: 'One more',
  qtyOf: (n: string) => `Quantity ${n}`,
  delivery: 'Where should we deliver?',
  name: 'Full name',
  phone: 'Mobile number',
  phoneHelp: 'The courier calls this number before delivery.',
  district: 'District',
  districtPick: 'Choose your district',
  area: 'Area or thana',
  areaHint: 'Mirpur 10, Agrabad…',
  address: 'House, road and a landmark',
  addressHint: 'House 12, Road 5, near the mosque',
  note: 'Note for the seller (optional)',
  payment: 'How would you like to pay?',
  cod: 'Cash on delivery',
  codText: 'Pay the rider when your order arrives.',
  advance: 'Pay now with bKash or Nagad',
  advanceText: (save: string) => `Save ${save}, and your parcel ships first.`,
  summary: 'Order summary',
  itemsLine: (n: string) => `Items (${n})`,
  deliveryLine: 'Delivery',
  insideDhaka: 'inside Dhaka',
  outsideDhaka: 'outside Dhaka',
  deliveryPending: 'Choose a district',
  discount: 'Advance payment saving',
  total: 'Total',
  ctaCod: 'Place order',
  ctaAdvance: 'Pay and place order',
  protectedBy: 'Protected by',
  expires: (when: string) => `This link works until ${when}.`,
  errName: 'Enter your name.',
  errPhone: 'Enter an 11-digit mobile number that starts with 01.',
  errDistrict: 'Choose your district.',
  errAddress: 'Add your house and road so the rider can find you.',
  fixErrors: 'A few details are missing. Check the highlighted fields.',
  placedTitle: 'Order placed',
  placedText: (phone: string) => `We will call ${phone} to confirm before your parcel ships.`,
  orderNo: 'Order number',
  payNext: 'You will be taken to bKash or Nagad to pay once the seller connects payments.',
  demo: 'Demo order. Nothing is charged or sent.',
  badLinkTitle: 'This order link is not valid',
  badLinkText: 'It may have expired. Ask the seller for a new link in the chat.',
}

export type Copy = typeof en

const bn: Copy = {
  langName: 'বাংলা',
  title: 'আপনার অর্ডার নিশ্চিত করুন',
  subtitle: 'পণ্যগুলো দেখে নিন, ডেলিভারির ঠিকানা দিন, আর কীভাবে পেমেন্ট করবেন বেছে নিন।',
  items: 'আপনার পণ্য',
  remove1: 'একটি কমান',
  add1: 'একটি বাড়ান',
  qtyOf: (n) => `পরিমাণ ${n}`,
  delivery: 'কোথায় ডেলিভারি দেব?',
  name: 'পূর্ণ নাম',
  phone: 'মোবাইল নম্বর',
  phoneHelp: 'ডেলিভারির আগে কুরিয়ার এই নম্বরে কল করবে।',
  district: 'জেলা',
  districtPick: 'জেলা বেছে নিন',
  area: 'এলাকা বা থানা',
  areaHint: 'মিরপুর ১০, আগ্রাবাদ…',
  address: 'বাসা, রোড ও পরিচিত কোনো স্থান',
  addressHint: 'বাসা ১২, রোড ৫, মসজিদের পাশে',
  note: 'বিক্রেতার জন্য নোট (ঐচ্ছিক)',
  payment: 'কীভাবে পেমেন্ট করবেন?',
  cod: 'ক্যাশ অন ডেলিভারি',
  codText: 'পণ্য হাতে পেয়ে রাইডারকে টাকা দিন।',
  advance: 'বিকাশ বা নগদে এখনই পেমেন্ট',
  advanceText: (save) => `${save} সাশ্রয় হবে, আর আপনার পার্সেল আগে পাঠানো হবে।`,
  summary: 'অর্ডারের হিসাব',
  itemsLine: (n) => `পণ্য (${n}টি)`,
  deliveryLine: 'ডেলিভারি চার্জ',
  insideDhaka: 'ঢাকার ভেতরে',
  outsideDhaka: 'ঢাকার বাইরে',
  deliveryPending: 'জেলা বেছে নিন',
  discount: 'অগ্রিম পেমেন্টে সাশ্রয়',
  total: 'মোট',
  ctaCod: 'অর্ডার করুন',
  ctaAdvance: 'পেমেন্ট করে অর্ডার করুন',
  protectedBy: 'সুরক্ষায়',
  expires: (when) => `এই লিংকটি ${when} পর্যন্ত চালু থাকবে।`,
  errName: 'আপনার নাম লিখুন।',
  errPhone: '০১ দিয়ে শুরু ১১ সংখ্যার মোবাইল নম্বর দিন।',
  errDistrict: 'জেলা বেছে নিন।',
  errAddress: 'রাইডার যেন খুঁজে পায়, তাই বাসা ও রোড লিখুন।',
  fixErrors: 'কিছু তথ্য বাকি আছে। চিহ্নিত ঘরগুলো দেখুন।',
  placedTitle: 'অর্ডার হয়েছে',
  placedText: (phone) => `পার্সেল পাঠানোর আগে নিশ্চিত করতে ${phone} নম্বরে কল করা হবে।`,
  orderNo: 'অর্ডার নম্বর',
  payNext: 'বিক্রেতা পেমেন্ট চালু করলে আপনাকে বিকাশ বা নগদে নিয়ে যাওয়া হবে।',
  demo: 'এটি ডেমো অর্ডার। কোনো টাকা কাটা বা অর্ডার পাঠানো হবে না।',
  badLinkTitle: 'এই অর্ডার লিংকটি সঠিক নয়',
  badLinkText: 'লিংকের মেয়াদ শেষ হতে পারে। চ্যাটে বিক্রেতার কাছে নতুন লিংক চেয়ে নিন।',
}

export const COPY: Record<Lang, Copy> = { en, bn }

const KEY = 'sola.checkout.lang'

/** Remembered choice, else Bengali when the phone is set to Bengali, else English. */
export function initialLang(): Lang {
  try {
    const stored = localStorage.getItem(KEY)
    if (stored === 'en' || stored === 'bn') return stored
  } catch {
    /* storage blocked */
  }
  return typeof navigator !== 'undefined' && navigator.language.toLowerCase().startsWith('bn') ? 'bn' : 'en'
}

export function rememberLang(lang: Lang): void {
  try {
    localStorage.setItem(KEY, lang)
  } catch {
    /* storage blocked: the choice lasts for this visit */
  }
}
