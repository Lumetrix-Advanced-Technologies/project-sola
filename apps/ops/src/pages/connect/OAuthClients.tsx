import { useState } from 'react'
import { Link } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { Ban, Bot, RefreshCw, ShieldCheck } from 'lucide-react'
import { ProblemError } from '@owletly/sdk'
import { useOwletlyClient } from '@owletly/sdk/react'
import { Badge, Button, DataTable, DateTime, IconButton, Tooltip, useToast, type Column } from '@owletly/ui'
import { ProblemNotice, SectionTitle } from '../../components/QueryState'
import { NO_PERMISSION, useCan } from '../../lib/access'
import { deskKeys, runAction, useReadAction } from '../../lib/actions'
import { oauthClients, redirectHosts, type OAuthClientView } from '../../lib/oauthClients'
import { ReasonDialog, problemSentence } from './shared'

/**
 * AI-assistant sign-in (P2q, NEW-27: owletly is an OAuth 2.1 authorization server for /mcp). Every application that
 * registered (dynamically, or by its client metadata document), where it may send people back, and how many workspaces
 * have it connected. Blocking one (identity.oauth_block_client, dangerous) stops new connections and its tokens at once;
 * grants are kept, so unblocking restores them. The flag identity.oauth switches the whole sign-in off.
 */
export function OAuthClients() {
  const can = useCan()
  const canRun = can('ops.action.run')
  const q = useReadAction<unknown>(deskKeys.oauthClients(), 'identity', 'identity.oauth_clients', {}, { enabled: canRun })
  const rows = oauthClients(q.data)
  const [target, setTarget] = useState<{ client: OAuthClientView; block: boolean } | null>(null)
  const client = useOwletlyClient()
  const qc = useQueryClient()
  const { toast } = useToast()

  const cols: Column<OAuthClientView>[] = [
    {
      id: 'name',
      header: 'Application',
      cell: (c) => (
        <span className="flex min-w-0 flex-col">
          <span className="font-medium text-fg">{c.client_name || 'Unnamed application'}</span>
          <span className="truncate font-mono text-2xs text-fg-subtle" title={c.client_id}>
            {c.client_id}
          </span>
        </span>
      ),
    },
    { id: 'kind', header: 'Registered', hideOnMobile: true, cell: (c) => <span className="text-xs">{c.kind === 'metadata_document' ? 'By its metadata document' : 'Dynamically'}</span> },
    { id: 'redirect', header: 'Sends people back to', hideOnMobile: true, cell: (c) => <span className="text-xs text-fg-muted">{redirectHosts(c.redirect_uris).join(', ') || '—'}</span> },
    { id: 'grants', header: 'Workspaces', align: 'right', cell: (c) => <span className="tabular-nums">{c.active_grants}</span> },
    {
      id: 'used',
      header: 'Last used',
      hideOnMobile: true,
      cell: (c) => (c.last_used_at ? <DateTime value={c.last_used_at} format="relative" /> : <span className="text-fg-faint">never</span>),
    },
    {
      id: 'state',
      header: 'State',
      cell: (c) =>
        c.blocked_at ? (
          <span className="flex flex-col gap-0.5">
            <Badge tone="down">Blocked</Badge>
            {c.blocked_reason ? <span className="text-2xs text-fg-subtle">{c.blocked_reason}</span> : null}
          </span>
        ) : (
          <Badge tone="ok">Allowed</Badge>
        ),
    },
    {
      id: 'act',
      header: <span className="sr-only">Block or unblock</span>,
      align: 'right',
      cell: (c) => (
        <Tooltip content={canRun ? (c.blocked_at ? 'Allow it again: its kept connections work again.' : 'Stop new connections and every token it holds, at once.') : NO_PERMISSION}>
          <span className="inline-flex">
            {c.blocked_at ? (
              <Button size="sm" variant="secondary" icon={<ShieldCheck />} disabled={!canRun} onClick={() => setTarget({ client: c, block: false })}>
                Unblock…
              </Button>
            ) : (
              <Button size="sm" variant="danger" icon={<Ban />} disabled={!canRun} onClick={() => setTarget({ client: c, block: true })}>
                Block…
              </Button>
            )}
          </span>
        </Tooltip>
      ),
    },
  ]

  return (
    <section aria-labelledby="cx-op-oauth" id="cx-oauth" className="flex scroll-mt-20 flex-col gap-3">
      <SectionTitle
        id="cx-op-oauth"
        description="Owners connect AI assistants to /mcp by signing in to Owletly and approving the scopes (OAuth 2.1 with PKCE). These are the applications that registered. Block one that misbehaves: its tokens stop working at once. The flag identity.oauth turns the sign-in off for everyone."
        aside={
          <div className="flex items-center gap-2">
            <Link to="/modules/identity?tab=flags" className="text-xs underline">
              identity.oauth flag
            </Link>
            <Tooltip content="Read the applications again (an audited action)">
              <IconButton aria-label="Refresh the AI-assistant applications" loading={q.isFetching} disabled={!canRun} onClick={() => void q.refetch()}>
                <RefreshCw />
              </IconButton>
            </Tooltip>
          </div>
        }
      >
        <span className="inline-flex items-center gap-2">
          <Bot className="size-4 text-fg-subtle" aria-hidden="true" />
          AI-assistant sign-in
        </span>
      </SectionTitle>
      {!canRun ? (
        <p className="text-sm text-fg-subtle">{NO_PERMISSION}</p>
      ) : q.isError ? (
        <ProblemNotice error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
      ) : (
        <DataTable columns={cols} rows={rows} loading={q.isPending} getRowId={(c) => c.client_id} density="compact" caption="Applications registered for AI-assistant sign-in" empty="No AI assistant has registered yet." />
      )}
      <ReasonDialog
        open={target !== null}
        onClose={() => setTarget(null)}
        tone={target?.block ? 'danger' : 'default'}
        title={target ? (target.block ? `Block ${target.client.client_name || 'this application'}?` : `Unblock ${target.client.client_name || 'this application'}?`) : ''}
        description={
          target?.block
            ? `No workspace can connect it any more and the tokens it holds stop working at once (${target.client.active_grants} ${target.client.active_grants === 1 ? 'workspace has' : 'workspaces have'} it connected). The connections are kept, so unblocking restores them.`
            : 'Its kept connections work again and owners may connect it.'
        }
        requireText={target?.block ? (target.client.client_name || target.client.client_id).slice(0, 60) : undefined}
        reasonRequired={target?.block}
        reasonPlaceholder="Exfiltrating orders, incident INC-…"
        confirmLabel={target?.block ? 'Block' : 'Unblock'}
        onConfirm={async (reason) => {
          if (!target) return
          try {
            await runAction(client, 'identity', 'identity.oauth_block_client', { client_id: target.client.client_id, blocked: target.block, reason }, { confirm: true, reason })
          } catch (e) {
            throw e instanceof ProblemError ? new Error(problemSentence(e), { cause: e }) : e
          }
          void qc.invalidateQueries({ queryKey: deskKeys.oauthClients() })
          toast({ tone: target.block ? 'degraded' : 'ok', title: target.block ? 'Application blocked' : 'Application unblocked', description: 'Audited with your reason.' })
          setTarget(null)
        }}
      />
    </section>
  )
}
