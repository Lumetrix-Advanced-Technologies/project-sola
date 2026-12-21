import { useState, type FormEvent, type ReactNode } from 'react'
import { Link } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { FlaskConical, KeyRound, LockKeyhole, Rocket, ShieldCheck, Trash2, UserPlus, Users } from 'lucide-react'
import { identity } from '@owletly/sdk'
import { opsKeys } from '@owletly/sdk/modules/ops'
import { useOwletlyClient, useOwletlyMutation, useOwletlyQuery } from '@owletly/sdk/react'
import {
  Badge,
  Button,
  Card,
  CardBody,
  CardHeader,
  ConfirmDialog,
  CopyButton,
  DateTime,
  Dialog,
  Field,
  Input,
  PageContainer,
  PageHeader,
  RecoveryCodes,
  Select,
  Textarea,
  isTotpCode,
  normalizeTotp,
  useToast,
} from '@owletly/ui'
import { ProblemNotice } from '../../components/QueryState'
import { NO_PERMISSION, useCan, useOpsMe } from '../../lib/access'
import {
  PROFILES,
  ROLES,
  emailedInvitationOf,
  oneTimePasswordOf,
  parseEmails,
  runAlpha,
  slugFromName,
  twoStepResetNotice,
  type AllowlistView,
  type MemberResult,
  type OperatorsView,
  type TesterProfile,
  type TesterWorkspace,
  type TesterWorkspaceInput,
  type TwoStepReset,
} from '../../lib/alpha'
import { useTenantLookup } from '../../lib/tenants'

const alphaKeys = {
  allowlist: () => ['ops', 'alpha', 'allowlist'] as const,
  operators: () => ['ops', 'alpha', 'operators'] as const,
}

/** A one-time password, shown once: copy it and pass it on privately (A-27); it is gone when the panel closes. */
function OneTimePassword({ email, password, onDone }: { email: string; password: string; onDone: () => void }) {
  return (
    <div role="status" className="flex flex-col gap-3 rounded-lg border border-degraded/35 bg-degraded/8 p-4">
      <p className="text-sm text-fg">
        <span className="font-medium">One-time password for {email}</span>, shown only now. Pass it on privately (never in the testers’ group). They choose
        their own at the first sign-in.
      </p>
      <p className="flex items-center gap-2 self-start rounded-md border border-line bg-surface px-3 py-2 font-mono text-md text-fg">
        {password} <CopyButton text={password} label="Copy the one-time password" />
      </p>
      <Button size="sm" variant="secondary" className="self-start" onClick={onDone}>
        I passed it on: hide it
      </Button>
    </div>
  )
}

function Section({ icon, title, description, children, actions }: { icon: ReactNode; title: string; description: ReactNode; children: ReactNode; actions?: ReactNode }) {
  return (
    <Card>
      <CardHeader
        title={
          <span className="flex items-center gap-2">
            <span className="text-accent-strong [&_svg]:size-4">{icon}</span>
            {title}
          </span>
        }
        description={description}
        actions={actions}
      />
      <CardBody>{children}</CardBody>
    </Card>
  )
}

