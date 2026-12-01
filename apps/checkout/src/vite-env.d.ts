/// <reference types="vite/client" />

interface ImportMetaEnv {
  /** Absolute sola-core origin for builds served without the dev proxy. Default '' (same origin). */
  readonly VITE_SOLA_API_URL?: string
}
