import type { PolicyKind, ShopChecklistKey, ShopView } from '@owletly/sdk/modules/checkout'

/**
 * The shop's details and policies on its checkout pages (BUG-0600, founders' default for Q73): labels and the pure
 * rules the console page applies before owletly-core checks them again. Every text is the merchant's own; a template
 * is only a start, its [[blanks]] must be filled and the merchant confirms it reviewed the text before it is published.
 */

export const POLICY_LABEL: Record<PolicyKind, string> = {
  terms: 'Terms and conditions',
  refund: 'Refund and return policy',
  privacy: 'Privacy policy',
  delivery: 'Delivery times',
}

/** What each policy must say for SSLCommerz's website review (and for the shopper). */
export const POLICY_HELP: Record<PolicyKind, string> = {
  terms: 'How orders, prices and payment work at your shop, and how shoppers reach you with a complaint.',
  refund: 'When an item can be returned, and how many days a refund takes (for example 7 to 10 working days).',
  privacy: 'What you do with the name, phone number and address shoppers give you, and who you share them with.',
  delivery: 'How long delivery takes, for example inside Dhaka within 5 days and outside Dhaka within 10 days.',
}

/** The help under a policy; outside Bangladesh without the Dhaka zones. */
export function policyHelp(kind: PolicyKind, bangladesh: boolean): string {
  if (kind === 'delivery' && !bangladesh) return 'How long delivery takes and which carrier you use, for example within 3 to 5 working days.'
  return POLICY_HELP[kind]
}

/**
 * The workspace is in Bangladesh: its sellers show a registration number (trade licence, TIN, BIN…, DCOG 2021) and the
 * page speaks of trade licences and Dhaka. A server before 2026-12-19 sends neither field: it only knew Bangladesh.
 */
export function inBangladesh(view: Pick<ShopView, 'country' | 'identity_required'>): boolean {
  return view.identity_required ?? (view.country === undefined || view.country === 'BD')
}

export const CHECKLIST_LABEL: Record<ShopChecklistKey, string> = {
  legal_name: 'Legal name of your business',
  address: 'Business address',
  phone: 'Phone number for shoppers',
  email: 'E-mail address for shoppers',
  identity_number: 'Trade licence or other registration number',
  'policy.terms': 'Terms and conditions',
  'policy.refund': 'Refund and return policy',
  'policy.privacy': 'Privacy policy',
  'policy.delivery': 'Delivery times',
}

/** The business identity numbers a shop can show (shield's `merchant_identity_type`). */
export const IDENTITY_TYPES = [
  { value: 'trade_licence', label: 'Trade licence' },
  { value: 'tin', label: 'TIN' },
  { value: 'bin', label: 'BIN' },
  { value: 'vat_enlistment', label: 'VAT enlistment' },
  { value: 'ubid', label: 'UBID' },
  { value: 'dbid', label: 'DBID' },
  { value: 'pra', label: 'PRA' },
] as const

const BLANK = /\[\[[^[\]]*\]\]/g
const escapeRe = (s: string) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')

/** The words of a template's blanks ("[[number of days]]" → "number of days"): what is left of one is still a blank. */
export function blankWords(template: string): string[] {
  return [...new Set((template.match(BLANK) ?? []).map((b) => b.slice(2, -2).trim()).filter(Boolean))]
}

/**
 * How many template blanks a text still has. owletly-core counts the same way and refuses to publish while one is left
 * (422 `template_blanks_left`, BUG-0600 review): whole ones ([[…]]), what is left of one whose brackets were partly
 * deleted (the template's `words` next to a bracket: "[[number of days", "[number of days]"), and any [[ or ]] alone.
 */
export function blanksIn(text: string, words: string[] = []): number {
  let n = text.match(BLANK)?.length ?? 0
  let rest = text.replace(BLANK, ' ')
  if (words.length) {
    const alt = [...words]
      .sort((a, b) => b.length - a.length)
      .map(escapeRe)
      .join('|')
    const left = new RegExp(`\\[+\\s*(?:${alt})\\s*\\]*|\\[*\\s*(?:${alt})\\s*\\]+`, 'gi')
    n += rest.match(left)?.length ?? 0
    rest = rest.replace(left, ' ')
  }
  return n + (rest.match(/\[\[/g)?.length ?? 0) + (rest.match(/\]\]/g)?.length ?? 0)
}

/** "4 of 9 done". */
export function checklistSummary(view: Pick<ShopView, 'checklist'>): { done: number; total: number } {
  return { done: view.checklist.filter((c) => c.done).length, total: view.checklist.length }
}

/** Why the publish button is off ('' = it can publish). `words`: the blanks of the template the text started from. */
export function publishBlocker(
  draft: string,
  published: string | undefined,
  reviewed: boolean,
  words: string[] = [],
): '' | 'empty' | 'unchanged' | 'blanks' | 'review' {
  const text = draft.trim()
  if (!text) return 'empty'
  if (published !== undefined && text === published.trim()) return 'unchanged'
  if (blanksIn(text, words)) return 'blanks'
  if (!reviewed) return 'review'
  return ''
}