function CreateTesterWorkspace({ canRun }: { canRun: boolean }) {
  const qc = useQueryClient()
  const [name, setName] = useState('')
  const [slug, setSlug] = useState('')
  const [slugEdited, setSlugEdited] = useState(false)
  const [ownerEmail, setOwnerEmail] = useState('')
  const [ownerName, setOwnerName] = useState('')
  const [profile, setProfile] = useState<TesterProfile>('shop')
  const [country, setCountry] = useState('BD')
  const [note, setNote] = useState('')
  const [secret, setSecret] = useState<{ email: string; password: string } | null>(null)
  const create = useOwletlyMutation((c, input: TesterWorkspaceInput) => runAlpha<TesterWorkspace>(c, 'createTesterWorkspace', input), {
    onSuccess: (r) => {
      const pw = oneTimePasswordOf(r.owner)
      if (pw && r.owner) setSecret({ email: r.owner.email, password: pw })
      void qc.invalidateQueries({ queryKey: opsKeys.all })
      void qc.invalidateQueries({ queryKey: alphaKeys.allowlist() })
    },
  })
  const effectiveSlug = slugEdited ? slug : slugFromName(name)
  const ready = name.trim() && effectiveSlug.length >= 2 && ownerEmail.includes('@') && ownerName.trim()
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (!ready) return
    setSecret(null)
    create.mutate({ name: name.trim(), slug: effectiveSlug, owner_email: ownerEmail.trim(), owner_name: ownerName.trim(), profile, country, note: note.trim() || undefined })
  }
  const done = create.data
  return (
    <Section
      icon={<FlaskConical />}
      title="Create a tester workspace"
      description="An empty workspace on the free alpha plan (never invoiced, never suspended). The owner joins the console access list and gets a one-time password."
    >
      <form onSubmit={submit} className="grid gap-4 md:grid-cols-2">
        <Field label="Workspace name" required>
          <Input value={name} onChange={(e) => setName(e.target.value)} placeholder="Rangpur Crafts" disabled={!canRun} />
        </Field>
        <Field label="Address name (slug)" required help="Lower-case letters, digits and dashes.">
          <Input
            value={effectiveSlug}
            onChange={(e) => {
              setSlugEdited(true)
              setSlug(e.target.value.toLowerCase())
            }}
            className="font-mono"
            disabled={!canRun}
          />
        </Field>
        <Field label="Owner’s email" required>
          <Input type="email" value={ownerEmail} onChange={(e) => setOwnerEmail(e.target.value)} placeholder="mina@rangpur-crafts.example" disabled={!canRun} />
        </Field>
        <Field label="Owner’s name" required>
          <Input value={ownerName} onChange={(e) => setOwnerName(e.target.value)} placeholder="Mina" disabled={!canRun} />
        </Field>
        <Field label="Who tests" help={PROFILES.find((p) => p.value === profile)?.help}>
          <Select value={profile} onChange={(e) => setProfile(e.target.value as TesterProfile)} options={PROFILES.map((p) => ({ value: p.value, label: p.label }))} disabled={!canRun} />
        </Field>
        <Field label="Country">
          <Select
            value={country}
            onChange={(e) => setCountry(e.target.value)}
            options={[
              { value: 'BD', label: 'Bangladesh' },
              { value: 'AU', label: 'Australia' },
            ]}
            disabled={!canRun}
          />
        </Field>
        <Field label="Note" help="For the team: who this is, the tester agreement date (A-21)." className="md:col-span-2">
          <Input value={note} onChange={(e) => setNote(e.target.value)} maxLength={200} placeholder="Friendly shop 1, agreement signed 2027-01-15" disabled={!canRun} />
        </Field>
        <div className="flex flex-wrap items-center gap-3 md:col-span-2">
          <Button type="submit" variant="primary" icon={<FlaskConical />} loading={create.isPending} disabled={!canRun || !ready} title={canRun ? undefined : NO_PERMISSION}>
            Create workspace
          </Button>
          {create.error ? <ProblemNotice error={create.error} compact /> : null}
        </div>
      </form>
      {done ? (
        <div className="mt-5 flex flex-col gap-3 border-t border-line pt-5">
          <p className="flex flex-wrap items-center gap-2 text-sm text-fg">
            <span>
              Created <Link className="font-medium text-accent-strong hover:underline" to={`/tenants/${done.tenant.id}`}>{done.tenant.name}</Link>{' '}
              <span className="font-mono text-xs text-fg-subtle">{done.tenant.slug}</span>
            </span>
            <Badge tone={done.plan_applied ? 'ok' : 'degraded'}>{done.plan_applied ? 'Alpha plan' : 'Alpha plan not applied'}</Badge>
            <Badge tone={done.allowlisted ? 'ok' : 'degraded'}>{done.allowlisted ? 'Owner on the access list' : 'Owner not on the access list'}</Badge>
          </p>
          {done.owner && !done.owner.created ? <p className="text-sm text-fg-muted">{done.owner.email} already had an account: they sign in with their own password.</p> : null}
          {emailedInvitationOf(done.owner) ? (
            <p className="text-sm text-fg-muted">The one-time password was emailed to {emailedInvitationOf(done.owner)}; it is not shown here.</p>
          ) : null}
          {secret ? <OneTimePassword email={secret.email} password={secret.password} onDone={() => setSecret(null)} /> : null}
        </div>
      ) : null}
    </Section>
  )
}

