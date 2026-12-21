import { ProblemError } from '@owletly/sdk'
import type { PolicyKind, PolicyVersion, PublicSite } from '@owletly/sdk/modules/checkout'

/**
 * The consent box before paying online (BUG-0600; SSLCommerz's website review asks for "an unchecked checkbox before
 * placing the order" linking the shop's terms, refund and privacy policies). The server says which published policies
 * the shopper agrees to (`site.consent_policies`); nothing published, nothing to agree to, so no box. Pure, so it is
 * unit tested directly.
 */

/** The published policies the box names, in the server's order ([] = no box). */
export function consentPolicies(site: Pick<PublicSite, 'policies' | 'consent_policies'> | undefined): PolicyKind[] {
  if (!site) return []
  return (site.consent_policies ?? []).filter((k) => site.policies?.some((p) => p.kind === k))
}

/** The box is asked for when the shopper is about to pay online and the shop published something to agree to. */
export function needsConsent(site: Pick<PublicSite, 'policies' | 'consent_policies'> | undefined, payingOnline: boolean): boolean {
  return payingOnline && consentPolicies(site).length > 0
}

/**
 * The versions of the policies the box names, as this page shows them (`accepted_policies`): the server records them,
 * and refuses with 409 `policies_changed` when the shop has published others since the page loaded, so a consent never
 * names a text the shopper was not offered.
 */
export function consentVersions(site: Pick<PublicSite, 'policies' | 'consent_policies'> | undefined): PolicyVersion[] {
  const kinds = consentPolicies(site)
  return (site?.policies ?? []).filter((p) => kinds.includes(p.kind)).map((p) => ({ kind: p.kind, version: p.version }))
}

/** The shop changed a policy since the page loaded (checkout 409 `policies_changed`, shield 422 `consent_required`). */
export function isConsentStale(e: unknown): boolean {
  return e instanceof ProblemError && (e.is('policies_changed') || e.is('consent_required'))
}

/** How a press of the advance page's pay button ended (`payAfterConsent`). */
export type AdvanceConsentStep = { kind: 'paying' } | { kind: 'required' } | { kind: 'changed' } | { kind: 'failed'; error: unknown }

/**
 * The advance-fee page's pay button (BUG-0600): when the shop published policies to agree to, the shopper ticks the
 * box first, and the consent (the versions this page shows) is recorded with checkout BEFORE shield's pay is called,
 * which refuses without it. Unticked, or not recorded, nothing is paid. Pure but for the two calls it is given, so the
 * order is unit tested.
 */
export async function payAfterConsent(o: {
  site: Pick<PublicSite, 'policies' | 'consent_policies'> | undefined
  ticked: boolean
  /** Records the consent (checkout.consent with the link token). */
  record: (accepted: PolicyVersion[]) => Promise<unknown>
  /** Starts paying (shield's pay, or resuming the open attempt). */
  pay: () => void
}): Promise<AdvanceConsentStep> {
  if (needsConsent(o.site, true)) {
    if (!o.ticked) return { kind: 'required' }
    try {
      await o.record(consentVersions(o.site))
    } catch (e) {
      return isConsentStale(e) ? { kind: 'changed' } : { kind: 'failed', error: e }
    }
  }
  o.pay()
  return { kind: 'paying' }
}

/** Paragraphs of a policy as the shop wrote it: blank lines separate them, single line breaks stay inside one. */
export function paragraphsOf(body: string): string[] {
  return body
    .replace(/\r\n?/g, '\n')
    .split(/\n\s*\n/)
    .map((p) => p.trim())
    .filter(Boolean)
}

/** A text written in Bangla (any Bengali letter): the sheet marks it so the Bengali face is used. */
export function isBangla(text: string): boolean {
  return /[ঀ-৿]/.test(text)
}
