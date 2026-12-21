import { describe, expect, it, vi } from 'vitest'
import type { ReactElement } from 'react'
import { MemoryRouter } from 'react-router'
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { ProblemError } from '@owletly/sdk'
import type { FlagState } from '@owletly/sdk/modules/ops'
import { ToastProvider } from '@owletly/ui'
import { FlagsPanel } from './FlagsPanel'
import { KillSwitchPanel } from './KillSwitchPanel'
import { SettingsPanel } from './SettingsPanel'

/** Panels that link to incidents need a router. */
const renderR = (ui: ReactElement) => render(<MemoryRouter>{ui}</MemoryRouter>)

const schema = {
  type: 'object',
  properties: {
    risk_threshold: { type: 'integer', title: 'Risk threshold', minimum: 0, maximum: 100, default: 70 },
    courier: { type: 'string', title: 'Courier', enum: ['steadfast', 'pathao'], default: 'steadfast' },
  },
}

describe('<SettingsPanel>', () => {
  it('reviews the diff, then saves values with the reason', async () => {
    const user = userEvent.setup()
    const onSave = vi.fn().mockResolvedValue(undefined)
    render(<SettingsPanel schema={schema} value={{ risk_threshold: 70, courier: 'steadfast' }} scopeLabel="all tenants" onSave={onSave} />)

    const input = screen.getByLabelText(/Risk threshold/)
    await user.clear(input)
    await user.type(input, '85')
    await user.click(screen.getByRole('button', { name: 'Review changes' }))

    const dialog = await screen.findByRole('dialog', { name: /Save settings/ })
    expect(within(dialog).getByText('85')).toBeInTheDocument()
    await user.type(within(dialog).getByLabelText('Reason'), 'Eid rush')
    await user.click(within(dialog).getByRole('button', { name: 'Save settings' }))

    expect(onSave).toHaveBeenCalledOnce()
    const arg = onSave.mock.calls[0]?.[0]
    expect(arg.values).toEqual({ risk_threshold: 85, courier: 'steadfast' })
    expect(arg.reason).toBe('Eid rush')
    expect(arg.changes).toHaveLength(1)
  })

  it('puts server field errors back on the field', async () => {
    const user = userEvent.setup()
    const onSave = vi.fn().mockRejectedValue(
      new ProblemError({ type: 'about:blank', title: 'Invalid', status: 422, code: 'validation_failed', errors: [{ field: 'risk_threshold', code: 'too_high', message: 'Too risky for this plan' }] }),
    )
    render(<SettingsPanel schema={schema} value={{ risk_threshold: 70 }} scopeLabel="all tenants" onSave={onSave} />)
    const input = screen.getByLabelText(/Risk threshold/)
    await user.clear(input)
    await user.type(input, '90')
    await user.click(screen.getByRole('button', { name: 'Review changes' }))
    await user.click(await screen.findByRole('button', { name: 'Save settings' }))
    expect(await screen.findByText('Too risky for this plan')).toBeInTheDocument()
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })
})

