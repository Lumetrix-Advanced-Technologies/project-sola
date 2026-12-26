import { ProblemError } from '@owletly/sdk'
import { fieldLabel as label, problemNotice } from '@owletly/ui/problem'

export { fieldError } from '@owletly/ui/problem'

/** Plain sentences for the play problem codes (kb/architecture/modules/play.md §5). */
const PLAY_PROBLEM: Record<string, string> = {
  version_conflict: 'Someone else changed this campaign while you were editing. Reload it and apply your changes again.',
  invalid_transition: 'The campaign cannot move to that state from where it is now.',
  campaign_ended: 'This campaign has ended. Ended campaigns are kept as a record and cannot change.',
  campaign_not_deletable: 'This campaign already ran, so it cannot be deleted. End it instead.',
  prize_has_history: 'This prize was already won, so it cannot be deleted. Switch it off instead.',
  prize_locked: 'This prize was already won, so its type and terms are fixed. You can still change its chance, stock, label and colour.',
  kind_locked: 'The game type can only change while the campaign is a draft.',
  no_prizes: 'Add at least one prize that can come up (active, with a chance above zero) before starting.',
  no_winning_prize: 'Add at least one prize that gives a voucher. A wheel of only “Try again” cannot start.',
  too_many_prizes: 'A campaign can have at most 24 prizes.',
  voucher_redeemed: 'This voucher was already used on an order, so it belongs to that order now.',
  code_search_forbidden: 'Your role cannot search vouchers by code.',
  crm_unavailable: 'Customers cannot be looked up right now, so game links cannot be issued. Try again in a minute.',
  game_disabled: 'This game type is switched off for your workspace. Ask the Owletly team to switch it on.',
  contact_required: 'Pick a customer: shareable links without a customer are switched off for your workspace.',
  not_eligible: 'This customer does not meet the campaign’s eligibility rules.',
  campaign_exhausted: 'Every prize is used up or over budget right now.',
}

export function problemMessage(error: unknown): string {
  if (error instanceof ProblemError) {
    if (error.isNetwork) return 'Could not reach Owletly. Check the connection, then try again.'
    if (error.status === 403 && error.code !== 'code_search_forbidden') return 'Your role cannot do this. Ask the workspace owner for access.'
    if (error.status === 503 && error.code === 'module_killed') return 'Games is paused by the operations team. Vouchers already issued keep working.'
    if (PLAY_PROBLEM[error.code]) return PLAY_PROBLEM[error.code]!
    if (error.code === 'validation_failed' && error.errors.length) return 'Some fields need a fix before this can be saved.'
    if (error.status === 404) return 'This was not found in this workspace.'
    if (error.status >= 500) return 'Owletly is not answering right now. Try again in a minute.'
    return error.detail || error.title
  }
  return error instanceof Error ? error.message : String(error)
}

/** "prizes[0].value" → "Prize 1 value". */
const fieldLabel = (field: string) => label(field.replace(/^prizes\[(\d+)\]/, (_, i: string) => `Prize ${Number(i) + 1}`))

export const ProblemNotice = problemNotice({ message: problemMessage, label: fieldLabel })