function AddPerson({ canRun }: { canRun: boolean }) {
  const qc = useQueryClient()
  // every workspace, not the first 200 (review 2 gap: the shared lookup pages through them)
  const tenants = useTenantLookup()
  const [tenantId, setTenantId] = useState('')
  const [email, setEmail] = useState('')
  const [name, setName] = useState('')
  const [role, setRole] = useState<(typeof ROLES)[number]>('admin')
  const [secret, setSecret] = useState<{ email: string; password: string } | null>(null)
  const add = useOwletlyMutation((c, v: { tenantId: string; input: { email: string; name: string; role: string } }) => runAlpha<MemberResult>(c, 'addWorkspaceMember', v.input, { tenantId: v.tenantId }), {
    onSuccess: (r) => {
      const pw = oneTimePasswordOf(r)
      setSecret(pw ? { email: r.email, password: pw } : null)
      void qc.invalidateQueries({ queryKey: alphaKeys.allowlist() })
    },
  })
  const items = tenants.tenants
  const ready = tenantId && email.includes('@') && name.trim()
  return (
    <Section
      icon={<UserPlus />}
      title="Add a person to a workspace"
      description="A tester joins a workspace (for example the shared Dhaka Threads demo shop) with a role, and the console access list."
    >
      <form
        className="grid gap-4 md:grid-cols-2"
        onSubmit={(e) => {
          e.preventDefault()
          if (ready) add.mutate({ tenantId, input: { email: email.trim(), name: name.trim(), role } })
        }}
      >
        <Field label="Workspace" required>
          <Select
            value={tenantId}
            onChange={(e) => setTenantId(e.target.value)}
            placeholder={tenants.isPending ? 'Loading workspaces…' : 'Choose a workspace'}
            options={items.map((t) => ({ value: t.id, label: `${t.name} (${t.slug})` }))}
            disabled={!canRun}
          />
        </Field>
        <Field label="Role">
          <Select value={role} onChange={(e) => setRole(e.target.value as (typeof ROLES)[number])} options={ROLES.map((r) => ({ value: r, label: r }))} disabled={!canRun} />
        </Field>
        <Field label="Email" required>
          <Input type="email" value={email} onChange={(e) => setEmail(e.target.value)} disabled={!canRun} />
        </Field>
        <Field label="Name" required>
          <Input value={name} onChange={(e) => setName(e.target.value)} disabled={!canRun} />
        </Field>
        <div className="flex flex-wrap items-center gap-3 md:col-span-2">
          <Button type="submit" variant="secondary" icon={<UserPlus />} loading={add.isPending} disabled={!canRun || !ready} title={canRun ? undefined : NO_PERMISSION}>
            Add to workspace
          </Button>
          {add.data ? (
            <span className="text-sm text-fg-muted">
              {add.data.email} is {add.data.role} of {add.data.slug}
              {add.data.created ? '' : ' (existing account)'}.
              {emailedInvitationOf(add.data) ? ' The one-time password was emailed to them.' : ''}
            </span>
          ) : null}
          {add.error ? <ProblemNotice error={add.error} compact /> : null}
        </div>
      </form>
      {secret ? (
        <div className="mt-4">
          <OneTimePassword email={secret.email} password={secret.password} onDone={() => setSecret(null)} />
        </div>
      ) : null}
    </Section>
  )
}

