/** /o/:token is the only route. Tokens are opaque, URL-safe strings (signed + expiring server-side). */
export function matchOrderToken(pathname: string): string | null {
  const m = /^\/o\/([A-Za-z0-9_-]{4,256})\/?$/.exec(pathname)
  return m?.[1] ?? null
}
