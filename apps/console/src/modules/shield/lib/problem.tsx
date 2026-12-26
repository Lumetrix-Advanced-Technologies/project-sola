import { ProblemError } from '@owletly/sdk'
import { problemNotice } from '@owletly/ui/problem'
import { SHIELD_PROBLEM } from './labels'

export { fieldError } from '@owletly/ui/problem'

/** Plain sentence for a problem+json error. Field errors are listed separately by <ProblemNotice>. */
export function problemMessage(error: unknown): string {
  if (error instanceof ProblemError) {
    if (error.isNetwork) return 'Could not reach Owletly. Check the connection, then try again.'
    if (error.status === 403 && error.code !== 'setting_operator_only') return 'Your role cannot do this. Ask the workspace owner for access.'
    if (error.status === 503 && error.code === 'module_killed') return 'Order risk is paused by the operations team. Orders wait safely and resume afterwards.'
    if (SHIELD_PROBLEM[error.code]) return SHIELD_PROBLEM[error.code]!
    if (error.status === 404) return 'This record does not exist in this workspace.'
    if (error.status >= 500) return 'Owletly is not answering right now. Try again in a minute.'
    return error.detail || error.title
  }
  return error instanceof Error ? error.message : String(error)
}

export const ProblemNotice = problemNotice({ message: problemMessage })
