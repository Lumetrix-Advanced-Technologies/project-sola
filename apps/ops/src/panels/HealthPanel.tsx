import { RefreshCw } from 'lucide-react'
import type { Health } from '@owletly/sdk/modules/ops'
import { Card, CardBody, CardHeader, DateTime, IconButton, JsonViewer, KeyValue, StatusPill, Tooltip, type KeyValueItem } from '@owletly/ui'

export interface HealthPanelProps {
  health: Health | null | undefined
  /** When the health was read (for "checked 20 s ago"). */
  checkedAt?: Date | string | number
  onRefresh?: () => void
  refreshing?: boolean
  /** True when a kill switch is engaged: the module is down on purpose. */
  killed?: boolean
}

const SUMMARY: Record<string, string> = {
  ok: 'Everything this module checks is answering normally.',
  degraded: 'Working, but something it depends on is slow or failing intermittently.',
  down: 'Not serving requests. Check the details below, then the runbook.',
}

function isScalar(v: unknown): v is string | number | boolean | null {
  return v === null || ['string', 'number', 'boolean'].includes(typeof v)
}

/** Module health from its HealthChecker (contract §4): status, plain-language meaning, and the raw details. */
export function HealthPanel({ health, checkedAt, onRefresh, refreshing = false, killed = false }: HealthPanelProps) {
  const status = killed ? 'down' : (health?.status ?? 'unknown')
  const details = health?.details ?? {}
  const scalars: KeyValueItem[] = []
  const nested: Record<string, unknown> = {}
  for (const [k, v] of Object.entries(details)) {
    if (isScalar(v)) scalars.push({ label: k.replace(/_/g, ' '), value: v === null ? null : String(v), mono: typeof v !== 'string' })
    else nested[k] = v
  }

  return (
    <Card>
      <CardHeader
        title="Health"
        description={checkedAt ? <>Checked <DateTime value={checkedAt} format="relative" /></> : undefined}
        actions={
          onRefresh ? (
            <Tooltip content="Check again">
              <IconButton aria-label="Check health again" size="sm" loading={refreshing} onClick={onRefresh}>
                <RefreshCw />
              </IconButton>
            </Tooltip>
          ) : null
        }
      />
      <CardBody className="flex flex-col gap-4">
        <div className="flex items-start gap-3">
          <StatusPill status={status} label={killed ? 'Killed' : undefined} />
          <p className="text-sm text-fg-muted">
            {killed
              ? 'Stopped by a kill switch. Health checks resume when it is released.'
              : health
                ? SUMMARY[health.status]
                : 'This module does not report health, or it has not been read yet.'}
          </p>
        </div>
        {scalars.length ? <KeyValue items={scalars} /> : null}
        {Object.keys(nested).length ? <JsonViewer value={nested} expandDepth={1} maxHeight={240} /> : null}
      </CardBody>
    </Card>
  )
}