function AccessList({ canRun }: { canRun: boolean }) {
  const qc = useQueryClient()
  const list = useOwletlyQuery(alphaKeys.allowlist(), (c) => runAlpha<AllowlistView>(c, 'allowlistList', {}), { enabled: canRun, staleTime: 30_000 })
  const [emails, setEmails] = useState('')
  const [note, setNote] = useState('')
  const [removing, setRemoving] = useState<string | null>(null)
  const parsed = parseEmails(emails)
  const refresh = () => qc.invalidateQueries({ queryKey: alphaKeys.allowlist() })
  const add = useOwletlyMutation((c, v: { emails: string[]; note: string }) => runAlpha(c, 'allowlistAdd', v), {
    onSuccess: () => {
      setEmails('')
      setNote('')
      void refresh()
    },
  })
  const c = useOwletlyClient()
  const v = list.data
  return (
    <Section
      icon={<LockKeyhole />}
      title="Console access list"
      description="Only these emails (and operators) can sign in to the console during the alpha (A-14). Someone taken off loses their session within a minute."
      actions={v ? <Badge tone={v.enabled ? 'ok' : 'neutral'}>{v.enabled ? (v.forced_by_alpha ? 'On (alpha)' : 'On') : 'Off'}</Badge> : null}
    >
      {!canRun ? <p className="text-sm text-fg-muted">{NO_PERMISSION}</p> : null}
      {list.error ? <ProblemNotice error={list.error} compact /> : null}
      {v ? (
        v.entries.length ? (
          <ul className="divide-y divide-line rounded-lg border border-line">
            {v.entries.map((e) => (
              <li key={e.email} className="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2.5 text-sm">
                <span className="min-w-0 flex-1 truncate font-medium text-fg">{e.email}</span>
                {e.note ? <span className="text-fg-subtle">{e.note}</span> : null}
                <span className="text-xs text-fg-faint">
                  <DateTime value={e.created_at} format="date" />
                </span>
                <Button size="sm" variant="ghost" icon={<Trash2 />} aria-label={`Remove ${e.email}`} onClick={() => setRemoving(e.email)}>
                  Remove
                </Button>
              </li>
            ))}
          </ul>
        ) : (
          <p className="text-sm text-fg-muted">Nobody yet. Creating a tester workspace adds its owner.</p>
        )
      ) : null}
      {canRun ? (
        <form
          className="mt-4 grid gap-3 md:grid-cols-[2fr_1fr_auto] md:items-end"
          onSubmit={(e) => {
            e.preventDefault()
            if (parsed.valid.length && !parsed.invalid.length) add.mutate({ emails: parsed.valid, note: note.trim() })
          }}
        >
          <Field label="Emails to add" help="One per line, or separated by commas." error={parsed.invalid.length ? `Not an email: ${parsed.invalid.join(', ')}` : undefined}>
            <Textarea rows={2} value={emails} onChange={(e) => setEmails(e.target.value)} placeholder="rafi@rangpur-crafts.example" />
          </Field>
          <Field label="Note">
            <Input value={note} onChange={(e) => setNote(e.target.value)} maxLength={200} placeholder="Rangpur Crafts (friendly shop 1)" />
          </Field>
          <Button type="submit" variant="secondary" loading={add.isPending} disabled={!parsed.valid.length || parsed.invalid.length > 0}>
            Add {parsed.valid.length > 1 ? `${parsed.valid.length} emails` : 'email'}
          </Button>
          {add.error ? <ProblemNotice error={add.error} compact /> : null}
        </form>
      ) : null}
      <ConfirmDialog
        open={removing !== null}
        onClose={() => setRemoving(null)}
        tone="danger"
        title={`Remove ${removing ?? ''} from the access list?`}
        description="They cannot sign in to the console any more, and an open session ends within a minute. Their account and workspace stay."
        confirmLabel="Remove"
        requireText={removing ?? undefined}
        onConfirm={async () => {
          if (!removing) return
          await runAlpha(c, 'allowlistRemove', { emails: [removing] }, { reason: 'removed from the alpha access list in ops' })
          setRemoving(null)
          await refresh()
        }}
      />
    </Section>
  )
}

