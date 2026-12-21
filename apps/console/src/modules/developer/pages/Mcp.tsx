import { useState, type ReactNode } from 'react'
import { useSearchParams } from 'react-router'
import { Bot, Eye, KeyRound, Lock, PencilLine, Plus } from 'lucide-react'
import { useOwletlyClient } from '@owletly/sdk/react'
import type { McpTool, ScopedApiKey } from '@owletly/sdk/modules/developer'
import { Badge, Button, Card, CardBody, CardHeader, CodeBlock, CopyButton, DateTime, Field, Select, Skeleton, TabList, TabPanel, Tabs, cn } from '@owletly/ui'
import { CreateKeyDialog } from '../components/CreateKeyDialog'
import { McpConfirmations } from '../components/McpConfirmations'
import { DeveloperPage } from '../components/DeveloperPage'
import { NO_PERMISSION, useDeveloperAccess } from '../lib/access'
import { claudeCodeCommand, claudeCodeJson, claudeDesktopJson, curlCheck, envLine, genericSetup, mcpUrl, splitTools, toolSummary } from '../lib/mcp'
import { ProblemNotice } from '../lib/problem'
import { useKeys, useMcpTools } from '../lib/queries'
import { canActMcp, keyHint, roleLabel } from '../lib/scopes'

type ClientTab = 'claude-code' | 'claude-desktop' | 'other' | 'check'

