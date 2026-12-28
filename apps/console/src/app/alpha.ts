import { runtime } from './runtime'

/**
 * The internal alpha (founders A-01, A-14): the console admits only allow-listed testers and sign-up is closed. The
 * build says whether to show the alpha's notes: VITE_OWLETLY_ALPHA=0 turns them off for the live console after
 * graduation (kb/runbooks/alpha.md §10); unset means on, so an alpha build can never forget them.
 */
export const ALPHA = (import.meta.env.VITE_OWLETLY_ALPHA ?? '1') !== '0'

/** The build that is running (VITE_OWLETLY_BUILD: a version or a commit), for feedback reports. */
export const BUILD = import.meta.env.VITE_OWLETLY_BUILD || 'dev'

/** The public site when this deployment names none: owletly.com, where the legal pages are published. */
export const DEFAULT_SITE = 'https://owletly.com'

/**
 * The public site next to this console, for its legal pages: the deployment's `siteUrl` (owletly-config.json, else the
 * build's VITE_OWLETLY_SITE_URL; ./runtime.ts), else owletly.com. It is configured, never guessed from this page's host
 * name (hosting-topology.md WEB-8): a console off app.<domain> (a CDN, a preview) links to the right site, and the
 * bundled web image sets it to https://<domain> (deploy/prod/web.Dockerfile).
 */
export function siteOrigin(configured: string = runtime.siteUrl): string {
  return configured.replace(/\/+$/, '') || DEFAULT_SITE
}

export const testerAgreementUrl = (configured?: string) => `${siteOrigin(configured)}/legal/alpha-tester-agreement/`
export const SUPPORT_EMAIL = 'support@owletly.com'
