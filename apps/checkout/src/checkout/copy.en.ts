/** Checkout form copy, English. Loaded on its own: a shopper downloads only the language they read. */
const en = {
  docTitle: 'Confirm your order',
  title: 'Confirm your order',
  subtitle: 'Check your items, tell us where to deliver, and choose how to pay.',
  linkUntil: (when: string) => `This link works until ${when}.`,

  items: 'Your items',
  remove1: 'One less',
  add1: 'One more',
  qtyOf: (name: string, n: string) => `${name}: quantity ${n}`,
  removeLine: 'Remove',
  addBack: 'Add back',
  removedLine: 'Removed from this order',
  was: 'Regular price',
  each: 'each',
  preOrder: 'Pre-order',
  unavailable: 'Out of stock',
  chooseVariant: 'Choose an option',
  fixedCart: 'The shop set these items for you.',

  delivery: 'Where should we deliver?',
  name: 'Full name',
  phone: 'Mobile number',
  phoneHelp: 'The rider calls this number before delivery.',
  phoneKeep: (masked: string) => `Leave blank to use ${masked}, the number the shop has.`,
  savedAddress: 'Deliver to my saved address',
  newAddress: 'Use a different address',
  district: 'District',
  districtPick: 'Choose your district',
  area: 'Area or thana',
  areaHint: 'Mirpur 10, Agrabad…',
  address: 'House, road and a landmark',
  addressHint: 'House 12, Road 5, near the mosque',
  note: 'Note for the shop (optional)',
  noteHint: 'Gift wrap, best time to call…',

  /**
   * The international address and the shop's own shipping (outside Bangladesh, `address_form.model: 'international'`;
   * BUG-0490). Field labels for a country whose rules the server knows come from the server (`city_label`…).
   */
  intl: {
    title: 'Your details',
    method: 'How would you like to get it?',
    ship: 'Ship it to me',
    shipText: 'Shipped to the address below.',
    freeOver: (amount: string) => `Free shipping on orders of ${amount} or more.`,
    pickup: 'Pick it up from the shop',
    pickupText: 'Free. The shop lets you know when it is ready.',
    country: 'Country',
    line1: 'Street address',
    line1Hint: '1 George Street',
    line2: 'Apartment, suite or unit (optional)',
    regionPick: 'Choose',
    optional: '(optional)',
    phone: 'Phone (optional)',
    phoneHelp: 'Only if the shop or courier needs to reach you.',
    phonePlaceholder: '+61 412 345 678',
    shippingLine: 'Shipping',
    pickupLine: 'Pickup',
    savedAddress: 'Ship to my saved address',
    err: {
      phone: { invalid_intl: 'Enter a phone number with its country code, like +61 412 345 678.', invalid: 'Enter a phone number with its country code, like +61 412 345 678.' },
      line1: { required_intl: 'Enter your street address.', required: 'Enter your street address.' },
      country: { required: 'Choose your country.', not_shipped: 'The shop does not ship to this country.', invalid: 'Choose your country.' },
      city: { required: 'Enter your city or suburb.' },
      region: { required: 'Choose your state or region.', unknown_region: 'Choose your state or region from the list.' },
      post_code: { required: 'Enter your postcode.', invalid_postcode: 'Check your postcode.', invalid: 'Check your postcode.' },
      delivery: { required: 'The shop does not offer pickup. Choose shipping.', invalid: 'Choose shipping or pickup.' },
    } as Record<string, Record<string, string>>,
  },

  payment: 'How would you like to pay?',
  codText: 'Pay the rider in cash when your parcel arrives.',
  advanceText: 'After you place the order, this page shows how to pay.',
  /** Online choices: paid now on the provider's own page; the order is confirmed once the payment is in. */
  onlineText: {
    bkash: 'Pay now in the bKash app or page. Your order is confirmed as soon as it is paid.',
    card: 'Pay now by Visa or Mastercard on a secure card page. The shop never sees your card number.',
    other: 'Pay now on the payment page. Your order is confirmed as soon as it is paid.',
  } as Record<string, string>,
  testMode: 'Test',
  testModeHint: 'Test payment: no real money moves.',
  /**
   * A cart with a pre-order item where only a small advance may be taken for goods not ready to ship (Bangladesh;
   * `payment.online_blocked_for_pre_order`, BUG-1012): the pay-now choices are hidden.
   */
  preOrderPayOnDelivery: 'Your order has a pre-order item, so the full price cannot be paid in advance: you pay on delivery. The shop may ask a small advance first.',
  preOrderNoWayToPay: 'Pre-order items cannot be paid in full in advance, and this shop takes no cash on delivery. Message the shop to order them.',

  voucher: 'Voucher code',
  haveVoucher: 'Have a voucher code?',
  voucherHint: 'K7M2-9QXT',
  apply: 'Apply',
  removeVoucher: 'Remove',
  voucherApplied: (code: string) => `Voucher ${code} applied`,
  voucherFreeDelivery: 'Free delivery',

  summary: 'Order summary',
  itemsLine: (n: string) => `Items (${n})`,
  deliveryLine: 'Delivery',
  deliveryTo: (d: string) => `Delivery to ${d}`,
  deliveryPending: 'Choose a district',
  free: 'Free',
  discount: 'Discount',
  total: 'Total',
  /** The page's own sum while no server quote is available (BUG-1054): it cannot include a tax added on top. */
  totalBeforeTax: 'Subtotal, before any added tax',
  payOnDelivery: 'You pay on delivery',
  payNowNote: 'You pay this now, on the next page',
  updating: 'Updating the total',
  /** The tax's name comes from the server (`totals.tax_label`: VAT, GST), never a fixed "VAT" (BUG-0549). */
  taxIncluded: (label: string) => `Prices include ${label}.`,
  /** The line of a tax added on top of the prices. */
  taxLine: (label: string) => label || 'Tax',

  ctaPlace: 'Place order',
  placing: 'Placing your order',
  ctaPay: 'Continue to payment',
  placingPay: 'Saving your order',
  fixErrors: (n: string) => (n === '1' ? 'One detail needs your attention.' : `${n} details need your attention.`),

  // field errors
  err: {
    name: { required: 'Enter your name.' },
    phone: { required: 'Enter your mobile number.', invalid: 'Enter an 11-digit mobile number that starts with 01, like 01712345678.' },
    line1: { required: 'Add your house and road so the rider can find you.' },
    district: { required: 'Choose your district.' },
    area: { required: 'Enter your area or thana.' },
    variant: { required: 'Choose an option for this item.' },
    payment: { required: 'This way to pay is not available. Choose another.' },
  } as Record<string, Record<string, string>>,

  // problems on submit / quote
  problem: {
    price_changed: 'A price changed since you opened this page. Check the new total, then place the order again.',
    insufficient_stock: 'One of the items just sold out in the amount you chose. Lower the quantity or remove it.',
    product_unavailable: 'One of the items is no longer available. Remove it to continue.',
    variant_required: 'Choose a size or colour for every item.',
    qty_edit_disabled: 'The shop fixed the quantities on this link.',
    link_used: 'An order was already placed with this link. Ask the shop for a new link if you want to order again.',
    rate_limited: 'Too many tries in a short time. Wait a few minutes and try again.',
    network: 'Could not reach the shop. Check your connection: your details are still here, try again.',
    generic: 'The order could not be placed. Nothing was charged. Try again in a moment.',
    order_phone_missing: 'The shop needs to add your phone number to this order first. Ask them in the chat.',
    currency_mismatch: 'These items cannot be ordered together. Ask the shop for a new link.',
    orders_unavailable: 'The shop cannot take orders right now. Try again in a few minutes.',
    payments_unavailable: 'Paying online is not possible right now. Choose cash on delivery, or try again in a few minutes.',
    provider_disabled: 'Paying online is not possible right now. Choose cash on delivery, or try again in a few minutes.',
    prepayment_not_for_pre_order: 'Pre-order items cannot be paid in full in advance. Choose cash on delivery; the shop may ask a small advance.',
  } as Record<string, string>,
  voucherErr: {
    voucher_not_for_this_customer: 'That code belongs to another customer.',
    voucher_min_order_not_met: 'Your order is below the minimum for this code.',
    voucher_already_redeemed: 'That code was already used.',
    vouchers_unavailable: 'Voucher codes cannot be checked right now. Try again in a moment.',
    voucher_not_found: 'That code does not exist. Check it and try again.',
    voucher_used: 'That code was already used.',
    voucher_expired: 'That code has expired.',
    voucher_min_order: 'Your order is below the minimum for this code.',
    voucher_wrong_contact: 'That code belongs to another customer.',
    voucher_not_applicable: 'A voucher cannot be added to this order.',
    vouchers_disabled: 'This shop does not take voucher codes.',
    generic: 'That code cannot be used on this order.',
  } as Record<string, string>,
}

export type CheckoutCopy = typeof en
export default en
