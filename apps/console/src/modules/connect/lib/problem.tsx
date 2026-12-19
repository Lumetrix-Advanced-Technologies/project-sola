import type { ReactNode } from 'react'
import { CircleX, RotateCw, WifiOff } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { Button, cn } from '@owletly/ui'

/** Problem codes of the connect and Meta connect APIs (and the consent return), in words the owner can act on. */
export const PROBLEM_TEXT: Record<string, string> = {
  // connecting
  platform_disabled: 'This platform is switched off by the Owletly team for now. Try again later.',
  live_gate_pending: 'This platform is not available yet: Owletly is still waiting for the platform’s approval.',
  access_denied: 'You chose not to allow access, so nothing was connected.',
  account_already_connected: 'That account is already connected to an Owletly workspace. Disconnect it there first.',
  state_expired: 'The connect request expired (they last 15 minutes). Start again.',
  state_used: 'This connect request was already used. Start again if the channel is not in your list.',
  state_invalid: 'The connect request could not be checked. Start again.',
  // consent binding (?connect=confirm): the approval came back to another browser than the one that started it
  not_the_starter: 'Only the person who started this connection can confirm it. Ask them to open the link while signed in, or start again yourself.',
  consent_expired: 'This connection request waited too long for a confirmation (15 minutes), so nothing was connected. Start again.',
  consent_answered: 'This connection request was already confirmed or declined. Your channel list is up to date.',
  invalid_state: 'The connect request could not be checked. Start again.',
  not_configured: 'Owletly’s app for this platform is not set up yet. Contact Owletly support.',
  unknown_platform: 'That platform is not supported.',
  invalid_shop: 'That shop address is not valid.',
  unsafe_url: 'That address cannot be reached safely (a private or local address). Use your shop’s public https address.',
  shopify_shop_invalid: 'That is not a Shopify store. Use your store name, its myshopify.com address or your Shopify admin link.',
  shopify_shop_mismatch: 'The store that answered is not the one you named. Start again with the right store.',
  oauth_error: 'The platform refused the connection. Start again; if it keeps happening, contact Owletly support.',
  oauth_code_missing: 'The platform did not send Owletly an access code. Start again.',
  authorize_failed: 'The platform did not accept the request. Start again.',
  keys_not_received: 'WooCommerce did not send the keys. Check that the shop uses https and that WooCommerce REST is on, then start again.',
  // alpha Phase 2 (2026-12-07)
  shop_code_required: 'Type the 8-digit code Owletly placed in your shop’s admin.',
  shop_code_invalid: 'That code does not match the one in your shop. Check it and try again.',
  shop_code_failed: 'Too many wrong codes, so this connection request was cancelled for safety. Start connecting again.',
  shop_code_unavailable: 'Owletly could not place the code in your shop. Ask Owletly’s team to help you connect (Assist me).',
  assist_closed: 'This help request is already closed.',
  decision_closed: 'This order was already decided. The list is up to date now.',
  not_channel_held: 'This listing’s stock is held by you, not the channel: change it in Stock instead.',
  account_move_not_allowed: 'This connection belongs to one account. To move it to another account, ask Owletly’s team first.',
  item_closed: 'Someone already handled this item. The list is up to date now.',
  not_acceptable: 'This line cannot be booked as reported. Ignore it, or fix its cause and match it again.',
  not_retryable: 'A line without an order cannot be matched again. Accept or ignore it.',
  settlement_conflict: 'A report with this settlement id was already imported with different lines. Check the file.',
  duplicate_warehouse: 'That location already shows a mapped warehouse’s stock. One quantity is never shown at two locations.',
  supplier_unknown: 'Owletly does not know that supplier yet. It appears once one of its products is linked.',
  woo_api_unavailable: 'The shop’s WooCommerce API did not answer. Check that the shop is online and the REST API is on.',
  google_no_merchant_account: 'That Google account has no Merchant Center account. Create one in Google Merchant Center, then connect again.',
  google_no_offline_access: 'Google did not grant lasting access. Connect again and allow every permission.',
  google_scope_denied: 'Google access to your products was not granted. Connect again and allow it.',
  whop_business_not_found: 'Whop did not find that business id. Check the id (it starts with biz_).',
  whop_no_business: 'That Whop account has no business. Create one on Whop first.',
  amazon_seller_missing: 'That Amazon account is not a seller account.',
  daraz_venture_unsupported: 'That Daraz country is not supported.',
  api_key_not_supported: 'This platform does not take a pasted API key.',
  api_key_invalid: 'The platform did not accept that API key. Copy it again from the platform’s dashboard.',
  api_key_account_mismatch: 'That API key belongs to a different account than the id you entered.',
  account_mismatch:
    'You signed in to a different account than the one this channel belongs to, so nothing changed. Reconnect with the same account, or connect the other account as a new channel.',
  platform_mismatch: 'That approval was for another platform, so nothing changed. Start again.',
  // running
  reconnect_required: 'The platform no longer accepts Owletly’s access. Reconnect it: nothing is lost.',
  connection_disconnected: 'This channel is disconnected. To sell there again, connect the account as a new channel.',
  connection_killed: 'The Owletly team stopped this connection for now. Nothing is lost; try again later.',
  publish_unavailable: 'This channel cannot publish now: it is paused, switched off, its catalog sync is off, or it cannot take products.',
  catalog_led_by_channel: 'This channel leads its own catalog (Settings, Catalog). Switch it to Owletly to publish from here.',
  nothing_to_publish: 'That product has no active variant to publish.',
  daraz_category_required: 'Daraz needs a category (and its attributes) before it can create this product. Add them under “Channel details”.',
  daraz_variation_missing: 'This variant does not exist on Daraz yet. Add it on Daraz, then publish again.',
  amazon_needs_asin: 'Amazon lists offers on existing products only: add the product’s barcode (GTIN) or an “asin” attribute.',
  amazon_no_marketplace: 'Choose at least one Amazon marketplace in Settings first.',
  capability_not_supported: 'This channel cannot do that.',
  unlinked_listing: 'Some of the order’s listings are not linked to your products yet. Link them under Listings and the order is retried.',
  version_conflict: 'Someone changed this connection a moment ago. Reload, then save again.',
  nothing_to_settle: 'Nothing is left to settle for those orders.',
  not_channel_fulfilled: 'The channel does not ship this order: book it with your courier instead.',
  fulfillment_unavailable: 'This channel cannot take shipments now: it is paused, switched off, or “Send tracking back” is off in its Settings.',
  not_failed: 'This order is not waiting any more: it was imported or dismissed in the meantime. The list is up to date now.',
  sourcing_order_placed: 'This supplier order is already placed and cannot be cancelled here. Cancel it in AliExpress.',
  sourcing_order_closed: 'This supplier order is already closed.',
  sourcing_unavailable: 'Sourcing is not available on this connection.',
  nothing_to_source: 'That order has no product from a supplier offer.',
  privacy_body_gone: 'The platform’s request details are no longer kept, so the export cannot be built.',
  not_a_data_request: 'Only a customer data request has an export.',
  not_simulated: 'This works in test mode only.',
  // Meta
  meta_connect_disabled: 'Facebook, Instagram and WhatsApp connect is switched off by the Owletly team for now.',
  meta_unavailable: 'Meta chat channels are not available right now. Try again in a little while.',
  meta_app_not_configured: 'Owletly’s Meta app is not set up yet, so live connect is not available. Contact Owletly support.',
  meta_session_invalid: 'This connect attempt could not be matched. Start again.',
  meta_session_expired: 'This connect attempt expired (15 minutes). Start again.',
  meta_session_used: 'This connect attempt was already used. Start again if a page is missing.',
  meta_consent_mismatch: 'What Meta returned does not match what was chosen. Start again.',
  meta_consent_decided: 'This consent was already answered. Start again.',
  meta_permission_missing: 'Meta did not grant every permission Owletly needs. Connect again and keep every box ticked.',
  meta_asset_not_granted: 'That page or number was not shared with Owletly. Connect again and select it.',
  meta_no_business: 'That Meta account has no business. Create one in Meta Business Suite first.',
  meta_token_invalid: 'Meta no longer accepts Owletly’s access. Connect again.',
  meta_asset_inactive: 'That page or number is disconnected.',
}