function Operators({ canRun }: { canRun: boolean }) {
  const qc = useQueryClient()
  const c = useOwletlyClient()
  const { toast } = useToast()
  const me = useOpsMe()
  const list = useOwletlyQuery(alphaKeys.operators(), (cl) => runAlpha<OperatorsView>(cl, 'listOperators', {}), { enabled: canRun, staleTime: 30_000 })
  const [resetting, setResetting] = useState<string | null>(null)
  const [codesOpen, setCodesOpen] = useState(false)
  const v = list.data
  const myEmail = me.data?.email
  return (
    <Section
      icon={<Users />}
      title="Operators"
      description={
        v ? `At most ${v.max} named operators (A-13). ${v.two_step_required ? 'Two-step login is required for every operator.' : 'Two-step login is optional on this server.'}` : 'Platform admins of this server (A-13).'
      }
      actions={
        <Button size="sm" variant="secondary" icon={<KeyRound />} onClick={() => setCodesOpen(true)}>
          New recovery codes
        </Button>
      }
    >
      {list.error ? <ProblemNotice error={list.error} compact /> : null}
      {v ? (
        <ul className="divide-y divide-line rounded-lg border border-line">
          {v.operators.map((o) => (
            <li key={o.user_id} className="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2.5 text-sm">
              <span className="min-w-0 flex-1">
                <span className="font-medium text-fg">{o.name}</span> <span className="text-fg-subtle">{o.email}</span>
              </span>
              {o.disabled ? <Badge tone="neutral">Disabled</Badge> : null}
              <Badge tone={o.two_step_enabled ? 'ok' : 'degraded'} icon={<ShieldCheck />}>
                {o.two_step_enabled ? 'Two-step on' : 'No two-step yet'}
              </Badge>
              <span className="text-xs text-fg-faint">{o.last_login_at ? <DateTime value={o.last_login_at} format="relative" /> : 'Never signed in'}</span>
              {o.two_step_enabled && o.email !== myEmail ? (
                <Button size="sm" variant="ghost" onClick={() => setResetting(o.email)}>
                  Reset two-step
                </Button>
              ) : null}
            </li>
          ))}
        </ul>
      ) : null}
      <p className="mt-3 text-xs text-fg-subtle">
        New operators are created on the server: <code className="font-mono">owletly admin create --email … --name …</code> (the one-time password is shown once).
      </p>
      <ConfirmDialog
        open={resetting !== null}
        onClose={() => setResetting(null)}
        tone="danger"
        title={`Reset two-step login for ${resetting ?? ''}?`}
        description="For a lost phone: their authenticator and recovery codes stop working. They sign in with their password and set two-step login up again before ops opens. They are emailed a security notice when mail is set up."
        confirmLabel="Reset two-step login"
        requireText={resetting ?? undefined}
        onConfirm={async () => {
          if (!resetting) return
          const r = await runAlpha<TwoStepReset>(c, 'resetTwoStep', { email: resetting }, { reason: 'operator lost their two-step device' })
          // whether the security notice left: when it did not, the operator tells the person (BUG-1036)
          const n = twoStepResetNotice(resetting, r)
          toast({ tone: n.tone, title: n.title, description: n.description, duration: n.keep ? 0 : undefined })
          setResetting(null)
          await qc.invalidateQueries({ queryKey: alphaKeys.operators() })
        }}
      />
      {codesOpen ? <RecoveryCodesDialog onClose={() => setCodesOpen(false)} account={myEmail} /> : null}
    </Section>
  )
}

