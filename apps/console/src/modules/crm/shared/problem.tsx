import { ProblemError } from '@owletly/sdk'
import { problemNotice, sentence } from '@owletly/ui/problem'

export { fieldError } from '@owletly/ui/problem'

/** Plain-language messages for the problem codes sales and crm return most often. */
const CODE_MESSAGE: Record<string, string> = {
  version_conflict: 'Someone else changed this a moment ago. Reload it and try again.',
  invalid_transition: 'The order has moved on since you opened it. Reload to see its current status.',
  price_changed: 'A price changed in the catalog since this quote. Review the new total, then save again.',
  product_unavailable: 'One of the products is not sellable right now (archived or out of season).',
  insufficient_stock: 'Not enough stock to reserve one of the lines.',
  variant_required: 'Pick a size or colour: the product has variants.',
  voucher_not_found: 'That voucher code does not exist.',
  voucher_expired: 'That voucher has expired.',
  voucher_already_redeemed: 'That voucher was already used.',
  voucher_min_order_not_met: 'The order is below the voucher’s minimum amount.',
  voucher_not_for_this_customer: 'That voucher belongs to another customer.',
  vouchers_unavailable: 'Vouchers are turned off for this workspace.',
  manual_discounts_disabled: 'Manual discounts are turned off in sales settings.',
  order_not_editable: 'Dispatched orders can no longer be edited.',
  order_empty: 'Add at least one product.',
  returns_disabled: 'Returns are turned off for this workspace.',
  order_not_delivered: 'Only delivered orders can be returned.',
  nothing_to_return: 'Every unit of this order is already on a return.',
  phone_taken: 'Another contact already has this phone number.',
  identity_linked: 'That channel identity belongs to another contact.',
  lost_reason_required: 'Say why the deal was lost.',
  feature_disabled: 'This feature is turned off for the workspace.',
  user_required: 'Only signed-in teammates have a task list.',
  segment_exists: 'A segment with this name already exists.',
  contact_inactive: 'This contact is archived or merged.',
  catalog_unavailable: 'Stock is not answering. Try again in a minute.',
  inventory_unavailable: 'Stock is not answering. Try again in a minute.',
}

/** Humane sentence for a problem+json error; field errors are listed separately by <ProblemNotice>. */
export function problemMessage(error: unknown): string {
  if (error instanceof ProblemError) {
    if (error.isNetwork) return 'Could not reach Owletly. Check the connection, then try again.'
    if (error.status === 403 && error.code !== 'feature_disabled' && error.code !== 'user_required')
      return 'Your role cannot do this. Ask the workspace owner for access.'
    if (error.status === 503 && error.code === 'module_killed') return 'This part of Owletly is paused by the operations team. Nothing is lost.'
    if (CODE_MESSAGE[error.code]) return CODE_MESSAGE[error.code]!
    if (error.status >= 500) return 'Owletly is not answering right now. Try again in a minute.'
    if (error.code === 'validation_failed' && error.errors.some((e) => e.field && e.field !== '$')) return 'Some fields need a fix before this can be saved.'
    return sentence(error.detail || error.title)
  }
  return error instanceof Error ? error.message : String(error)
}

export const ProblemNotice = problemNotice({ message: problemMessage, text: (e) => sentence(e.message) })