/** Plain sentence for a problem+json error (or a bare code from a consent return). */
export function problemMessage(error: unknown): string {
  if (typeof error === 'string') return PROBLEM_TEXT[error] ?? `The connection did not complete (${error}). Start again.`
  if (error instanceof ProblemError) {
    if (error.isNetwork) return 'Could not reach Owletly. Check the connection, then try again.'
    if (PROBLEM_TEXT[error.code]) return PROBLEM_TEXT[error.code]!
    if (error.status === 503 && error.code === 'module_killed') return 'Apps & channels is paused by the Owletly operations team. Nothing is lost; try again later.'
    if (error.status === 403) return 'Your role cannot do this. Ask the workspace owner or an admin.'
    if (error.status === 404) return 'This does not exist in this workspace (any more).'
    if (error.status === 429) return 'Too many requests in a row. Wait a moment, then try again.'
    if (error.status >= 500) return 'Owletly is not answering right now. Try again in a minute.'
    return error.detail || error.title
  }
  return error instanceof Error ? error.message : String(error)
}

/** Field-error lookup for forms: exact dotted path first, then by prefix. */
export function fieldError(error: unknown, ...fields: string[]): string | undefined {
  if (!(error instanceof ProblemError)) return undefined
  const map = error.fieldErrors()
  for (const f of fields) if (map[f]) return sentence(map[f])
  for (const f of fields) {
    const k = Object.keys(map).find((key) => key.startsWith(`${f}.`) || key.startsWith(`${f}[`))
    if (k) return sentence(map[k])
  }
  return undefined
}