/** /developer/mcp — connect an AI assistant: the endpoint, a key the owner picks, copy-paste setups and the tools. */
export function Component() {
  const access = useDeveloperAccess()
  const client = useOwletlyClient()
  const [params, setParams] = useSearchParams()
  const keys = useKeys(access.canReadKeys)
  const tools = useMcpTools(access.canReadTools)
  const [tab, setTab] = useState<ClientTab>('claude-code')
  const [creating, setCreating] = useState(false)

  const url = mcpUrl(tools.data, client.baseUrl, typeof window === 'undefined' ? 'http://localhost' : window.location.origin)
  const keyId = params.get('key') ?? ''
  const picked: ScopedApiKey | undefined = keys.mcp.find((k) => k.id === keyId) ?? (keyId ? undefined : keys.mcp[0])
  const ref = picked ? { name: picked.name, prefix: picked.prefix } : undefined
  const pick = (id: string) =>
    setParams(
      (p) => {
        const n = new URLSearchParams(p)
        if (id) n.set('key', id)
        else n.delete('key')
        return n
      },
      { replace: true },
    )
  const version = tools.data?.protocol_versions?.[0]
  const { read, write } = splitTools(tools.data?.data ?? [])

  return (
    <DeveloperPage>
      <section aria-labelledby="mcp-h" className="flex flex-col gap-3">
        <div className="flex items-start gap-3">
          <span aria-hidden="true" className="mt-0.5 inline-flex size-9 shrink-0 items-center justify-center rounded-lg bg-product-soft text-[var(--product-ink)]">
            <Bot className="size-5" />
          </span>
          <div className="min-w-0">
            <h2 id="mcp-h" className="font-display text-md font-medium text-fg">
              Let your AI assistant run the shop with you
            </h2>
            <p className="text-sm text-fg-muted">
              MCP (Model Context Protocol) lets an assistant such as Claude use Owletly’s tools, like looking up an order or adjusting stock, with a key you control and can revoke.
            </p>
          </div>
        </div>
        <div className="flex flex-col gap-1.5 rounded-lg border border-line bg-surface px-4 py-3">
          <span className="text-xs text-fg-subtle" id="mcp-url-label">
            Your MCP server
          </span>
          <div className="flex min-w-0 items-center gap-2">
            {tools.isPending && access.canReadTools ? <Skeleton className="h-5 w-64" /> : <code aria-labelledby="mcp-url-label" className="min-w-0 break-all font-mono text-sm text-fg">{url}</code>}
            <CopyButton text={url} label="Copy the MCP server address" />
          </div>
          <span className="text-xs text-fg-subtle">Streamable HTTP · sign in with Owletly, or with an API key{version ? ` · protocol ${version}` : ''}</span>
        </div>
        <p className="text-sm text-fg-muted">
          <span className="font-medium text-fg">Claude.ai, ChatGPT and other assistants with sign-in:</span> add this address as a custom connector. The assistant opens an
          Owletly page where you choose what it may do and which role it acts as; no key to copy. It then appears under API keys, where you can disconnect it.
          For tools without sign-in, create a key below.
        </p>
      </section>

      <McpConfirmations />

      <Card>
        <CardHeader title="1. Choose the key your assistant uses" description="An assistant key works only on the MCP server, never on the rest of the API." />
        <CardBody className="flex flex-col gap-3 pt-0">
          {!access.loading && !access.canReadKeys ? (
            <p className="text-sm text-fg-muted">Only the owner or an admin can see keys. Ask them for an assistant key.</p>
          ) : keys.isError ? (
            <ProblemNotice error={keys.error} title="Keys could not be loaded" onRetry={() => void keys.refetch()} />
          ) : keys.isPending ? (
            <Skeleton className="h-9 max-w-sm" />
          ) : keys.mcp.length === 0 ? (
            <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-dashed border-line-strong px-4 py-3">
              <p className="text-sm text-fg-muted">No assistant key yet. Create one with “AI assistant” access; its secret is shown once.</p>
              <Button variant="primary" icon={<Plus />} disabled={!access.canManageKeys} title={access.canManageKeys ? undefined : NO_PERMISSION} onClick={() => setCreating(true)}>
                Create an assistant key
              </Button>
            </div>
          ) : (
            <div className="flex flex-wrap items-end gap-3">
              <Field label="Key" className="min-w-0 flex-1 basis-64 sm:max-w-sm">
                <Select
                  value={picked?.id ?? ''}
                  onChange={(e) => pick(e.target.value)}
                  placeholder={picked ? undefined : 'Choose a key'}
                  options={keys.mcp.map((k) => ({ value: k.id, label: `${k.name} (${keyHint(k.prefix)})` }))}
                />
              </Field>
              <Button variant="ghost" icon={<Plus />} disabled={!access.canManageKeys} title={access.canManageKeys ? undefined : NO_PERMISSION} onClick={() => setCreating(true)}>
                New assistant key
              </Button>
            </div>
          )}
          {picked ? <KeyFacts k={picked} /> : null}
        </CardBody>
      </Card>

      <Card>
        <CardHeader title="2. Add Owletly to your assistant" description="Keep the key’s secret in the OWLETLY_API_KEY environment variable (or where the setup says), never in a shared file." />
        <CardBody className="pt-0">
          <Tabs value={tab} onValueChange={(v) => setTab(v as ClientTab)}>
            <TabList
              aria-label="Assistant"
              items={[
                { value: 'claude-code', label: 'Claude Code' },
                { value: 'claude-desktop', label: 'Claude Desktop' },
                { value: 'other', label: 'Other clients' },
                { value: 'check', label: 'Check the connection' },
              ]}
            />
            <TabPanel value="claude-code" className="mt-4 flex flex-col gap-3">
              <p className="text-sm text-fg-muted">In a terminal, set the secret once, then add the server:</p>
              <CodeBlock code={`${envLine(ref)}\n${claudeCodeCommand(url)}`} language="bash" />
              <p className="text-sm text-fg-muted">
                Or share it with a project in <code className="font-mono text-xs">.mcp.json</code> (the secret stays in each person’s environment):
              </p>
              <CodeBlock code={claudeCodeJson(url)} language="json" />
            </TabPanel>
            <TabPanel value="claude-desktop" className="mt-4 flex flex-col gap-3">
              <p className="text-sm text-fg-muted">
                In Claude Desktop open Settings, Developer, Edit config, and add this to <code className="font-mono text-xs">claude_desktop_config.json</code>. It uses the
                open-source mcp-remote bridge (needs Node.js). Replace the text in angle brackets with the key’s secret, then restart Claude Desktop.
              </p>
              <CodeBlock code={claudeDesktopJson(url, ref)} language="json" />
            </TabPanel>
            <TabPanel value="other" className="mt-4 flex flex-col gap-3">
              <p className="text-sm text-fg-muted">Any MCP client that speaks Streamable HTTP and lets you add a header (Cursor, the official MCP SDKs, your own agent):</p>
              <CodeBlock code={genericSetup(url, ref)} language="text" />
              <p className="text-xs text-fg-subtle">Clients that only offer sign-in with OAuth (such as Claude.ai web connectors) cannot connect yet: use Claude Desktop with the bridge above.</p>
            </TabPanel>
            <TabPanel value="check" className="mt-4 flex flex-col gap-3">
              <p className="text-sm text-fg-muted">
                Run this with the secret in <code className="font-mono text-xs">OWLETLY_API_KEY</code>. A working key answers with the list of tools it may use; a wrong key gets error
                −31001, a key without assistant access −31003.
              </p>
              <CodeBlock code={curlCheck(url, version)} language="bash" />
              <p className="text-xs text-fg-subtle">Once it works, the key’s “last used” time above updates.</p>
            </TabPanel>
          </Tabs>
        </CardBody>
      </Card>

      <Card>
        <CardHeader title="What your assistant can do" description="Tools run through the same rules as the console: your roles, kill switches and the audit log. Phone numbers come back masked and addresses as the district only." />
        <CardBody className="pt-0">
          {!access.loading && !access.canReadTools ? (
            <p className="text-sm text-fg-muted">Your role cannot see the tool list.</p>
          ) : tools.isError ? (
            <ProblemNotice error={tools.error} title="The tool list could not be loaded" onRetry={() => void tools.refetch()} />
          ) : tools.isPending ? (
            <div className="grid gap-2 md:grid-cols-2">
              <Skeleton className="h-40" />
              <Skeleton className="h-40" />
            </div>
          ) : (
            <div className="grid gap-6 md:grid-cols-2">
              <ToolGroup title="Look up" icon={<Eye />} blurb="Any assistant key." tools={read} />
              <ToolGroup
                title="Act"
                icon={<PencilLine />}
                blurb="Only keys with “look and act” access (mcp:write). Each call is recorded with the key as the actor."
                tools={write}
                locked={picked ? !canActMcp(picked) : false}
              />
            </div>
          )}
        </CardBody>
      </Card>

      <ul className="flex flex-col gap-1 text-xs text-fg-subtle">
        <li>Each key has a per-minute call limit (120 by default); an assistant that goes faster is asked to wait.</li>
        <li>Replies to customers follow the same rules as the inbox: outside Meta’s 24-hour window an assistant cannot message on Messenger, Instagram or WhatsApp.</li>
        <li>Owletly never uses your data to train AI models.</li>
      </ul>

      <CreateKeyDialog open={creating} onClose={() => setCreating(false)} initialPreset="assistant_read" isOwner={access.isOwner} onCreated={(k) => pick(k.id)} />
    </DeveloperPage>
  )
}

