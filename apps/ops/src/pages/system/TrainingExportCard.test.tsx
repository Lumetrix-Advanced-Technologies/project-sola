import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanup, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { fakeCore, opsMe, renderOps } from '../../test/alphaHarness'
import { TrainingExportCard } from './TrainingExportCard'

// Beta D5: an operator runs the de-identified training export with a reason and saves the data and its manifest
// once; a read-only operator cannot (kb/runbooks/ai-models.md §8.6).

afterEach(cleanup)

const MANIFEST = {
  id: 'e1', outcome: 'exported', format: 'owletly-training-export', format_version: 1, created_at: '2026-12-25T10:00:00Z', created_by: 'platform_admin:u1 (Ops lead)',
  reason: 'LoRA v1', since: '2026-11-25T10:00:00Z', until: '2026-12-25T10:00:00Z', rule: 'owletly + granted', pepper_fingerprint: '302861dd75a7',
  versions: { format: 1, deid: 1 }, sources: ['closer', 'sales'], workspaces: 1, workspaces_not_opted_in: 4, counts: { message: 2, order: 1 },
  records: 3, rejected: 0, bytes: 600, sha256: 'a'.repeat(64),
}

describe('ops → System: the training data export (beta D5)', () => {
  it('exports with a reason and offers the data and the manifest to save', async () => {
    URL.createObjectURL = vi.fn(() => 'blob:x')
    URL.revokeObjectURL = vi.fn()
    let exported = false
    const core = fakeCore([
      opsMe(['ops.system.read', 'ops.audit.read', 'ops.training_export.run']),
      ({ method, path, body }) => {
        if (path !== '/ops/v1/training/exports') return undefined
        if (method === 'POST') {
          expect(body).toEqual({ reason: 'LoRA v1' })
          exported = true
          return { status: 201, body: { manifest: MANIFEST, data_jsonl: '{"kind":"message"}\n' } }
        }
        return { body: { data: exported ? [MANIFEST] : [] } }
      },
    ])
    renderOps(<TrainingExportCard />, { core, path: '/system' })
    const button = await screen.findByRole('button', { name: 'Export the last 30 days' })
    await waitFor(() => expect(screen.getByLabelText(/Why/)).toBeEnabled())
    expect(button).toBeDisabled()
    await userEvent.type(screen.getByLabelText(/Why/), 'LoRA v1')
    await userEvent.click(button)
    expect(await screen.findByRole('link', { name: /Data \(JSON Lines\)/ })).toHaveAttribute('download', 'owletly-training-2026-12-25.jsonl')
    expect(screen.getByRole('link', { name: /Manifest/ })).toHaveAttribute('download', 'owletly-training-2026-12-25.manifest.json')
    expect(screen.getByText('message 2 · order 1')).toBeInTheDocument()
    expect(screen.getByText('Clean')).toBeInTheDocument()
    expect(await screen.findByText(/Last export/)).toBeInTheDocument()
  })

  it('shows the last export, not a refused attempt, and says refused attempts count toward the limit', async () => {
    const refused = { ...MANIFEST, id: 'e2', outcome: 'too_large', created_at: new Date().toISOString(), records: 50000, workspaces: 0, sha256: '', created_by: 'platform_admin:u2 (Ops two)' }
    const core = fakeCore([
      opsMe(['ops.system.read', 'ops.audit.read', 'ops.training_export.run']),
      ({ path }) => (path === '/ops/v1/training/exports' ? { body: { data: [refused, MANIFEST] } } : undefined),
    ])
    renderOps(<TrainingExportCard />, { core, path: '/system' })
    expect(await screen.findByText(/1 attempt in the last 24 hours ended without an export/)).toBeInTheDocument()
    expect(screen.getByText(/Last export/)).toHaveTextContent('3 records, 1 workspaces, by platform_admin:u1 (Ops lead)')
  })

  it('a read-only operator cannot export', async () => {
    const core = fakeCore([opsMe(['ops.system.read', 'ops.audit.read']), ({ path }) => (path === '/ops/v1/training/exports' ? { body: { data: [] } } : undefined)])
    renderOps(<TrainingExportCard />, { core, path: '/system' })
    expect(await screen.findByLabelText(/Why/)).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Export the last 30 days' })).toBeDisabled()
  })
})
