import { type AIDeployment } from '@owletly/sdk/modules/ops'
import { Badge, Card, CardBody, CardHeader, KeyValue } from '@owletly/ui'

type Tone = 'ok' | 'info' | 'degraded' | 'neutral'

/**
 * The AI deployment in one line (beta D4): which profile the server runs and whether a committed model review lets
 * llm_enabled be switched on for a consenting workspace (kb/runbooks/ai-models.md §4.6).
 */
export function aiDeploymentState(ai: AIDeployment | undefined): { label: string; tone: Tone; detail: string } {
  if (!ai || !ai.brain_configured) {
    return { label: 'No AI service', tone: 'neutral', detail: 'owletly-core answers with its own heuristics; no model sees a customer.' }
  }
  if (ai.error) return { label: 'Unknown', tone: 'degraded', detail: `owletly-brain did not report its deployment: ${ai.error}` }
  if (!ai.ai_profile) {
    return { label: 'Templates only', tone: 'info', detail: 'No local model (the 8 GB default): rules and templates answer every shopper.' }
  }
  if (ai.model_review_accepted) {
    return { label: 'Model reviewed', tone: 'ok', detail: 'A committed review accepted this model on this profile: llm_enabled may be switched on for a workspace whose owner consented.' }
  }
  const r = ai.model_review
  const why = !r
    ? 'no review is committed for this profile'
    : r.status === 'accepted'
      ? `the review ${r.run} does not pass the checker`
      : `the review ${r.run} is ${r.status}`
  return { label: 'Awaiting review', tone: 'degraded', detail: `Keep llm_enabled off for every workspace: ${why} (services/brain/scorecards).` }
}

/** System page: what owletly-brain runs and the model review behind it. */
export function AIDeploymentCard({ ai }: { ai: AIDeployment | undefined }) {
  const st = aiDeploymentState(ai)
  const r = ai?.model_review
  return (
    <Card>
      <CardHeader title="AI model" description="The server's AI profile and the committed review that lets the model phrase replies." />
      <CardBody>
        <div className="mb-3 flex flex-wrap items-center gap-2">
          <Badge tone={st.tone}>{st.label}</Badge>
          <p className="text-xs text-fg-subtle">{st.detail}</p>
        </div>
        <KeyValue
          items={[
            { label: 'AI profile', value: ai?.ai_profile || 'none', mono: true },
            { label: 'Self-hosted model in the chain', value: ai?.selfhosted ? 'Yes' : 'No' },
            { label: 'Model review', value: r ? `${r.run} (${r.status}${r.valid ? '' : ', fails the checker'})` : 'None committed', mono: Boolean(r) },
            { label: 'Model file', value: r?.model_file ?? null, mono: true },
            { label: 'Reviewed replies', value: r ? `${r.accepted_replies} accepted, ${r.rejected_replies} rejected` : null },
          ]}
        />
      </CardBody>
    </Card>
  )
}