describe('<KillSwitchPanel>', () => {
  it('needs a reason and the typed module id before engaging', async () => {
    const user = userEvent.setup()
    const onEngage = vi.fn().mockResolvedValue(undefined)
    renderR(<KillSwitchPanel moduleId="shield" moduleName="owlERP Shield" switches={[]} scopeLabel="all tenants" onEngage={onEngage} onRelease={vi.fn()} />)

    const engage = screen.getByRole('button', { name: 'Engage kill switch' })
    expect(engage).toBeDisabled()
    await user.type(screen.getByLabelText(/Reason/), 'Courier API failing')
    await user.click(engage)

    const dialog = await screen.findByRole('dialog')
    const confirm = within(dialog).getByRole('button', { name: 'Stop owlERP Shield' })
    expect(confirm).toBeDisabled()
    await user.type(within(dialog).getByLabelText(/to confirm/), 'shield')
    await user.click(confirm)
    expect(onEngage).toHaveBeenCalledWith({ reason: 'Courier API failing', tenant_id: null, incident_code: undefined, approved_by: undefined })
  })

  it('refuses to engage on a protected module', () => {
    renderR(<KillSwitchPanel moduleId="identity" moduleName="owletly Identity" switches={[]} protectedModule scopeLabel="all tenants" onEngage={vi.fn()} onRelease={vi.fn()} />)
    expect(screen.queryByRole('button', { name: 'Engage kill switch' })).not.toBeInTheDocument()
    expect(screen.getByText(/protected platform module/)).toBeInTheDocument()
  })

  it('links an existing incident in upper case', async () => {
    const user = userEvent.setup()
    const onEngage = vi.fn().mockResolvedValue({ id: 'k', module_id: 'shield', tenant_id: null, reason: 'x', engaged_by: 'me', engaged_at: '2026-11-27T00:00:00Z', incident_code: 'INC-0007' })
    renderR(<KillSwitchPanel moduleId="shield" moduleName="owlERP Shield" switches={[]} scopeLabel="all tenants" onEngage={onEngage} onRelease={vi.fn()} />)
    await user.type(screen.getByLabelText(/Reason/), 'Courier API failing')
    await user.type(screen.getByLabelText(/Existing incident/), 'inc-0007')
    await user.click(screen.getByRole('button', { name: 'Engage kill switch' }))
    const dialog = await screen.findByRole('dialog')
    await user.type(within(dialog).getByLabelText(/to confirm/), 'shield')
    await user.click(within(dialog).getByRole('button', { name: 'Stop owlERP Shield' }))
    expect(onEngage).toHaveBeenCalledWith(expect.objectContaining({ incident_code: 'INC-0007' }))
    expect(await screen.findByRole('link', { name: 'INC-0007' })).toHaveAttribute('href', '/incidents/INC-0007')
  })

  it('announces the draft incident and enforces the two-person rule for a global kill', async () => {
    const user = userEvent.setup()
    const onEngage = vi.fn().mockResolvedValue(undefined)
    renderR(
      <KillSwitchPanel
        moduleId="shield"
        moduleName="owlERP Shield"
        switches={[]}
        scopeLabel="all tenants"
        policy={{ autoIncident: true, severity: 'sev3', twoPersonRule: true }}
        onEngage={onEngage}
        onRelease={vi.fn()}
      />,
    )
    expect(screen.getByText(/opens a draft sev3 incident/)).toBeInTheDocument()
    await user.type(screen.getByLabelText(/Reason/), 'Courier API returning bad statuses')
    const engage = screen.getByRole('button', { name: 'Engage kill switch' })
    // Global kill with the rule on: needs an incident or a second operator.
    expect(engage).toBeDisabled()
    await user.type(screen.getByLabelText('Approved by'), 'second@owletly.local')
    expect(engage).toBeEnabled()
    await user.clear(screen.getByLabelText('Approved by'))
    await user.type(screen.getByLabelText('Existing incident'), 'inc-0007')
    expect(engage).toBeEnabled()
    expect(screen.getByText(/no new draft is opened/)).toBeInTheDocument()
  })

  it('shows the engaged switch with a release button', () => {
    renderR(
      <KillSwitchPanel
        moduleId="live"
        moduleName="owlLIVE Live selling"
        switches={[{ id: 'k', module_id: 'live', tenant_id: null, reason: 'Token expired', engaged_by: 'ops@owletly.local', engaged_at: '2026-11-18T02:40:00Z' }]}
        scopeLabel="all tenants"
        onEngage={vi.fn()}
        onRelease={vi.fn()}
      />,
    )
    expect(screen.getByText('Token expired')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Release kill switch' })).toBeEnabled()
  })
})

describe('<FlagsPanel>', () => {
  const flags: FlagState[] = [
    { key: 'shield.voice_ai', module: 'shield', description: 'Voice calls', default: false, global: true, tenant: null, effective: true },
    { key: 'shield.ratio', module: 'shield', description: 'Ratios', default: true, global: null, tenant: null, effective: true },
  ]

  it('toggles a flag and resets an override', async () => {
    const user = userEvent.setup()
    const onChange = vi.fn().mockResolvedValue(undefined)
    render(
      <ToastProvider>
        <FlagsPanel flags={flags} layer="global" scopeLabel="all tenants" onChange={onChange} />
      </ToastProvider>,
    )
    await user.click(screen.getByRole('switch', { name: 'shield.ratio' }))
    expect(onChange).toHaveBeenLastCalledWith('shield.ratio', false)
    expect(screen.getAllByRole('button', { name: 'Reset' })).toHaveLength(1)
    await user.click(screen.getByRole('button', { name: 'Reset' }))
    expect(onChange).toHaveBeenLastCalledWith('shield.voice_ai', null)
  })
})
