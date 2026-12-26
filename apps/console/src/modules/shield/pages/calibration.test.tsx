import { describe, expect, it } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import type { CalibrationReport, CalibrationView } from '@owletly/sdk/modules/shield'
import { fakeApi, me, renderAt } from '../../payments/test/harness'
import { Component as Calibration, binRange, metric } from './Calibration'

// Beta D6 (fraud-scoring §9): the merchant reads the score's calibration — the verdict, the headline figures, the
// reliability bins, the decision bands and the score versions — from GET /v1/shield/calibration.

const report = (over: Partial<CalibrationReport> = {}): CalibrationReport => ({
  day: '2026-12-25', window_start: '2026-09-26T00:00:00Z', window_end: '2026-12-25T00:00:00Z', computed_at: '2026-12-25T01:00:00Z',
  labelled: 412, refused: 70, base_rate: 0.17, mean_p: 0.18, brier: 0.13, reference: 0.1411, brier_skill: 0.079, log_loss: 0.42, ece: 0.02, auc: 0.7,
  min_labels: 400, ready: true,
  bins: [
    { lower: 0, upper: 0.1, labelled: 0, refused: 0, mean_p: null, observed: null, low: null, high: null },
    { lower: 0.1, upper: 0.2, labelled: 300, refused: 45, mean_p: 0.15, observed: 0.15, low: 0.114, high: 0.195 },
  ],
  bands: [{ key: 'voice_confirm', labelled: 80, refused: 20, mean_p: 0.3, observed: 0.25, brier: 0.19 }],
  models: [{ key: 'srs-2.1', labelled: 412, refused: 70, mean_p: 0.18, observed: 0.17, brier: 0.13 }],
  ...over,
})

function page(view: CalibrationView) {
  return fakeApi([
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ roles: ['owner'], permissions: ['*'], pack: 'BD' }) } : undefined),
    ({ method, path }) => (method === 'GET' && path === '/v1/shield/calibration' ? { body: view } : undefined),
  ])
}

describe('the calibration page', () => {
  it('shows the verdict, the figures, the reliability bins with data, the bands and the versions', async () => {
    const { client } = page({ latest: report(), history: [] })
    renderAt(<Calibration />, { path: '/shield/calibration', client, roles: ['owner'] })
    expect(await screen.findByText('Better than guessing')).toBeInTheDocument()
    expect(screen.getByText('0.079')).toBeInTheDocument()
    expect(screen.getByText('10–20 %')).toBeInTheDocument()
    expect(screen.queryByText('0–10 %')).not.toBeInTheDocument() // an empty bin is not listed
    expect(screen.getByText('Voice confirm')).toBeInTheDocument()
    expect(screen.getByText('srs-2.1')).toBeInTheDocument()
  })

  it('says when there are not enough outcomes yet, and when there is no snapshot', async () => {
    const { client } = page({ latest: report({ ready: false, labelled: 25 }), history: [] })
    renderAt(<Calibration />, { path: '/shield/calibration', client, roles: ['owner'] })
    expect(await screen.findByText('Gathering outcomes')).toBeInTheDocument()
  })

  it('without a snapshot', async () => {
    const { client } = page({ latest: null, history: [] })
    renderAt(<Calibration />, { path: '/shield/calibration', client, roles: ['owner'] })
    expect(await screen.findByText(/No snapshot yet/)).toBeInTheDocument()
  })

  // BUG-1502 review: the calibration is the whole workspace's and core refuses it to a branch-scoped member: the page
  // does not ask, and says why instead of showing a load that fails
  it('does not ask a branch-scoped member for the workspace’s calibration', async () => {
    const body = { ...me({ roles: ['branch_manager'], permissions: ['shield.read'], pack: 'BD' }), branch_ids: ['b-ctg'] }
    const { client, calls } = fakeApi([
      ({ path }) => (path === '/v1/identity/me' ? { body } : undefined),
      ({ path }) => (path === '/v1/shield/calibration' ? { status: 403, body: { status: 403, code: 'branch_forbidden', title: 'Forbidden' } } : undefined),
    ])
    renderAt(<Calibration />, { path: '/shield/calibration', client, roles: ['branch_manager'] })
    expect(await screen.findByText(/The calibration figures cover every branch of the workspace/)).toBeInTheDocument()
    await waitFor(() => expect(calls.some((c) => c.path === '/v1/identity/me')).toBe(true))
    expect(calls.some((c) => c.path.startsWith('/v1/shield/calibration'))).toBe(false)
    expect(screen.queryByText('The calibration did not load')).not.toBeInTheDocument()
  })

  it('formats', () => {
    expect(metric(null)).toBe('—')
    expect(metric(0.12345)).toBe('0.123')
    expect(binRange({ lower: 0.3, upper: 0.4 })).toBe('30–40 %')
  })
})
