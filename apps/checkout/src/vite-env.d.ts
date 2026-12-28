/// <reference types="vite/client" />

interface ImportMetaEnv {
  /** Absolute owletly-core origin, the fallback of owletly-config.json's apiUrl (src/main.tsx). Default '' (same origin). */
  readonly VITE_OWLETLY_API_URL?: string
  /** The console's and the public site's URLs, when owletly-config.json has none. */
  readonly VITE_OWLETLY_CONSOLE_URL?: string
  readonly VITE_OWLETLY_SITE_URL?: string
  /** '1' only in the shareable demo's builds (apps/demo). */
  readonly VITE_OWLETLY_DEMO?: string
}
