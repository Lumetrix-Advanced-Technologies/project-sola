import { describe, expect, it } from 'vitest'
import { ProblemError } from '@owletly/sdk'
import { problemMessage } from './problem'

describe('problemMessage', () => {
  const p = (status: number, code: string) => new ProblemError({ type: 'x', title: 'T', status, code, detail: 'raw detail' })
  it('says the refund refusals an owner can act on in words (BUG-0505)', () => {
    expect(problemMessage(p(422, 'refund_window_closed'))).toMatch(/within 60 days.*outside Owletly/)
    expect(problemMessage(p(422, 'insufficient_provider_balance'))).toMatch(/collection balance is too low.*Add funds/)
    expect(problemMessage(p(422, 'something_else'))).toBe('raw detail')
  })
})
