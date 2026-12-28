/**
 * The router's basename (kb/architecture/hosting-topology.md WEB-7): the build's base path (`vite build --base /app/`,
 * import.meta.env.BASE_URL) without its trailing slash, so the same build works at the root of a host or under a path
 * (one CDN domain serving /app/ and /ops/, a reverse proxy under a prefix, the shareable demo). None at the root, and
 * none for a relative base ('./'), which a single-page app's routes cannot use.
 */
export function basenameOf(base: string = import.meta.env.BASE_URL): string | undefined {
  if (!base || base.startsWith('.')) return undefined
  return `/${base.replace(/^\/+|\/+$/g, '')}`.replace(/^\/$/, '') || undefined
}
