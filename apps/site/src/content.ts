/**
 * What owletly.com says. Founders' answers of 2026-12-07: the name is written "Owletly" in running text (B-01; the logo
 * stays the lower-case wordmark until CF-16), the public company line is "Lumetrix · Owletly team" (B-01, NEW-1) and no
 * other entity is named; the alpha is invite-only (A-14: allow-listed testers, self-registration later); the waitlist and
 * contact go to the support mailbox on Owletly's own mail server (P2-12); support hours 10:00-22:00 Dhaka time (A-20).
 * D-587: Owletly is a dashboard for business owners and never takes their buyers' money.
 */
import { PRODUCTS, PRODUCT_ORDER } from '../../../packages/ui/src/brand/products.js'

export const COMPANY = 'Lumetrix · Owletly team'
export const SUPPORT_EMAIL = 'support@owletly.com'
export const PRIVACY_EMAIL = 'privacy@owletly.com'
export const SUPPORT_HOURS = '10:00 to 22:00 Dhaka time'

export const mailto = (to: string, subject?: string, body?: string): string => {
  const q = [subject ? `subject=${encodeURIComponent(subject)}` : '', body ? `body=${encodeURIComponent(body)}` : ''].filter(Boolean).join('&')
  return `mailto:${to}${q ? `?${q}` : ''}`
}

export const WAITLIST_HREF = mailto(
  SUPPORT_EMAIL,
  'Owletly waitlist',
  'Hello Owletly team,\n\nPlease add my business to the waitlist.\n\nBusiness name:\nWhat we sell:\nWhere we sell (Facebook, Instagram, WhatsApp, a shop, a website):\nCity:\n',
)

export interface FamilyCard {
  id: 'erp' | 'keeper' | 'live' | 'edu' | 'xr'
  /** "owl" + the coloured suffix */
  suffix: string
  name: string
  tagline: string
  taglineBn: string
  /** What it does, in a shop owner's words. */
  does: string
}

const DOES: Record<FamilyCard['id'], string> = {
  erp: 'Books, stock and profit, plus a delivery-risk check before every cash-on-delivery order leaves the shop.',
  keeper: 'Your AI shopkeeper that never sleeps: one inbox for every chat, your customers, orders, checkout links and games.',
  live: 'Sell live and turn comments into orders while the stream is still running.',
  edu: 'Short lessons that teach you and your team the parts of Owletly you use.',
  xr: 'Let shoppers try a product on in AR or turn it around in 3D before they order.',
}

/** The five products, in the family order, with the brand's own names and taglines (packages/ui, brand/tokens.json). */
export const FAMILY: FamilyCard[] = PRODUCT_ORDER.map((id) => {
  const p = PRODUCTS[id as FamilyCard['id']]
  return { id: id as FamilyCard['id'], suffix: p.word, name: p.name, tagline: p.tagline, taglineBn: p.taglineBn, does: DOES[id as FamilyCard['id']] }
})

export interface Principle {
  title: string
  text: string
}

export const PRINCIPLES: Principle[] = [
  {
    title: 'Your buyers pay you, not us',
    text: 'Payments from your customers go straight to your own bKash, card or bank account. Owletly never holds your buyers’ money and takes no cut of your sales.',
  },
  {
    title: 'Pay only for what you use',
    text: 'Each product will be priced on its own, so a one-person shop never pays for tools it does not need.',
  },
  {
    title: 'You stay in charge',
    text: 'Owletly’s AI works from your own prices and stock, and you decide what it may do on its own in your shop’s name.',
  },
  {
    title: 'Built for how Bangladesh sells',
    text: 'Chats on Facebook, Instagram and WhatsApp, cash on delivery, Bangla and English. Online shops first; physical stores and branches next.',
  },
]

export interface LegalPage {
  slug: string
  file: string
  /** The name in lists and the footer. */
  label: string
  /** One line for the legal index. */
  summary: string
  /** Linked from every page footer and the legal index. The tester agreement is linked only for testers. */
  listed: boolean
}

export const LEGAL_PAGES: LegalPage[] = [
  { slug: 'terms', file: 'terms-of-service.md', label: 'Terms of service', summary: 'The agreement between your business and Owletly.', listed: true },
  { slug: 'privacy', file: 'privacy-policy.md', label: 'Privacy policy', summary: 'What personal information Owletly handles, why, and your rights.', listed: true },
  { slug: 'acceptable-use', file: 'acceptable-use.md', label: 'Acceptable use', summary: 'What businesses may and may not do with Owletly.', listed: true },
  { slug: 'data-deletion', file: 'data-deletion.md', label: 'Data deletion', summary: 'How to remove Owletly’s access to your accounts and have your data deleted.', listed: true },
  {
    slug: 'alpha-tester-agreement',
    file: 'alpha-tester-agreement.md',
    label: 'Alpha tester agreement',
    summary: 'For the shops testing the Owletly alpha.',
    listed: false,
  },
]

export const legalPath = (slug: string): string => `/legal/${slug}/`
