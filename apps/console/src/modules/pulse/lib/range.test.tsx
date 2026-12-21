import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { screen } from '@testing-library/react'
import { fakeApi, me, renderAt } from '../../payments/test/harness'
import { useRange } from './range'

function Probe() {
  const r = useRange()
  return (
    <p>
      {r.timeZone} {r.today} {r.range.from}..{r.range.to} {r.preset}
    </p>
  )
}

function renderProbe(pack: 'BD' | 'INTL', path = '/pulse') {
  const body = me({ roles: ['owner'], permissions: ['pulse.read'], pack })
  const { client } = fakeApi([({ path: p }) => (p === '/v1/identity/me' ? { body } : undefined)])
  return renderAt(<Probe />, { path, client, roles: ['owner'] })
}

// BUG-1043: the pulse and try ranges ended on the Dhaka day (a fixed UTC+6) whatever the workspace, so from 00:00 to
// 05:00 in Sydney "the last 30 days" stopped at yesterday. They end on the workspace's today.
describe('useRange follows the workspace calendar', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-12-12T13:30:00Z')) // 00:30 on Sunday 13 Dec in Sydney, 19:30 on Saturday in Dhaka
  })
  afterEach(() => vi.useRealTimers())

  it('an Australian workspace counts Sydney days', async () => {
    renderProbe('INTL')
    expect(await screen.findByText('Australia/Sydney 2026-12-13 2026-11-14..2026-12-13 30d')).toBeInTheDocument()
  })

  it('a link to the Sydney week is the 7-day preset there', async () => {
    renderProbe('INTL', '/pulse?from=2026-12-07&to=2026-12-13')
    expect(await screen.findByText('Australia/Sydney 2026-12-13 2026-12-07..2026-12-13 7d')).toBeInTheDocument()
  })

  it('a Bangladeshi workspace keeps Dhaka days', async () => {
    renderProbe('BD')
    expect(await screen.findByText('Asia/Dhaka 2026-12-12 2026-11-13..2026-12-12 30d')).toBeInTheDocument()
  })
})
