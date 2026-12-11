/**
 * The internal alpha (founders A-01, A-14): the console admits only allow-listed testers and sign-up is closed. The
 * build says whether to show the alpha's notes: VITE_OWLETLY_ALPHA=0 turns them off for the live console after
 * graduation (kb/runbooks/alpha.md §10); unset means on, so an alpha build can never forget them.
 */
export const ALPHA = (import.meta.env.VITE_OWLETLY_ALPHA ?? '1') !== '0'

/** The build that is running (VITE_OWLETLY_BUILD: a version or a commit), for feedback reports. */
export const BUILD = import.meta.env.VITE_OWLETLY_BUILD || 'dev'

/**
 * The public site (owletly.com) next to this console (app.owletly.com): its legal pages. A console on another host
 * (localhost, a preview) links to owletly.com.
 */
export function siteOrigin(hostname: string = typeof window === 'undefined' ? '' : window.location.hostname): string {
  return hostname.startsWith('app.') ? `https://${hostname.slice(4)}` : 'https://owletly.com'
}

export const testerAgreementUrl = (hostname?: string) => `${siteOrigin(hostname)}/legal/alpha-tester-agreement/`
export const SUPPORT_EMAIL = 'support@owletly.com'
