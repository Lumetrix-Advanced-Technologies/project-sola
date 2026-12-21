/// <reference types="vite/client" />

interface ImportMetaEnv {
  /** Absolute owletly-core origin for builds served without the dev proxy. Default '' (same origin). */
  readonly VITE_OWLETLY_API_URL?: string
  /** The build's version or commit, sent with feedback reports. Default 'dev'. */
  readonly VITE_OWLETLY_BUILD?: string
}