/** Replace one's own recovery codes (a current code from the app); the old ones stop working. */
function RecoveryCodesDialog({ onClose, account }: { onClose: () => void; account?: string }) {
  const [code, setCode] = useState('')
  const [stored, setStored] = useState(false)
  const regen = useOwletlyMutation((c, v: string) => identity.regenerateRecoveryCodes(c, { code: v }))
  const codes = regen.data?.recovery_codes
  return (
    <Dialog
      open
      onClose={onClose}
      title="New recovery codes"
      description={codes ? 'Your old recovery codes no longer work.' : 'Enter a code from your authenticator app. The new codes replace the old ones.'}
      lockedReason={codes && !stored ? 'Tick the box once the new codes are stored.' : undefined}
      footer={
        codes ? (
          <Button variant="primary" disabled={!stored} onClick={onClose}>
            Done
          </Button>
        ) : (
          <>
            <Button variant="ghost" onClick={onClose}>
              Cancel
            </Button>
            <Button variant="primary" loading={regen.isPending} disabled={!isTotpCode(code)} onClick={() => regen.mutate(normalizeTotp(code))}>
              Make new codes
            </Button>
          </>
        )
      }
    >
      {codes ? (
        <RecoveryCodes codes={codes} account={account} onConfirmedChange={setStored} />
      ) : (
        <div className="flex flex-col gap-3">
          <Field label="Code from your authenticator app" required>
            <Input inputMode="numeric" autoComplete="one-time-code" value={code} onChange={(e) => setCode(e.target.value)} autoFocus className="font-mono tracking-[0.2em]" />
          </Field>
          {regen.error ? <ProblemNotice error={regen.error} compact /> : null}
        </div>
      )}
    </Dialog>
  )
}

function GoingLive() {
  return (
    <Section
      icon={<Rocket />}
      title="Going live (graduation)"
      description="The alpha runs on the production system with the integration simulators (A-01). Switching to live deletes everything the alpha produced, on the server."
    >
      <ol className="list-decimal space-y-2 pl-5 text-sm text-fg-muted">
        <li>
          Check what would happen: <code className="font-mono text-xs text-fg">owletly alpha status</code> (the live gates and what a purge removes).
        </li>
        <li>
          Stop the alpha, prepare the live configuration (<code className="font-mono text-xs text-fg">OWLETLY_INTEGRATIONS_MODE=live</code>, no{' '}
          <code className="font-mono text-xs text-fg">OWLETLY_ALPHA</code>), and dry-run <code className="font-mono text-xs text-fg">owletly alpha graduate</code>.
        </li>
        <li>
          Run <code className="font-mono text-xs text-fg">owletly alpha graduate --confirm</code>: every alpha workspace and the simulator data are deleted; operators,
          settings, the academy and the audit log stay.
        </li>
      </ol>
      <p className="mt-3 text-sm">
        <Link to="/kb/runbooks/alpha.md" className="font-medium text-accent-strong hover:underline">
          The alpha runbook
        </Link>{' '}
        <span className="text-fg-subtle">has every gate and what each step deletes.</span>
      </p>
    </Section>
  )
}

/** The internal alpha: tester workspaces, the console access list, operators and the way to live. */
export function AlphaPage() {
  const can = useCan()
  const canRun = can('ops.action.run')
  return (
    <PageContainer>
      <PageHeader
        title="Alpha"
        description="The internal alpha runs on the production system in simulator mode: the team first, then 3-5 friendly shops on made-up customer data (A-01, A-02, A-09)."
        meta={
          <>
            <Badge tone="info">Simulator mode</Badge>
            <Badge tone="neutral">Free alpha plan</Badge>
          </>
        }
      />
      <div className="flex flex-col gap-6">
        <CreateTesterWorkspace canRun={canRun} />
        <AddPerson canRun={canRun} />
        <AccessList canRun={canRun} />
        <Operators canRun={canRun} />
        <GoingLive />
      </div>
    </PageContainer>
  )
}
