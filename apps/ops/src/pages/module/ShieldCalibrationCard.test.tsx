import { afterEach, describe, expect, it } from 'vitest'
import { cleanup, screen } from '@testing-library/react'
import { fakeCore, opsMe, problem, renderOps } from '../../test/alphaHarness'
import { ShieldCalibrationCard, metric, share, spreadText, suppressedText } from './ShieldCalibrationCard'

// Beta D6 (fraud-scoring §9): the shield module page shows the network's calibration, per band and model, and the
// workspaces counted by verdict, read from GET /ops/v1/shield/calibration; it names no workspace (one workspace's
// figures are the audited per-workspace read), and below three workspaces with labelled orders shield withholds it.

afterEach(cleanup)

const report = {
  day: '', window_start: '2026-09-26T00:00:00Z', window_end: '2026-12-25T00:00:00Z', computed_at: '2026-12-25T01:00:00Z', workspaces: 3,
  labelled: 900, refused: 160, base_rate: 0.1778, mean_p: 0.19, brier: 0.131, reference: 0.1462, brier_skill: 0.104, log_loss: 0.41, ece: 0.021,
  auc: 0.71, min_labels: 400, ready: true, bins: [],
  bands: [{ key: 'auto_approve', labelled: 700, refused: 80, mean_p: 0.14, observed: 0.114, brier: 0.1 }],
  models: [{ key: 'srs-2', labelled: 600, refused: 100, mean_p: 0.18, observed: 0.167, brier: 0.13 }, { key: 'srs-2.1', labelled: 300, refused: 60, mean_p: 0.21, observed: 0.2, brier: 0.133 }],
}

describe('ops → shield: the calibration card (beta D6)', () => {
  it('shows the network figures, the bands, the models and the workspaces by verdict, naming none', async () => {
    const core = fakeCore([
      opsMe(['ops.module.read']),
      ({ path }) =>
        path === '/ops/v1/shield/calibration'
          ? { body: { combined: report, spread: { workspaces: 3, none: 0, gathering: 2, skilled: 1, unskilled: 0 }, suppressed: false, contributing: 3, min_workspaces: 3 } }
          : undefined,
    ])
    renderOps(<ShieldCalibrationCard />, { core, path: '/modules/shield' })
    expect(await screen.findByText('Beats the base rate')).toBeInTheDocument()
    expect(screen.getByText('900 from 3 workspaces (ready from 400 each)')).toBeInTheDocument()
    expect(screen.getByText('0.131 (constant predictor 0.146)')).toBeInTheDocument()
    expect(screen.getByText('srs-2.1')).toBeInTheDocument()
    expect(screen.getByText('auto_approve')).toBeInTheDocument()
    expect(screen.getByText('3 with a snapshot: 1 beat the base rate · 0 do not · 2 gathering outcomes')).toBeInTheDocument()
    expect(screen.queryByRole('link')).toBeNull()
  })

  it('says so before any snapshot, and shows the problem when shield is missing', async () => {
    const empty = fakeCore([opsMe(['ops.module.read']), ({ path }) => (path === '/ops/v1/shield/calibration' ? { body: { combined: null, spread: { workspaces: 0, none: 0, gathering: 0, skilled: 0, unskilled: 0 } } } : undefined)])
    renderOps(<ShieldCalibrationCard />, { core: empty, path: '/modules/shield' })
    expect(await screen.findByText(/No snapshot yet/)).toBeInTheDocument()
    expect(screen.getByText('No labelled orders yet')).toBeInTheDocument()
    cleanup()
    const gone = fakeCore([opsMe(['ops.module.read']), ({ path }) => (path === '/ops/v1/shield/calibration' ? problem(503, 'shield_unavailable') : undefined)])
    renderOps(<ShieldCalibrationCard />, { core: gone, path: '/modules/shield' })
    expect(await screen.findByRole('alert', {}, { timeout: 4000 })).toBeInTheDocument()
  })

  it('withholds the figures below three workspaces with labelled orders and says how far it is', async () => {
    const few = fakeCore([
      opsMe(['ops.module.read']),
      ({ path }) =>
        path === '/ops/v1/shield/calibration'
          ? { body: { combined: null, spread: { workspaces: 2, none: 0, gathering: 0, skilled: 0, unskilled: 0 }, suppressed: true, contributing: 2, min_workspaces: 3 } }
          : undefined,
    ])
    renderOps(<ShieldCalibrationCard />, { core: few, path: '/modules/shield' })
    expect(await screen.findByText('Too few workspaces')).toBeInTheDocument()
    expect(screen.getByText(/2 of 3 so far \(2 with a snapshot\)/)).toBeInTheDocument()
    expect(screen.queryByText(/Brier/)).toBeNull()
    expect(screen.queryByText('No labelled orders yet')).toBeNull()
    expect(suppressedText({ contributing: 1, min_workspaces: 3, spread: { workspaces: 1, none: 0, gathering: 0, skilled: 0, unskilled: 0 } })).toContain('1 of 3 so far (1 with a snapshot)')
  })

  it('counts the workspaces in words', () => {
    expect(spreadText(undefined)).toBe('No workspace has a snapshot.')
    expect(spreadText({ workspaces: 4, none: 1, gathering: 0, skilled: 2, unskilled: 1 })).toBe(
      '4 with a snapshot: 2 beat the base rate · 1 does not · 0 gathering outcomes · 1 without a labelled order',
    )
  })

  it('formats undefined metrics as a dash', () => {
    expect(metric(null)).toBe('—')
    expect(metric(0.12345)).toBe('0.123')
    expect(share(0.1778)).toBe('17.8 %')
    expect(share(undefined)).toBe('—')
  })
})
