/**
 * The game link the console shows to copy into a chat (IssueLink). owletly-core answers it absolute (play's
 * `public_base_url`, else OWLETLY_PUBLIC_BASE_URL: the shopper pages' origin, not the console's). A relative path from
 * an older or misconfigured server belongs to the shopper pages too, so it is joined to the deployment's `checkoutUrl`
 * (owletly-config.json, else VITE_OWLETLY_CHECKOUT_URL) and never to this console's own origin, which would name the
 * wrong app (hosting-topology.md WEB-8). Without a checkout URL it is `null`: the dialog says the link is incomplete
 * instead of showing one that leads nowhere.
 */
export function gameLinkUrl(url: string, checkoutUrl: string): string | null {
  const u = url.trim()
  if (/^https?:\/\//i.test(u)) return u
  const base = checkoutUrl.trim().replace(/\/+$/, '')
  if (!u || !base) return null
  return `${base}${u.startsWith('/') ? '' : '/'}${u}`
}
