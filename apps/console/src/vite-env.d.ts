/// <reference types="vite/client" />

interface ImportMetaEnv {
  /** Absolute owletly-core origin, the fallback of owletly-config.json's apiUrl (src/app/runtime.ts). Default '' (same origin). */
  readonly VITE_OWLETLY_API_URL?: string
  /** The console's, the public site's and the shopper pages' URLs (cross-app links), when owletly-config.json has none. */
  readonly VITE_OWLETLY_CONSOLE_URL?: string
  readonly VITE_OWLETLY_SITE_URL?: string
  readonly VITE_OWLETLY_CHECKOUT_URL?: string
  /** '1' only in the shareable demo's builds (apps/demo). */
  readonly VITE_OWLETLY_DEMO?: string
  /** '0' for a console without the internal alpha's notes (after graduation). Default on. */
  readonly VITE_OWLETLY_ALPHA?: string
  /** The build's version or commit, sent with feedback reports. Default 'dev'. */
  readonly VITE_OWLETLY_BUILD?: string
}
