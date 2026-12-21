import { useRef, useState, type FormEvent } from 'react'
import { Link } from 'react-router'
import { ArrowRight, KeyRound } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import type { Role } from '@owletly/sdk'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { developer, developerKeys, type ScopedApiKey } from '@owletly/sdk/modules/developer'
import { Button, Dialog, Field, Input, Select, buttonClass, cn } from '@owletly/ui'
import { fieldError, ProblemNotice } from '../lib/problem'
import { PRESETS, isMcpKey, keyNameError, newKeyProblem, presetById, rolesFor, type PresetId } from '../lib/scopes'
import { SECRET_LOCK_REASON, SecretReveal } from './SecretReveal'

export interface CreateKeyDialogProps {
  open: boolean
  onClose: () => void
  /** Pre-selected access (the MCP page opens it on "AI assistant"). */
  initialPreset?: PresetId
  /** Only owners may create owner keys. */
  isOwner: boolean
  onCreated?: (key: ScopedApiKey) => void
}

/** Create a scoped key: name, access preset, role; then its secret, once. */
export function CreateKeyDialog(props: CreateKeyDialogProps) {
  // mounted only while open: the secret and the form reset each time
  return props.open ? <CreateKeyBody {...props} /> : null
}

function CreateKeyBody({ onClose, initialPreset = 'rest', isOwner, onCreated }: CreateKeyDialogProps) {
  const qc = useQueryClient()
  const [name, setName] = useState('')
  const [preset, setPreset] = useState<PresetId>(initialPreset)
  const [role, setRole] = useState<Role>(presetById(initialPreset).defaultRole)
  const [roleTouched, setRoleTouched] = useState(false)
  const [showErrors, setShowErrors] = useState(false)
  const [created, setCreated] = useState<{ key: ScopedApiKey; secret: string } | null>(null)
  const [stored, setStored] = useState(false)
  const nameRef = useRef<HTMLInputElement>(null)

  const create = useOwletlyMutation(
    (c) => developer.createKey(c, { name: name.trim(), roles: [role], scopes: presetById(preset).scopes }),
    {
      onSuccess: (r) => {
        setCreated({ key: r.api_key, secret: r.secret })
        void qc.invalidateQueries({ queryKey: developerKeys.keys() })
        onCreated?.(r.api_key)
      },
      // a create replayed after a lost answer: the key exists without its secret, so list it for revoking
      onError: (e) => {
        if (e.code === 'idempotent_secret_not_replayable') void qc.invalidateQueries({ queryKey: developerKeys.keys() })
      },
    },
  )

  const nameErr = (showErrors ? keyNameError(name) : null) ?? fieldError(create.error, 'name') ?? null
  const roles = rolesFor(preset, isOwner)
  // NEW-18: no key holds every scope at once, and an assistant never acts as the owner (the server refuses both too)
  const policy = newKeyProblem(role, preset)

  function submit(e: FormEvent) {
    e.preventDefault()
    if (keyNameError(name)) {
      setShowErrors(true)
      nameRef.current?.focus()
      return
    }
    if (policy) return
    create.mutate()
  }

  if (created) {
    const mcp = isMcpKey(created.key)
    return (
      <Dialog
        open
        onClose={onClose}
        lockedReason={stored ? undefined : SECRET_LOCK_REASON}
        dismissible={false}
        size="md"
        title={`Key “${created.key.name}” created`}
        description="This is the secret your tool signs in with."
        footer={
          <>
            {mcp ? (
              <Link
                to={`/developer/mcp?key=${encodeURIComponent(created.key.id)}`}
                onClick={(e) => {
                  if (!stored) e.preventDefault()
                  else onClose()
                }}
                aria-disabled={!stored}
                className={cn(buttonClass({ variant: 'secondary' }), !stored && 'pointer-events-none opacity-50')}
              >
                Set up your assistant
                <ArrowRight aria-hidden="true" />
              </Link>
            ) : null}
            <Button variant="primary" disabled={!stored} onClick={onClose}>
              Done
            </Button>
          </>
        }
      >
        <p className="sr-only" role="status">
          Key created. Copy the secret now; it is shown only once.
        </p>
        <SecretReveal
          secret={created.secret}
          label="API key secret"
          lostHint="If you lose it, revoke this key and create a new one."
          acknowledged={stored}
          onAcknowledge={setStored}
        />
      </Dialog>
    )
  }

  return (
    <Dialog
      open
      onClose={() => !create.isPending && onClose()}
      size="lg"
      title="Create an API key"
      description="A key lets one tool work with your Owletly data. Give each tool its own key, so you can revoke one without touching the others."
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={create.isPending}>
            Cancel
          </Button>
          <Button variant="primary" type="submit" form="create-key-form" icon={<KeyRound />} loading={create.isPending} disabled={Boolean(policy)}>
            Create key
          </Button>
        </>
      }
    >
      <form id="create-key-form" noValidate onSubmit={submit} className="flex flex-col gap-5">
        {create.error && !fieldError(create.error, 'name') ? <ProblemNotice error={create.error} /> : null}
        <Field label="Name" required help="Where the key is used, so you recognise it later: “Zapier”, “Claude on my laptop”." error={nameErr ?? undefined}>
          <Input ref={nameRef} value={name} onChange={(e) => setName(e.target.value)} maxLength={100} autoComplete="off" spellCheck={false} autoFocus />
        </Field>

        <fieldset className="flex flex-col gap-2">
          <legend className="mb-1.5 text-sm font-medium text-fg">What may it do?</legend>
          <div className="grid gap-2 sm:grid-cols-2">
            {PRESETS.map((p) => {
              const checked = preset === p.id
              return (
                <label
                  key={p.id}
                  className={cn(
                    'flex cursor-pointer gap-3 rounded-lg border px-3 py-2.5 text-sm transition-colors has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-focus',
                    checked ? 'border-product bg-product-soft' : 'border-line hover:border-line-strong',
                  )}
                >
                  <input
                    type="radio"
                    name="preset"
                    value={p.id}
                    checked={checked}
                    onChange={() => {
                      setPreset(p.id)
                      // an assistant never acts as the owner: fall back to the preset's role
                      if (!roleTouched || !rolesFor(p.id, isOwner).some((r) => r.value === role)) setRole(p.defaultRole)
                    }}
                    className="mt-1 size-4 shrink-0 accent-[var(--color-product)]"
                  />
                  <span className="min-w-0">
                    <span className="block font-medium text-fg">{p.label}</span>
                    <span className="block text-fg-muted">{p.blurb}</span>
                    <span className="mt-0.5 block text-xs text-fg-subtle">For: {p.examples}</span>
                  </span>
                </label>
              )
            })}
          </div>
        </fieldset>

        <Field
          label="Acts as"
          help={`${roles.find((r) => r.value === role)?.help ?? ''} The key can never do more than this role, nor more than you can do yourself. Pick the smallest role that does the job.${
            role === 'admin' ? ' Admin is needed only to publish listings to your channels.' : ''
          }`}
          error={policy ?? fieldError(create.error, 'roles')}
        >
          <Select
            value={role}
            onChange={(e) => {
              setRole(e.target.value as Role)
              setRoleTouched(true)
            }}
            options={roles.map((r) => ({ value: r.value, label: r.label }))}
            className="sm:max-w-xs"
          />
        </Field>
      </form>
    </Dialog>
  )
}