function sentence(s: string | undefined): string | undefined {
  return s ? s.charAt(0).toUpperCase() + s.slice(1) : s
}

export const isForbidden = (e: unknown) => e instanceof ProblemError && e.status === 403
export const isNotFound = (e: unknown) => e instanceof ProblemError && e.status === 404

/** Inline error block: the plain sentence, the HTTP status and code (quoted to support) and a retry. */
export function ProblemNotice({
  error,
  title,
  onRetry,
  className,
  compact,
}: {
  error: unknown
  title?: ReactNode
  onRetry?: () => void
  className?: string
  compact?: boolean
}) {
  const p = error instanceof ProblemError ? error : null
  const Icon = p?.isNetwork ? WifiOff : CircleX
  const message = problemMessage(error)
  const fields = p?.errors.filter((e) => e.field && e.field !== '$') ?? []
  return (
    <div role="alert" className={cn('flex gap-3 rounded-lg border border-down/25 bg-down/6 text-sm', compact ? 'px-3 py-2' : 'px-4 py-3', className)}>
      <Icon className="mt-0.5 size-4 shrink-0 text-down" aria-hidden="true" />
      <div className="min-w-0 flex-1">
        <p className="font-medium text-fg">{title ?? message}</p>
        {title ? <p className="mt-0.5 text-fg-muted">{message}</p> : null}
        {fields.length ? (
          <ul className="mt-1.5 list-disc space-y-0.5 pl-4 text-fg-muted">
            {fields.map((f) => (
              <li key={f.field + f.code}>{sentence(f.message)}</li>
            ))}
          </ul>
        ) : null}
        {p && !compact ? (
          <p className="mt-1 text-xs text-fg-subtle">
            {p.status ? `HTTP ${p.status}` : 'No response'}
            {p.code ? `, ${p.code}` : ''}
          </p>
        ) : null}
      </div>
      {onRetry ? (
        <Button size="sm" variant="ghost" icon={<RotateCw />} onClick={onRetry} className="-my-0.5 shrink-0">
          Retry
        </Button>
      ) : null}
    </div>
  )
}
