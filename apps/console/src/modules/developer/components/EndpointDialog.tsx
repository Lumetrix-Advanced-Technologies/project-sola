import { useState, type FormEvent } from 'react'
import { useNavigate } from 'react-router'
import { Send, Webhook } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { ProblemError } from '@owletly/sdk'
import { useOwletlyMutation } from '@owletly/sdk/react'
import { developer, developerKeys, type EndpointWithSecret, type WebhookEndpoint, type WebhookEventType } from '@owletly/sdk/modules/developer'
import { Button, Dialog, Field, Input, SkeletonText, useToast } from '@owletly/ui'
import { endpointUrlError } from '../lib/webhooks'
import { fieldError, problemMessage, ProblemNotice } from '../lib/problem'
import { EventPicker } from './EventPicker'
import { SECRET_LOCK_REASON, SecretReveal } from './SecretReveal'

export interface EndpointDialogProps {
  open: boolean
  onClose: () => void
  /** Absent: create a new endpoint. */
  endpoint?: WebhookEndpoint
  types: readonly WebhookEventType[] | undefined
  mode: 'simulator' | 'live' | undefined
}

export function EndpointDialog(props: EndpointDialogProps) {
  return props.open ? <EndpointBody {...props} /> : null
}

function EndpointBody({ onClose, endpoint, types, mode }: EndpointDialogProps) {
  const qc = useQueryClient()
  const navigate = useNavigate()
  const { toast } = useToast()
  const [url, setUrl] = useState(endpoint?.url ?? '')
  const [description, setDescription] = useState(endpoint?.description ?? '')
  const [events, setEvents] = useState<Set<string>>(() => new Set(endpoint?.event_types ?? []))
  const [showErrors, setShowErrors] = useState(false)
  const [created, setCreated] = useState<EndpointWithSecret | null>(null)
  const [stored, setStored] = useState(false)

  const save = useOwletlyMutation(
    async (c): Promise<EndpointWithSecret | WebhookEndpoint> => {
      const body = { url: url.trim(), description: description.trim(), event_types: [...events] }
      return endpoint ? developer.updateEndpoint(c, endpoint.id, { ...body, version: endpoint.version }) : developer.createEndpoint(c, body)
    },
    {
      onSuccess: (r) => {
        void qc.invalidateQueries({ queryKey: developerKeys.endpoints() })
        if ('secret' in r) setCreated(r)
        else {
          toast({ tone: 'ok', title: 'Endpoint saved' })
          onClose()
        }
      },
      // a create replayed after a lost answer: the endpoint exists without its secret, so list it for rotating
      onError: (e) => {
        if (e.code === 'idempotent_secret_not_replayable') void qc.invalidateQueries({ queryKey: developerKeys.endpoints() })
      },
    },
  )
  const test = useOwletlyMutation((c, id: string) => developer.sendTest(c, id), {
    onSuccess: () => toast({ tone: 'ok', title: 'Test event queued', description: 'It shows in the delivery log in a moment.' }),
    onError: (e) => toast({ tone: 'down', title: 'No test sent', description: problemMessage(e) }),
  })

  const urlErr = (showErrors ? endpointUrlError(url, mode) : null) ?? fieldError(save.error, 'url') ?? (save.error instanceof ProblemError && save.error.code === 'unsafe_url' ? problemMessage(save.error) : undefined)
  const eventsErr = (showErrors && events.size === 0 ? 'Choose at least one event.' : undefined) ?? fieldError(save.error, 'event_types')
  const otherError = save.error && !urlErr && !eventsErr ? save.error : null

  function submit(e: FormEvent) {
    e.preventDefault()
    if (endpointUrlError(url, mode) || events.size === 0) {
      setShowErrors(true)
      return
    }
    save.mutate()
  }

  if (created) {
    const id = created.endpoint.id
    return (
      <Dialog
        open
        onClose={onClose}
        lockedReason={stored ? undefined : SECRET_LOCK_REASON}
        dismissible={false}
        title="Endpoint added"
        description="owletly signs every delivery with this secret, so your receiver can check that it really came from owletly."
        footer={
          <>
            <Button variant="secondary" icon={<Send />} disabled={!stored} loading={test.isPending} onClick={() => test.mutate(id)}>
              Send a test event
            </Button>
            <Button
              variant="primary"
              disabled={!stored}
              onClick={() => {
                onClose()
                navigate(`/developer/webhooks/${encodeURIComponent(id)}`)
              }}
            >
              Done
            </Button>
          </>
        }
      >
        <p className="sr-only" role="status">
          Endpoint added. Copy the signing secret now; it is shown only once.
        </p>
        <SecretReveal
          secret={created.secret}
          label="Signing secret"
          lostHint="If you lose it, rotate the secret on the endpoint’s page."
          acknowledged={stored}
          onAcknowledge={setStored}
        />
      </Dialog>
    )
  }

  return (
    <Dialog
      open
      onClose={() => !save.isPending && onClose()}
      size="lg"
      title={endpoint ? 'Edit endpoint' : 'Add a webhook endpoint'}
      description="owletly sends a signed POST to this address whenever one of the chosen events happens, and retries for about a day if your receiver does not answer."
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={save.isPending}>
            Cancel
          </Button>
          <Button variant="primary" type="submit" form="endpoint-form" icon={<Webhook />} loading={save.isPending}>
            {endpoint ? 'Save endpoint' : 'Add endpoint'}
          </Button>
        </>
      }
    >
      <form id="endpoint-form" noValidate onSubmit={submit} className="flex flex-col gap-5">
        {otherError ? <ProblemNotice error={otherError} /> : null}
        <Field
          label="Endpoint address"
          required
          error={urlErr}
          help={
            mode === 'simulator'
              ? 'Test mode: http and addresses on your own computer (http://127.0.0.1:…) work too, so you can try a local receiver. Live mode accepts public https addresses only.'
              : 'A public https address, for example the URL Zapier, Make or n8n gives you. Its path and query are kept.'
          }
        >
          <Input value={url} onChange={(e) => setUrl(e.target.value)} placeholder="https://hooks.example.com/owletly" inputMode="url" autoComplete="off" spellCheck={false} autoFocus={!endpoint} />
        </Field>
        <Field label="Description" help="Optional: what receives it, so you recognise it later.">
          <Input value={description} onChange={(e) => setDescription(e.target.value)} maxLength={200} placeholder="Zapier: new orders to Google Sheets" />
        </Field>
        {types ? (
          <EventPicker types={types} selected={events} onChange={setEvents} error={eventsErr} />
        ) : (
          <div role="status" aria-label="Loading the event list">
            <SkeletonText lines={4} />
          </div>
        )}
      </form>
    </Dialog>
  )
}
