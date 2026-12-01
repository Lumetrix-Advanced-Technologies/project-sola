import { describe, expect, it, vi } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { SchemaForm, parseNumberInput } from './SchemaForm'
import type { JSONSchema } from './schema'

const schema: JSONSchema = {
  type: 'object',
  required: ['support_email', 'mode'],
  properties: {
    mode: {
      type: 'string',
      title: 'Integration mode',
      enum: ['simulator', 'live'],
      'x-enum-labels': { simulator: 'Simulator (no real calls)', live: 'Live providers' },
      default: 'simulator',
      'x-order': 1,
    },
    support_email: { type: 'string', format: 'email', description: 'Where courier disputes are sent.', 'x-order': 0 },
    max_retries: { type: 'integer', minimum: 0, maximum: 10, default: 3, 'x-unit': 'tries' },
    voice_confirm: { type: 'boolean', title: 'Confirm by voice call', description: 'Call the customer before dispatch.', default: false },
    districts: { type: 'array', title: 'Serviceable districts', items: { type: 'string' }, uniqueItems: true },
    api_key: { type: 'string', 'x-secret': true },
    channels: { type: 'array', items: { type: 'string', enum: ['messenger', 'instagram', 'whatsapp'] } },
    thresholds: {
      type: 'object',
      title: 'Risk thresholds',
      description: 'Scores are 0–100.',
      properties: { block_above: { type: 'integer', minimum: 0, maximum: 100, default: 80 } },
    },
  },
}

function setup(props: Partial<Parameters<typeof SchemaForm>[0]> = {}) {
  const onSubmit = vi.fn()
  const user = userEvent.setup()
  const utils = render(<SchemaForm schema={schema} onSubmit={onSubmit} {...props} />)
  return { user, onSubmit, ...utils }
}

describe('parseNumberInput', () => {
  it('accepts grouped and Bengali digits, rejects junk', () => {
    expect(parseNumberInput('1,234.5')).toBe(1234.5)
    expect(parseNumberInput('১২')).toBe(12)
    expect(parseNumberInput('-3')).toBe(-3)
    expect(parseNumberInput('.5')).toBe(0.5)
    expect(parseNumberInput('3x')).toBeNull()
    expect(parseNumberInput('')).toBeNull()
  })
})

