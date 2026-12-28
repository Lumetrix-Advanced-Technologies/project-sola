/**
 * RFC 9457 problem details as returned by owletly-core (contract §10):
 *   { type, title, status, detail?, code, instance?, errors?: [{field, code, message}], ...extra }
 * `field` is a JSON path ("courier.retries", "lines[0].qty", "lines[0].warehouse_id"; "$" = the whole document).
 */
export interface FieldError {
  field: string
  code: string
  message: string
}

export interface Problem {
  type: string
  title: string
  status: number
  detail?: string
  code: string
  instance?: string
  errors?: FieldError[]
  [extra: string]: unknown
}

/** Every non-2xx response (and every network failure, as status 0) surfaces as a ProblemError. */
export class ProblemError extends Error {
  override readonly name = 'ProblemError'
  readonly problem: Problem

  constructor(problem: Problem, options?: { cause?: unknown }) {
    super(problem.detail || problem.title || `HTTP ${problem.status}`, options)
    this.problem = problem
  }

  get status(): number {
    return this.problem.status
  }
  get code(): string {
    return this.problem.code
  }
  get detail(): string | undefined {
    return this.problem.detail
  }
  get title(): string {
    return this.problem.title
  }
  get errors(): FieldError[] {
    return this.problem.errors ?? []
  }

  /** Field errors keyed by dotted path ("$" for document-level). First message per field wins. */
  fieldErrors(): Record<string, string> {
    const out: Record<string, string> = {}
    for (const e of this.errors) if (!(e.field in out)) out[e.field] = e.message
    return out
  }

  is(code: string): boolean {
    return this.problem.code === code
  }

  /** Network failures, timeouts and aborts (no HTTP response). */
  get isNetwork(): boolean {
    return this.problem.status === 0
  }

  static is(e: unknown): e is ProblemError {
    return e instanceof ProblemError
  }

  /**
   * A failure without an HTTP response (status 0). `api_unreachable_cross_origin` (since 2026-12-28): a cross-origin
   * API did not answer while the browser was online, usually CORS or the page's CSP (client.ts `unreachable`); `extra`
   * carries its `api_origin` and `hint`.
   */
  static network(code: 'network_error' | 'timeout' | 'aborted' | 'api_unreachable_cross_origin', detail: string, cause?: unknown, extra?: Record<string, string>): ProblemError {
    const title = code === 'timeout' ? 'Request timed out' : code === 'aborted' ? 'Request cancelled' : code === 'api_unreachable_cross_origin' ? 'Server not reachable' : 'Network error'
    return new ProblemError({ ...extra, type: `urn:owletly:problem:${code}`, title, status: 0, code, detail }, { cause })
  }
}

function isRecord(v: unknown): v is Record<string, unknown> {
  return v !== null && typeof v === 'object' && !Array.isArray(v)
}

/** Build a Problem from any error response body (problem+json, plain JSON or text). */
export function toProblem(status: number, statusText: string, body: unknown): Problem {
  if (isRecord(body) && (typeof body.title === 'string' || typeof body.code === 'string')) {
    const errors = Array.isArray(body.errors)
      ? body.errors.filter(isRecord).map((e) => ({ field: String(e.field ?? '$'), code: String(e.code ?? 'invalid'), message: String(e.message ?? '') }))
      : undefined
    return {
      ...body,
      type: typeof body.type === 'string' ? body.type : 'about:blank',
      title: typeof body.title === 'string' ? body.title : statusText || `HTTP ${status}`,
      status: typeof body.status === 'number' ? body.status : status,
      code: typeof body.code === 'string' ? body.code : `http_${status}`,
      detail: typeof body.detail === 'string' ? body.detail : undefined,
      errors,
    }
  }
  const text = typeof body === 'string' ? body.trim().slice(0, 300) : ''
  return { type: 'about:blank', title: statusText || `HTTP ${status}`, status, code: `http_${status}`, detail: text || undefined }
}

/** A sentence for toasts: "Validation failed — phone: not a BD mobile number". */
export function describeError(e: unknown): string {
  if (e instanceof ProblemError) {
    const first = e.errors[0]
    const base = e.detail || e.title
    return first && first.field !== '$' ? `${base} — ${first.field}: ${first.message}` : base
  }
  if (e instanceof Error) return e.message
  return String(e)
}
