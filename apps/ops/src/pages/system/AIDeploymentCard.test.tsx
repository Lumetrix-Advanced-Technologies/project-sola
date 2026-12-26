import { afterEach, describe, expect, it } from 'vitest'
import { cleanup, screen } from '@testing-library/react'
import { type AIDeployment } from '@owletly/sdk/modules/ops'
import { fakeCore, opsMe, renderOps } from '../../test/alphaHarness'
import { AIDeploymentCard, aiDeploymentState } from './AIDeploymentCard'

// Beta D4: the System page shows the AI profile the server runs and whether a committed model review lets
// llm_enabled be switched on (kb/runbooks/ai-models.md §4.6).

const REVIEW = {
  run: '2027-02-09-gemma-4-e2b@vps-16gb',
  status: 'pending',
  valid: true,
  profile: 'vps-16gb',
  model_file: 'gemma-4-E2B-it-Q4_0.gguf',
  accepted_replies: 0,
  rejected_replies: 0,
}

afterEach(cleanup)

describe('ops → System: the AI deployment (beta D4)', () => {
  it('names each state in a word, and only an accepted valid review lets llm_enabled on', () => {
    expect(aiDeploymentState(undefined).label).toBe('No AI service')
    expect(aiDeploymentState({ brain_configured: false }).label).toBe('No AI service')
    expect(aiDeploymentState({ brain_configured: true, error: 'connection refused' })).toMatchObject({ label: 'Unknown', tone: 'degraded' })
    expect(aiDeploymentState({ brain_configured: true, ai_profile: '' })).toMatchObject({ label: 'Templates only', tone: 'info' })
    const pending: AIDeployment = { brain_configured: true, ai_profile: 'vps-16gb', selfhosted: true, model_review: REVIEW }
    expect(aiDeploymentState(pending)).toMatchObject({ label: 'Awaiting review', tone: 'degraded' })
    expect(aiDeploymentState(pending).detail).toContain('is pending')
    expect(aiDeploymentState({ ...pending, model_review: null }).detail).toContain('no review is committed')
    const invalid = { ...pending, model_review: { ...REVIEW, status: 'accepted', valid: false } }
    expect(aiDeploymentState(invalid).detail).toContain('does not pass the checker')
    expect(aiDeploymentState({ ...pending, model_review_accepted: true })).toMatchObject({ label: 'Model reviewed', tone: 'ok' })
  })

  it('shows the profile, the review and its counts', async () => {
    const core = fakeCore([opsMe(['ops.system.read'])])
    const ai: AIDeployment = {
      brain_configured: true,
      ai_profile: 'vps-16gb',
      selfhosted: true,
      model_review: { ...REVIEW, status: 'accepted', date: '2027-02-11', accepted_replies: 65 },
      model_review_accepted: true,
    }
    renderOps(<AIDeploymentCard ai={ai} />, { core, path: '/system' })
    expect(await screen.findByText('Model reviewed')).toBeInTheDocument()
    expect(screen.getByText('vps-16gb')).toBeInTheDocument()
    expect(screen.getByText('2027-02-09-gemma-4-e2b@vps-16gb (accepted)')).toBeInTheDocument()
    expect(screen.getByText('65 accepted, 0 rejected')).toBeInTheDocument()
  })
})