describe('<SchemaForm>', () => {
  it('renders one control per schema type in x-order, with titles, help and defaults', () => {
    setup({ initialValue: { support_email: 'ops@dhakathreads.test' } })
    const email = screen.getByLabelText(/Support email/)
    expect(email).toHaveAttribute('type', 'email')
    expect(email).toHaveValue('ops@dhakathreads.test')
    expect(email).toHaveAccessibleDescription('Where courier disputes are sent.')

    const mode = screen.getByLabelText('Integration mode*') as HTMLSelectElement
    expect((within(mode).getByRole('option', { name: 'Simulator (no real calls)' }) as HTMLOptionElement).selected).toBe(true)
    // x-order puts the email first
    const labels = screen.getAllByText(/Support email|Integration mode/).map((n) => n.textContent)
    expect(labels[0]).toMatch(/Support email/)

    expect(screen.getByLabelText('Max retries')).toHaveValue('3')
    expect(screen.getByText('tries')).toBeInTheDocument()
    expect(screen.getByRole('switch', { name: 'Confirm by voice call' })).toHaveAttribute('aria-checked', 'false')
    expect(screen.getByLabelText('API key')).toHaveAttribute('type', 'password')
    expect(screen.getByRole('group', { name: /^Risk thresholds/ })).toBeInTheDocument()
    expect(screen.getByLabelText('Block above')).toHaveValue('80')
    expect(screen.getByRole('checkbox', { name: 'Whatsapp' })).not.toBeChecked()
  })

  it('validates on blur with plain-language messages', async () => {
    const { user } = setup()
    const email = screen.getByLabelText(/Support email/)
    await user.type(email, 'not-an-email')
    expect(screen.queryByText('Enter a valid email address')).not.toBeInTheDocument()
    await user.tab()
    expect(screen.getByText('Enter a valid email address')).toBeInTheDocument()
    expect(email).toHaveAttribute('aria-invalid', 'true')

    const retries = screen.getByLabelText('Max retries')
    await user.clear(retries)
    await user.type(retries, '12')
    await user.tab()
    expect(screen.getByText('Must be at most 10')).toBeInTheDocument()
    await user.clear(retries)
    await user.type(retries, '2x')
    await user.tab()
    expect(screen.getByText('Enter a number')).toBeInTheDocument()
  })

  it('blocks submit until valid, reveals every error and focuses the first invalid field', async () => {
    const { user, onSubmit } = setup({ requireChanges: false })
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    expect(onSubmit).not.toHaveBeenCalled()
    expect(screen.getByText('Required')).toBeInTheDocument()
    expect(screen.getByText('Fix 1 field to continue')).toBeInTheDocument()
    expect(screen.getByLabelText(/Support email/)).toHaveFocus()
  })

  it('submits the pruned value and the list of changes', async () => {
    const { user, onSubmit } = setup({ initialValue: { support_email: 'ops@dhakathreads.test', api_key: '' } })
    const save = screen.getByRole('button', { name: 'Save changes' })
    expect(save).toBeDisabled() // nothing changed yet

    await user.selectOptions(screen.getByLabelText('Integration mode*'), 'Live providers')
    await user.click(screen.getByRole('switch', { name: 'Confirm by voice call' }))
    await user.type(screen.getByLabelText('Serviceable districts'), 'Dhaka, Sylhet{Enter}')
    await user.click(screen.getByRole('checkbox', { name: 'Whatsapp' }))
    await user.click(screen.getByRole('checkbox', { name: 'Messenger' }))

    expect(save).toBeEnabled()
    await user.click(save)
    expect(onSubmit).toHaveBeenCalledTimes(1)
    const { value, changes } = onSubmit.mock.calls[0]![0] as { value: Record<string, unknown>; changes: { path: string }[] }
    expect(value).toEqual({
      support_email: 'ops@dhakathreads.test',
      mode: 'live',
      max_retries: 3,
      voice_confirm: true,
      districts: ['Dhaka', 'Sylhet'],
      channels: ['messenger', 'whatsapp'], // schema option order, not click order
      thresholds: { block_above: 80 },
    })
    expect(changes.map((c) => c.path)).toEqual(['/mode', '/voice_confirm', '/districts', '/channels'])
  })

  it('shows a before/after diff of unsaved changes and discards them', async () => {
    const { user } = setup({ initialValue: { support_email: 'ops@dhakathreads.test', max_retries: 3 } })
    const retries = screen.getByLabelText('Max retries')
    await user.clear(retries)
    await user.type(retries, '5')
    const diff = screen.getByRole('region', { name: 'Unsaved changes' })
    expect(within(diff).getByText('1 unsaved change')).toBeInTheDocument()
    const row = within(diff).getByRole('row', { name: /Max retries/ })
    expect(within(row).getByText('3')).toBeInTheDocument()
    expect(within(row).getByText('5')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Discard' }))
    expect(screen.queryByRole('region', { name: 'Unsaved changes' })).not.toBeInTheDocument()
    expect(screen.getByLabelText('Max retries')).toHaveValue('3')
  })

  it('masks secrets in the diff', async () => {
    const { user } = setup({ initialValue: { support_email: 'a@b.co' } })
    await user.type(screen.getByLabelText('API key'), 'sk_test_fake')
    const diff = screen.getByRole('region', { name: 'Unsaved changes' })
    expect(within(diff).queryByText('sk_test_fake')).not.toBeInTheDocument()
    expect(within(diff).getByText('••••••')).toBeInTheDocument()
  })

  it('tag input: comma/Enter adds, Backspace removes, duplicates are flagged', async () => {
    const { user } = setup()
    const input = screen.getByLabelText('Serviceable districts')
    await user.type(input, 'Dhaka{Enter}Khulna,')
    expect(screen.getByRole('button', { name: 'Remove Dhaka' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Remove Khulna' })).toBeInTheDocument()
    await user.type(input, '{Backspace}')
    expect(screen.queryByRole('button', { name: 'Remove Khulna' })).not.toBeInTheDocument()
    await user.type(input, 'Dhaka{Enter}')
    expect(screen.getByText('Remove the duplicate “Dhaka”')).toBeInTheDocument()
    await user.click(screen.getAllByRole('button', { name: 'Remove Dhaka' })[1]!)
    expect(screen.queryByText('Remove the duplicate “Dhaka”')).not.toBeInTheDocument()
  })

  it('offers "Use default" when a value differs from the default', async () => {
    const { user } = setup({ initialValue: { max_retries: 7 } })
    expect(screen.getByLabelText('Max retries')).toHaveValue('7')
    await user.click(screen.getAllByRole('button', { name: 'Use default' })[0]!)
    expect(screen.getByLabelText('Max retries')).toHaveValue('3')
  })

  it('maps server field errors onto fields and clears them on edit', async () => {
    const { user } = setup({
      initialValue: { support_email: 'ops@dhakathreads.test' },
      serverErrors: [
        { field: 'thresholds.block_above', message: 'must be <= voice threshold', code: 'schema_maximum' },
        { field: '$', message: 'Settings are locked during an incident' },
      ],
    })
    expect(screen.getByText('must be <= voice threshold')).toBeInTheDocument()
    expect(screen.getByText('Settings are locked during an incident')).toBeInTheDocument()
    const block = screen.getByLabelText('Block above')
    await user.clear(block)
    await user.type(block, '60')
    expect(screen.queryByText('must be <= voice threshold')).not.toBeInTheDocument()
  })

  it('read-only renders disabled controls and no footer', () => {
    setup({ readOnly: true, initialValue: { support_email: 'a@b.co' } })
    expect(screen.getByLabelText(/Support email/)).toBeDisabled()
    expect(screen.getByRole('switch', { name: 'Confirm by voice call' })).toBeDisabled()
    expect(screen.queryByRole('button', { name: 'Save changes' })).not.toBeInTheDocument()
  })

  it('action inputs: requireChanges=false submits defaults straight away', async () => {
    const onSubmit = vi.fn()
    const user = userEvent.setup()
    render(
      <SchemaForm
        schema={{ type: 'object', properties: { days: { type: 'integer', default: 7, minimum: 1 } } }}
        onSubmit={onSubmit}
        requireChanges={false}
        showDiff={false}
        submitLabel="Run backfill"
      />,
    )
    await user.click(screen.getByRole('button', { name: 'Run backfill' }))
    expect(onSubmit).toHaveBeenCalledWith({ value: { days: 7 }, changes: [] })
  })

  it('notifies onChange with the current value', async () => {
    const onChange = vi.fn()
    const user = userEvent.setup()
    render(<SchemaForm schema={{ type: 'object', properties: { name: { type: 'string' } } }} onChange={onChange} />)
    await user.type(screen.getByLabelText('Name'), 'ab')
    expect(onChange).toHaveBeenLastCalledWith({ name: 'ab' }, [{ path: '/name', before: undefined, after: 'ab', kind: 'added' }])
  })
})
