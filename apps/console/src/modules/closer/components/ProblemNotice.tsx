import { ProblemError } from '@owletly/sdk'
import { problemNotice } from '@owletly/ui/problem'

/** Humane sentence for a problem+json error; field errors are listed separately by <ProblemNotice>. */
export function problemMessage(error: unknown): string {
  if (error instanceof ProblemError) {
    if (error.isNetwork) return 'Could not reach Owletly. Check the connection, then try again.'
    if (error.status === 403) return error.detail || 'Your role cannot do this. Ask the workspace owner for access.'
    if (error.status === 503 && error.code === 'module_killed') return 'This part of Owletly is paused by the operations team. Nothing is lost.'
    if (error.status >= 500) return error.detail || 'Owletly is not answering right now. Try again in a minute.'
    return error.detail || error.title
  }
  return error instanceof Error ? error.message : String(error)
}

/** The sentence, each field error under its path as the server named it, the HTTP status and code, and a retry. */
export const ProblemNotice = problemNotice({ message: problemMessage, label: (field) => field, detail: false })

/** Field-error lookup for forms: the first of the exact dotted paths that has one, as the server worded it. */
export function fieldError(error: unknown, ...fields: string[]): string | undefined {
  if (!(error instanceof ProblemError)) return undefined
  const map = error.fieldErrors()
  return fields.map((f) => map[f]).find(Boolean)
}
