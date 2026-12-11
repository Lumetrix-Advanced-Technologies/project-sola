import { useState } from 'react'
import { Link } from 'react-router'
import { Bot, Check, X } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { developer, developerKeys, type McpConfirmation } from '@owletly/sdk/modules/developer'
import { Badge, Button, Card, CardBody, CardHeader, DateTime, Dialog, Field, Input, Money, useToast } from '@owletly/ui'
import { NO_PERMISSION, useDeveloperAccess } from '../lib/access'
import { problemMessage, ProblemNotice } from '../lib/problem'

const CONFIRMATION_TEXT: Record<string, string> = {
  confirmation_decided: 'Someone already answered this order. The list is up to date now.',
  confirmation_failed: 'The order changed since the assistant created it, so it was not confirmed. Open the order to check it.',
}

/**
 * Orders an AI assistant created above the workspace's confirmation amount (NEW-18, D-1080): drafts until a signed-in
 * person approves (confirmed in their name) or rejects (cancelled). Unanswered ones are cancelled after a while.
 */
export function McpConfirmations() {
  const access = useDeveloperAccess()
  const qc = useQueryClient()
  const { toast } = useToast()
  const [rejecting, setRejecting] = useState<McpConfirmation | null>(null)
  const [reason, setReason] = useState('')
  const list = useOwletlyQuery(developerKeys.confirmations('pending'), (c, { signal }) => developer.listMcpConfirmations(c, 'pending', { signal }), {
    enabled: access.canReadConfirmations,
    staleTime: 15_000,
    refetchInterval: 30_000,
  })
  const done = () => void qc.invalidateQueries({ queryKey: ['developer', 'mcp-confirmations'] })
  const approve = useOwletlyMutation((c, m: McpConfirmation) => developer.approveMcpConfirmation(c, m.id), {
    onSuccess: (r) => {
      done()
      toast({ tone: 'ok', title: `Order ${r.order_number} confirmed`, description: 'It is confirmed in your name and continues like any other order.' })
    },
    onError: (e) => {
      done()
      toast({ tone: 'down', title: 'Not confirmed', description: CONFIRMATION_TEXT[e.code] ?? problemMessage(e) })
    },
  })
  const reject = useOwletlyMutation((c, v: { m: McpConfirmation; reason: string }) => developer.rejectMcpConfirmation(c, v.m.id, v.reason || undefined), {
    onSuccess: (r) => {
      done()
      setRejecting(null)
      setReason('')
      toast({ tone: 'neutral', title: `Order ${r.order_number} cancelled`, description: 'The assistant is told it was rejected.' })
    },
  })

  if (!access.canReadConfirmations) return null
  const rows = list.data?.data ?? []
  if (!list.isError && !rows.length) return null
  return (
    <Card>
      <CardHeader
        title={
          <span className="flex items-center gap-2">
            <Bot className="size-4 text-product" aria-hidden="true" />
            Assistant orders waiting for you
            {rows.length ? <Badge tone="degraded">{rows.length}</Badge> : null}
          </span>
        }
        description="An AI assistant created these orders above your confirmation amount. They stay drafts until a person confirms them; unanswered ones are cancelled."
      />
      <CardBody>
        {list.isError ? <ProblemNotice error={list.error} onRetry={() => void list.refetch()} /> : null}
        <ul className="divide-y divide-line">
          {rows.map((m) => (
            <li key={m.id} className="flex flex-wrap items-center justify-between gap-3 py-3">
              <div className="min-w-0 text-sm">
                <p className="font-medium text-fg">
                  <Link to={`/sales/orders/${m.order_id}`} className="underline decoration-line-strong underline-offset-4 hover:decoration-fg">
                    Order {m.order_number}
                  </Link>{' '}
                  · <Money minor={m.total_minor} currency={m.currency} fraction="auto" />
                </p>
                <p className="text-fg-muted">
                  By “{m.key_name}” · above <Money minor={m.threshold_minor} currency={m.currency} fraction="auto" /> · cancelled{' '}
                  <DateTime value={m.expires_at} format="relative" /> if nobody answers
                </p>
              </div>
              <div className="flex gap-2">
                <Button
                  size="sm"
                  variant="ghost"
                  icon={<X />}
                  disabled={!access.canDecideConfirmations}
                  title={access.canDecideConfirmations ? undefined : NO_PERMISSION}
                  onClick={() => setRejecting(m)}
                >
                  Reject
                </Button>
                <Button
                  size="sm"
                  variant="primary"
                  icon={<Check />}
                  loading={approve.isPending && approve.variables?.id === m.id}
                  disabled={!access.canDecideConfirmations}
                  title={access.canDecideConfirmations ? undefined : NO_PERMISSION}
                  onClick={() => approve.mutate(m)}
                >
                  Confirm order
                </Button>
              </div>
            </li>
          ))}
        </ul>
      </CardBody>
      <Dialog
        open={Boolean(rejecting)}
        onClose={() => !reject.isPending && setRejecting(null)}
        title={`Reject order ${rejecting?.order_number ?? ''}?`}
        description="The draft order is cancelled and nothing is reserved for it. The assistant sees your reason."
        footer={
          <>
            <Button variant="ghost" onClick={() => setRejecting(null)} disabled={reject.isPending}>
              Keep it waiting
            </Button>
            <Button variant="danger" loading={reject.isPending} onClick={() => rejecting && reject.mutate({ m: rejecting, reason: reason.trim() })}>
              Reject and cancel
            </Button>
          </>
        }
      >
        {reject.error ? <ProblemNotice error={reject.error} /> : null}
        <Field label="Reason (optional)">
          <Input value={reason} onChange={(e) => setReason(e.target.value)} maxLength={300} placeholder="For example: the customer did not ask for this" />
        </Field>
      </Dialog>
    </Card>
  )
}