function KeyFacts({ k }: { k: ScopedApiKey }) {
  const act = canActMcp(k)
  return (
    <dl className="grid gap-2 rounded-lg bg-surface-2 px-4 py-3 text-sm sm:grid-cols-3">
      <div>
        <dt className="text-xs text-fg-subtle">Access</dt>
        <dd className="mt-0.5 text-fg">{act ? 'Look and act' : 'Look only'}</dd>
      </div>
      <div>
        <dt className="text-xs text-fg-subtle">Acts as</dt>
        <dd className="mt-0.5 text-fg">{k.roles.map(roleLabel).join(', ')}</dd>
      </div>
      <div>
        <dt className="text-xs text-fg-subtle">Last used</dt>
        <dd className="mt-0.5 text-fg" aria-live="polite">
          {k.last_used_at ? (
            <>
              <DateTime value={k.last_used_at} format="relative" />
            </>
          ) : (
            <span className="text-fg-muted">Not yet: this updates when your assistant first connects.</span>
          )}
        </dd>
      </div>
    </dl>
  )
}

function ToolGroup({ title, icon, blurb, tools, locked }: { title: string; icon: ReactNode; blurb: string; tools: McpTool[]; locked?: boolean }) {
  return (
    <section aria-label={`${title} tools`} className="flex min-w-0 flex-col gap-2">
      <div>
        <h3 className="flex items-center gap-1.5 text-sm font-medium text-fg [&_svg]:size-4 [&_svg]:text-fg-subtle">
          {icon}
          {title}
          <Badge className="ml-1">{tools.length}</Badge>
        </h3>
        <p className="text-xs text-fg-subtle">{blurb}</p>
        {locked ? (
          <p className="mt-1 flex items-center gap-1 text-xs text-degraded">
            <Lock className="size-3.5" aria-hidden="true" />
            The chosen key is look-only: these are refused for it.
          </p>
        ) : null}
      </div>
      <ul className={cn('flex flex-col divide-y divide-line rounded-lg border border-line', locked && 'opacity-70')}>
        {tools.map((t) => (
          <li key={t.name} className="px-3 py-2">
            <p className="flex flex-wrap items-baseline gap-x-2 text-sm">
              <span className="font-medium text-fg">{t.title}</span>
              <code className="font-mono text-xs text-fg-subtle">{t.name}</code>
              {t.annotations.destructiveHint ? <Badge tone="degraded">changes data</Badge> : null}
            </p>
            <p className="mt-0.5 text-xs text-fg-muted" title={t.description}>
              {toolSummary(t)}
            </p>
          </li>
        ))}
      </ul>
      {tools.length === 0 ? (
        <p className="flex items-center gap-1.5 text-sm text-fg-subtle">
          <KeyRound className="size-4" aria-hidden="true" />
          None.
        </p>
      ) : null}
    </section>
  )
}
