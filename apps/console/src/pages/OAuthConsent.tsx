import { useState, type ReactNode } from 'react'
import { useSearchParams } from 'react-router'
import { Bot, Building2, CornerDownLeft, ShieldAlert, ShieldCheck, TriangleAlert } from 'lucide-react'
import { ProblemError, identity, identityKeys, type ConsentRequest, type Role } from '@owletly/sdk'
import { useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import { AuthLayout, Button, Checkbox, Field, OwlLoader, Select, cn } from '@owletly/ui'

type Scope = 'mcp:read' | 'mcp:write'

/**
 * The AI-assistant consent screen (NEW-27, P2q): owletly-core's OAuth server sends the owner here
 * (`/oauth/consent?request=…`) after an assistant such as Claude.ai or ChatGPT asked to connect. The owner sees who is
 * asking, where it returns, which workspace it acts in, what it may do (looking, acting) and which role it acts as
 * (Sales by default, Admin by choice, never Owner), then allows or denies. The decision sends the browser back to the
 * assistant. Signed in only (RequireAuth keeps the request in the return path).
 */
export function Component() {
  const [params] = useSearchParams()
  const id = params.get('request') ?? ''
  const req = useOwletlyQuery(identityKeys.consent(id), (c, { signal }) => identity.getConsentRequest(c, id, { signal }), { enabled: Boolean(id), retry: false, staleTime: Infinity })

  return (
    <AuthLayout statement="Your assistant works for you, inside the limits you set here." footer="You can disconnect an assistant any time under Developer → API keys.">
      {!id ? (
        <Problem title="This link is incomplete">Start connecting from your assistant again; it opens this page with the request.</Problem>
      ) : req.isPending ? (
        <OwlLoader label="Opening the request…" />
      ) : req.isError ? (
        <RequestError error={req.error} />
      ) : (
        <Consent req={req.data} />
      )}
    </AuthLayout>
  )
}

function RequestError({ error }: { error: unknown }) {
  if (error instanceof ProblemError && (error.status === 404 || error.code === 'oauth_request_expired')) {
    return (
      <Problem title="This request has expired">
        Requests last ten minutes and can be answered once. Go back to your assistant and connect again.
      </Problem>
    )
  }
  if (error instanceof ProblemError && error.status === 403) {
    return (
      <Problem title="Only the owner or an admin can connect an assistant">
        Your role cannot give an assistant access to this workspace. Ask the workspace owner to connect it, or switch to a workspace where you are the owner.
      </Problem>
    )
  }
  return <Problem title="The request could not be loaded">{error instanceof Error ? error.message : 'Try again in a minute.'}</Problem>
}

function Problem({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div role="alert" className="flex flex-col gap-2 rounded-xl border border-line bg-surface p-5">
      <p className="flex items-center gap-2 font-display text-lg font-semibold text-fg">
        <TriangleAlert className="size-5 text-degraded" aria-hidden="true" />
        {title}
      </p>
      <p className="text-sm text-fg-muted">{children}</p>
    </div>
  )
}

/**
 * The server's notes this screen does not already say in its own words (the self-registered warning, the return to this
 * computer and where to disconnect are shown from `client.kind`, `local_redirect` and the footer). Exported for tests.
 */
export function extraNotes(notes: readonly string[]): string[] {
  const covered = [/^This assistant runs on a computer/i, /^Owletly cannot verify who made/i, /^You can disconnect the assistant/i]
  return notes.filter((n) => !covered.some((re) => re.test(n.trim())))
}

/** The role to suggest: the server's default while the assistant may act; Viewer when the owner keeps it to looking. */
function suggestedRole(req: Pick<ConsentRequest, 'default_role' | 'roles'>, scopes: readonly Scope[]): Role {
  const canAct = scopes.includes('mcp:write')
  if (!canAct && req.roles.some((r) => r.role === 'viewer')) return 'viewer'
  return req.default_role
}

function Consent({ req }: { req: ConsentRequest }) {
  const [scopes, setScopes] = useState<Scope[]>(() => req.scopes.filter((s) => s.requested).map((s) => s.scope))
  const [role, setRole] = useState<Role>(() => suggestedRole(req, req.scopes.filter((s) => s.requested).map((s) => s.scope)))
  const [roleTouched, setRoleTouched] = useState(false)
  const decide = useOwletlyMutation((c, approve: boolean) => identity.decideConsent(c, req.id, approve ? { approve, scopes, role } : { approve: false }), {
    onSuccess: (r) => window.location.assign(r.redirect_to),
  })
  const flip = (s: Scope, on: boolean) => {
    // acting implies looking: ticking "act" ticks "look"; unticking "look" unticks "act"
    let next = on ? [...new Set([...scopes, s, ...(s === 'mcp:write' ? (['mcp:read'] as Scope[]) : [])])] : scopes.filter((x) => x !== s && !(s === 'mcp:read' && x === 'mcp:write'))
    next = req.scopes.map((x) => x.scope).filter((x) => next.includes(x))
    setScopes(next)
    if (!roleTouched) setRole(suggestedRole(req, next))
  }
  const name = req.client.name || 'An AI assistant'
  const verified = req.client.kind === 'metadata_document' && req.client.domain
  const busy = decide.isPending || decide.isSuccess

  return (
    <div className="flex flex-col gap-5">
      <header className="flex flex-col gap-3">
        <span className="flex size-11 items-center justify-center overflow-hidden rounded-xl border border-line bg-surface-2 text-product" aria-hidden="true">
          <Bot className="size-6" />
        </span>
        <h1 className="font-display text-2xl font-semibold text-fg">{name} wants to work in your Owletly workspace</h1>
        <p className={cn('flex items-start gap-2 text-sm', verified ? 'text-fg-muted' : 'text-fg')}>
          {verified ? (
            <ShieldCheck className="mt-0.5 size-4 shrink-0 text-ok" aria-hidden="true" />
          ) : (
            <ShieldAlert className="mt-0.5 size-4 shrink-0 text-degraded" aria-hidden="true" />
          )}
          <span>
            {verified
              ? `Identified by ${req.client.domain}.`
              : 'Owletly cannot check who made this assistant: it registered itself. Continue only if you started connecting it just now.'}
          </span>
        </p>
      </header>

      <dl className="grid gap-2 rounded-lg border border-line bg-surface px-4 py-3 text-sm">
        <div className="flex items-start gap-2">
          <dt className="sr-only">Workspace</dt>
          <Building2 className="mt-0.5 size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
          <dd className="min-w-0 text-fg">
            In <span className="font-medium">{req.workspace.name}</span>
            <span className="block text-xs text-fg-subtle">To connect another workspace, switch to it in the console first, then connect again.</span>
          </dd>
        </div>
        <div className="flex items-start gap-2">
          <dt className="sr-only">Returns to</dt>
          <CornerDownLeft className="mt-0.5 size-4 shrink-0 text-fg-subtle" aria-hidden="true" />
          <dd className="min-w-0 text-fg">
            Afterwards you go back to <span className="break-all font-mono text-xs font-medium">{req.redirect_host}</span>
            {req.local_redirect ? (
              <span className="mt-1 flex items-start gap-1.5 text-xs text-degraded">
                <TriangleAlert className="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
                That is an app on this computer. Allow it only if you are setting up an assistant on this machine yourself.
              </span>
            ) : null}
          </dd>
        </div>
      </dl>

      <fieldset className="flex flex-col gap-3">
        <legend className="mb-1 text-sm font-medium text-fg">What may it do?</legend>
        {req.scopes.map((s) => (
          <Checkbox
            key={s.scope}
            checked={scopes.includes(s.scope)}
            onChange={(e) => flip(s.scope, e.target.checked)}
            label={s.title}
            description={s.description}
            disabled={busy}
          />
        ))}
        {!scopes.length ? <p className="text-xs text-degraded">Tick at least one, or deny the request.</p> : null}
      </fieldset>

      <Field
        label="Acts as"
        help={`${req.roles.find((r) => r.role === role)?.description ?? ''} It can never do more than this role, nor act as the owner. Orders above your confirmation amount wait for a person.`}
      >
        <Select
          value={role}
          disabled={busy}
          onChange={(e) => {
            setRole(e.target.value as Role)
            setRoleTouched(true)
          }}
          options={req.roles.map((r) => ({ value: r.role, label: r.role.charAt(0).toUpperCase() + r.role.slice(1) }))}
        />
      </Field>

      {extraNotes(req.notes).length ? (
        <ul className="flex flex-col gap-1.5 text-xs text-fg-muted">
          {extraNotes(req.notes).map((n) => (
            <li key={n}>{n}</li>
          ))}
        </ul>
      ) : null}

      {decide.error ? (
        <p role="alert" className="rounded-md border border-down/25 bg-down/8 px-3 py-2 text-sm text-fg">
          {decide.error.code === 'assistant_key_owner_refused'
            ? 'An assistant cannot act as the owner. Pick another role.'
            : decide.error.status === 404 || decide.error.status === 409
              ? 'This request was already answered or has expired. Connect again from your assistant.'
              : decide.error.detail || decide.error.title}
        </p>
      ) : null}

      <div className="flex flex-col-reverse gap-2 sm:flex-row sm:justify-end">
        <Button variant="ghost" disabled={busy} loading={decide.isPending && decide.variables === false} onClick={() => decide.mutate(false)}>
          Deny
        </Button>
        <Button variant="primary" disabled={busy || !scopes.length} loading={decide.isPending && decide.variables === true} onClick={() => decide.mutate(true)}>
          Allow {name.length > 24 ? 'access' : name}
        </Button>
      </div>
    </div>
  )
}
