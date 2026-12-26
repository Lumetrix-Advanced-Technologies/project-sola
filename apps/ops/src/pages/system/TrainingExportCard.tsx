import { useEffect, useMemo, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { Download } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { ops, opsKeys, type TrainingExport } from '@owletly/sdk/modules/ops'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { Badge, Button, Card, CardBody, CardHeader, DateTime, Field, Input, KeyValue, useToast } from '@owletly/ui'
import { NO_PERMISSION, useCan } from '../../lib/access'

/**
 * The de-identified training-data export (beta D5; kb/runbooks/ai-models.md §8.6): the consented first-party records
 * of the workspaces opted in when it runs, under the export's own pseudonyms. The data is handed over once, here, as a
 * file to save; Owletly keeps only the manifest (the ledger below). At most three attempts a day, refused ones included.
 */
export function TrainingExportCard() {
  const can = useCan()
  const qc = useQueryClient()
  const { toast } = useToast()
  const ledger = useOwletlyQuery(opsKeys.trainingExports(), (c, { signal }) => ops.trainingExports(c, { signal }), { enabled: can('ops.audit.read') })
  const [reason, setReason] = useState('')
  const [result, setResult] = useState<TrainingExport | null>(null)
  const run = useOwletlyMutation((c, input: { reason: string }) => ops.exportTraining(c, input), {
    onSuccess: (x) => {
      setResult(x)
      setReason('')
      void qc.invalidateQueries({ queryKey: opsKeys.trainingExports() })
      toast({ title: 'Export ready', description: `${x.manifest.records} records from ${x.manifest.workspaces} workspaces. Save both files now: the data is not kept.`, tone: 'ok' })
    },
    onError: (e) => toast({ title: 'No export', description: e instanceof ProblemError ? e.detail || e.title : 'Try again later.', tone: 'down' }),
  })
  const allowed = can('ops.training_export.run')
  const attempts = ledger.data?.data ?? []
  const last = attempts.find((x) => x.outcome === 'exported')
  // every attempt takes one of the three daily slots, refused and failed ones too (24 hours before the ledger was read)
  const dayAgo = ledger.dataUpdatedAt - 86_400_000
  const refused = attempts.filter((x) => x.outcome !== 'exported' && x.outcome !== 'running' && Date.parse(x.created_at) > dayAgo).length
  return (
    <Card>
      <CardHeader
        title="Training data export"
        description="Consented first-party records of opted-in workspaces only (sandbox chats, orders on Owletly's own pages, listing drafts), de-identified. Platform data never. Three attempts a day; audited."
      />
      <CardBody>
        <form
          className="flex flex-wrap items-end gap-3"
          onSubmit={(e) => {
            e.preventDefault()
            if (reason.trim()) run.mutate({ reason: reason.trim() })
          }}
        >
          <Field label="Why (audited)" className="min-w-64 flex-1">
            <Input value={reason} onChange={(e) => setReason(e.target.value)} maxLength={500} placeholder="e.g. LoRA data set v1 (D-1693)" disabled={!allowed} />
          </Field>
          <Button type="submit" size="sm" disabled={!allowed || !reason.trim() || run.isPending} title={allowed ? undefined : NO_PERMISSION}>
            {run.isPending ? 'Exporting…' : 'Export the last 30 days'}
          </Button>
        </form>
        {result ? <ExportFiles x={result} /> : null}
        {refused > 0 ? (
          <p className="mt-4 text-xs text-fg-subtle">
            {refused === 1 ? '1 attempt' : `${refused} attempts`} in the last 24 hours ended without an export (too many records, or an error). They count toward the three a day.
          </p>
        ) : null}
        {last ? (
          <p className="mt-4 text-xs text-fg-subtle">
            Last export <DateTime value={last.created_at} format="relative" />: {last.records} records, {last.workspaces} workspaces, by {last.created_by}.
            {last.rejected > 0 ? ' It left out records a module should never have offered: report it.' : null}
          </p>
        ) : null}
      </CardBody>
    </Card>
  )
}

function ExportFiles({ x }: { x: TrainingExport }) {
  const m = x.manifest
  // one object URL per file for as long as the card shows them (revoked after)
  const links = useMemo(
    () => ({ data: URL.createObjectURL(new Blob([x.data_jsonl], { type: 'application/x-ndjson' })), manifest: URL.createObjectURL(new Blob([JSON.stringify(m, null, 2)], { type: 'application/json' })) }),
    [x, m],
  )
  useEffect(() => () => {
    URL.revokeObjectURL(links.data)
    URL.revokeObjectURL(links.manifest)
  }, [links])
  const day = m.created_at.slice(0, 10)
  return (
    <div className="mt-4 rounded-lg border border-line p-3">
      <div className="mb-2 flex flex-wrap items-center gap-2">
        <Badge tone={m.rejected > 0 ? 'degraded' : 'ok'}>{m.rejected > 0 ? `${m.rejected} left out` : 'Clean'}</Badge>
        <a className="inline-flex items-center gap-1 text-sm text-accent underline" href={links.data} download={`owletly-training-${day}.jsonl`}>
          <Download aria-hidden="true" className="size-4" />
          Data (JSON Lines)
        </a>
        <a className="inline-flex items-center gap-1 text-sm text-accent underline" href={links.manifest} download={`owletly-training-${day}.manifest.json`}>
          <Download aria-hidden="true" className="size-4" />
          Manifest
        </a>
      </div>
      <KeyValue
        items={[
          { label: 'Records', value: Object.entries(m.counts).map(([k, n]) => `${k} ${n}`).join(' · ') || '0' },
          { label: 'Workspaces', value: `${m.workspaces} (${m.workspaces_not_opted_in} not opted in)` },
          { label: 'SHA-256', value: m.sha256, mono: true },
          { label: 'Pepper', value: m.pepper_fingerprint, mono: true },
        ]}
      />
    </div>
  )
}
