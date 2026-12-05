import { useState } from 'react'
import { KeyRound, Plus, Trash2 } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { developer, developerKeys, type ScopedApiKey } from '@owletly/sdk/modules/developer'
import { Badge, Button, ConfirmDialog, DataTable, DateTime, EmptyState, useToast, type Column } from '@owletly/ui'
import { DeveloperPage } from '../components/DeveloperPage'
import { CreateKeyDialog } from '../components/CreateKeyDialog'
import { NO_PERMISSION, useDeveloperAccess } from '../lib/access'
import { problemMessage, ProblemNotice } from '../lib/problem'
import { useKeys } from '../lib/queries'
import { isMcpKey, keyHint, presetOf, roleLabel, scopeChips } from '../lib/scopes'

/** /developer: the workspace's API keys (prefix, access, role, created, last used), create and revoke. */
export function Component() {
  const access = useDeveloperAccess()
  const keys = useKeys(access.canReadKeys)
  const qc = useQueryClient()
  const { toast } = useToast()
  const [creating, setCreating] = useState(false)
  const [revoking, setRevoking] = useState<ScopedApiKey | null>(null)
  const [showRevoked, setShowRevoked] = useState(false)

  const revoke = useOwletlyMutation((c, k: ScopedApiKey) => developer.revokeKey(c, k.id), {
    onSuccess: (_, k) => {
      toast({ tone: 'neutral', title: `“${k.name}” revoked`, description: 'Tools using it are signed out at once.' })
      void qc.invalidateQueries({ queryKey: developerKeys.keys() })
    },
  })

  const columns: Column<ScopedApiKey>[] = [
    {
      id: 'name',
      header: 'Key',
      cell: (k) => (
        <div className="flex min-w-0 flex-col gap-0.5">
          <span className="truncate font-medium text-fg">{k.name}</span>
          <code className="truncate font-mono text-xs text-fg-subtle">{keyHint(k.prefix)}</code>
          {/* phones: access and last use under the name (those columns are hidden below md) */}
          <span className="flex flex-wrap gap-1 md:hidden">
            <AccessBadges k={k} />
          </span>
          <span className="text-xs text-fg-subtle md:hidden">
            {k.revoked_at ? 'Revoked' : k.last_used_at ? <>Used <DateTime value={k.last_used_at} format="relative" /></> : 'Never used'}
          </span>
        </div>
      ),
    },
    { id: 'access', header: 'Access', hideOnMobile: true, cell: (k) => <div className="flex flex-wrap gap-1"><AccessBadges k={k} /></div> },
    { id: 'role', header: 'Acts as', hideOnMobile: true, cell: (k) => <span className="text-fg-muted">{k.roles.map(roleLabel).join(', ') || '—'}</span> },
    { id: 'created', header: 'Created', hideOnMobile: true, cell: (k) => <DateTime value={k.created_at} format="date" className="whitespace-nowrap text-fg-muted" /> },
    {
      id: 'used',
      header: 'Last used',
      hideOnMobile: true,
      cell: (k) =>
        k.revoked_at ? (
          <span className="whitespace-nowrap text-fg-subtle">
            Revoked <DateTime value={k.revoked_at} format="date" />
          </span>
        ) : k.last_used_at ? (
          <DateTime value={k.last_used_at} format="relative" className="whitespace-nowrap text-fg-muted" />
        ) : (
          <span className="text-fg-subtle">Never</span>
        ),
    },
    {
      id: 'act',
      header: <span className="sr-only">Actions</span>,
      align: 'right',
      cell: (k) =>
        k.revoked_at ? null : (
          <Button
            size="sm"
            variant="ghost"
            icon={<Trash2 />}
            disabled={!access.canManageKeys}
            title={access.canManageKeys ? undefined : NO_PERMISSION}
            aria-label={`Revoke ${k.name}`}
            onClick={(e) => {
              e.stopPropagation()
              setRevoking(k)
            }}
          >
            <span className="hidden sm:inline">Revoke</span>
          </Button>
        ),
    },
  ]

  const rows = showRevoked ? [...keys.active, ...keys.revoked] : keys.active
  return (
    <DeveloperPage
      actions={
        <Button variant="primary" icon={<Plus />} disabled={!access.canManageKeys} title={access.canManageKeys ? undefined : NO_PERMISSION} onClick={() => setCreating(true)}>
          Create key
        </Button>
      }
    >
      {!access.loading && !access.canReadKeys ? (
        <EmptyState size="sm" title="Only the owner or an admin sees API keys" description="Ask them for a key, or for access to this page." />
      ) : keys.isError ? (
        <ProblemNotice error={keys.error} title="API keys could not be loaded" onRetry={() => void keys.refetch()} />
      ) : (
        <section aria-labelledby="keys-h" className="flex flex-col gap-3">
          <div className="flex flex-wrap items-end justify-between gap-2">
            <div>
              <h2 id="keys-h" className="font-display text-md font-medium text-fg">
                API keys
              </h2>
              <p className="text-sm text-fg-muted">
                A key’s secret is shown once, when it is created. Here you only see its first characters. Revoke a key the moment a tool no longer needs it.
              </p>
            </div>
            {keys.revoked.length ? (
              <Button size="sm" variant="ghost" aria-pressed={showRevoked} onClick={() => setShowRevoked((v) => !v)}>
                {showRevoked ? 'Hide revoked' : `Show revoked (${keys.revoked.length})`}
              </Button>
            ) : null}
          </div>
          <DataTable
            columns={columns}
            rows={keys.isPending ? undefined : rows}
            loading={keys.isPending}
            getRowId={(k) => k.id}
            caption="API keys"
            density="compact"
            empty={
              <EmptyState
                size="sm"
                icon={<KeyRound />}
                title="No API keys yet"
                description="Create one for each tool that should work with your shop: your website, Zapier, or an AI assistant."
                action={
                  access.canManageKeys ? (
                    <Button variant="primary" icon={<Plus />} onClick={() => setCreating(true)}>
                      Create key
                    </Button>
                  ) : null
                }
              />
            }
          />
          {revoke.error ? <ProblemNotice error={revoke.error} title="The key was not revoked" /> : null}
        </section>
      )}

      <CreateKeyDialog open={creating} onClose={() => setCreating(false)} isOwner={access.isOwner} />
      <ConfirmDialog
        open={Boolean(revoking)}
        onClose={() => setRevoking(null)}
        title={`Revoke “${revoking?.name ?? ''}”?`}
        description={`Every tool using ${revoking ? keyHint(revoking.prefix) : 'this key'} stops working at once${revoking && isMcpKey(revoking) ? ', including AI assistants connected through MCP' : ''}. This cannot be undone: create a new key if you need one again.`}
        confirmLabel="Revoke key"
        tone="danger"
        onConfirm={async () => {
          if (!revoking) return
          try {
            await revoke.mutateAsync(revoking)
          } catch (e) {
            throw new Error(problemMessage(e), { cause: e })
          }
        }}
      />
    </DeveloperPage>
  )
}

function AccessBadges({ k }: { k: ScopedApiKey }) {
  const preset = presetOf(k.scopes)
  if (preset) return <Badge tone={isMcpKey(k) ? 'product' : 'neutral'} title={scopeChips(k.scopes).join(', ')}>{preset.label}</Badge>
  return (
    <>
      {scopeChips(k.scopes).map((s) => (
        <Badge key={s}>{s}</Badge>
      ))}
    </>
  )
}
