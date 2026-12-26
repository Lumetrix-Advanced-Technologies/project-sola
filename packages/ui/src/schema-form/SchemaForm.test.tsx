import { describe, expect, it, vi } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { SchemaForm } from './SchemaForm'
import { parseNumberInput } from './SchemaNodes'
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
    const { user } = setup({ initialValue: { support_email: 'a@b.example' } })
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
    // an edit changes the whole document, so the document's own error clears too and never holds the save for good
    // (BUG-0455); the server says it again on the next save if it still applies
    expect(screen.queryByText('Settings are locked during an incident')).not.toBeInTheDocument()
  })

  it('read-only renders disabled controls and no footer', () => {
    setup({ readOnly: true, initialValue: { support_email: 'a@b.example' } })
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

/** The shape of billing.plans (core billing settings.go, the Plans field and Plan type), trimmed. */
const plansSchema: JSONSchema = {
  type: 'object',
  properties: {
    plans: {
      type: 'array',
      minItems: 1,
      maxItems: 3,
      description: 'The plan catalog.',
      items: {
        type: 'object',
        additionalProperties: false,
        required: ['code', 'name', 'prices'],
        properties: {
          code: { type: 'string', pattern: '^[a-z][a-z0-9_]{1,30}$' },
          name: { type: 'string', minLength: 1 },
          prices: {
            type: 'object',
            minProperties: 1,
            propertyNames: { pattern: '^[A-Z]{3}$' },
            description: 'Price per billing currency.',
            additionalProperties: {
              type: 'object',
              additionalProperties: false,
              required: ['amount_minor'],
              properties: { amount_minor: { type: 'integer', minimum: 0 }, interval: { type: 'string', enum: ['month', 'year'] } },
            },
          },
          entitlements: {
            type: 'object',
            properties: { limits: { type: 'object', additionalProperties: { type: 'integer', minimum: 0 } } },
          },
        },
      },
    },
  },
}
const plansValue = {
  plans: [
    { code: 'free', name: 'Free', prices: { BDT: { amount_minor: 0 } } },
    { code: 'growth', name: 'Growth', prices: { BDT: { amount_minor: 150000, interval: 'month' } }, entitlements: { limits: { orders: 500 } } },
  ],
}

// BUG-0455: billing.plans (a list of objects holding per-currency price maps) was one raw JSON textarea, with no
// client-side checks inside it, a whole-array diff and deep server errors folded onto the list without their path
describe('<SchemaForm> lists of objects and maps', () => {
  const plan = (n: RegExp) => screen.getByRole('group', { name: n })
  const price = (planName: RegExp, currency: string) => within(within(plan(planName)).getByRole('group', { name: currency })).getByLabelText('Amount minor*')

  it('edits an array of objects with a fieldset per item and a key/value map, and shows a deep server error on its own field', async () => {
    const user = userEvent.setup()
    const onSubmit = vi.fn()
    render(
      <SchemaForm
        schema={plansSchema}
        initialValue={plansValue}
        onSubmit={onSubmit}
        serverErrors={[{ field: 'plans.1.prices.BDT.amount_minor', message: 'minimum: got -5, want 0' }]}
      />,
    )
    expect(screen.queryByText('Edited as JSON.')).not.toBeInTheDocument()
    expect(screen.queryByRole('textbox', { name: /^Plans/ })).not.toBeInTheDocument()
    expect(plan(/^Item 1: Free/)).toBeInTheDocument()
    expect(price(/^Item 1: Free/, 'BDT')).toHaveValue('0')

    // the server's deep error sits on plan 2's BDT amount, not on the list
    const growthBdt = price(/^Item 2: Growth/, 'BDT')
    expect(growthBdt).toHaveValue('150000')
    expect(growthBdt).toHaveAttribute('aria-invalid', 'true')
    expect(growthBdt).toHaveAccessibleDescription(/^minimum: got -5, want 0/)
    expect(within(plan(/^Item 2: Growth/)).getByLabelText('orders')).toHaveValue('500')

    // client-side validation reaches inside the map
    const freeBdt = price(/^Item 1: Free/, 'BDT')
    await user.clear(freeBdt)
    await user.type(freeBdt, '-5')
    await user.tab()
    expect(freeBdt).toHaveAccessibleDescription(/^Must be at least 0/)
    await user.clear(freeBdt)
    await user.type(freeBdt, '100')

    // the diff names the plan and currency, not the whole catalogue before and after
    const diff = screen.getByRole('region', { name: 'Unsaved changes' })
    expect(within(diff).getByText('1 unsaved change')).toBeInTheDocument()
    expect(within(diff).getByRole('row', { name: /Plans › #1 › Prices › BDT › Amount minor/ })).toBeInTheDocument()

    // a currency is added by key, checked against propertyNames
    const growth = plan(/^Item 2: Growth/)
    const key = within(within(growth).getByRole('group', { name: /^Prices/ })).getByLabelText('Add to Prices')
    await user.type(key, 'aud{Enter}')
    expect(within(growth).getByText('Key “aud”: doesn\'t match the expected format')).toBeInTheDocument()
    await user.clear(key)
    await user.type(key, 'AUD{Enter}')
    const aud = price(/^Item 2: Growth/, 'AUD')
    await user.type(aud, '2500')

    // the server's error holds the save until its field is edited
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    expect(onSubmit).not.toHaveBeenCalled()
    await user.clear(growthBdt)
    await user.type(growthBdt, '160000')
    expect(growthBdt).not.toHaveAttribute('aria-invalid', 'true')
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    expect(onSubmit).toHaveBeenCalledTimes(1)
    const { value } = onSubmit.mock.calls[0]![0] as { value: typeof plansValue }
    expect(value.plans[0]!.prices.BDT).toEqual({ amount_minor: 100 })
    expect(value.plans[1]!.prices).toEqual({ BDT: { amount_minor: 160000, interval: 'month' }, AUD: { amount_minor: 2500 } })
  })

  it('adds and removes items within minItems / maxItems, and map entries within minProperties', async () => {
    const user = userEvent.setup()
    render(<SchemaForm schema={plansSchema} initialValue={plansValue} />)
    await user.click(screen.getByRole('button', { name: 'Add item' }))
    expect(plan(/^Item 3$/)).toBeInTheDocument()
    // maxItems 3: no more
    expect(screen.queryByRole('button', { name: 'Add item' })).not.toBeInTheDocument()
    await user.type(within(plan(/^Item 3$/)).getByLabelText('Name*'), 'Pro')
    expect(plan(/^Item 3: Pro/)).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Remove Item 1: Free' }))
    await user.click(screen.getByRole('button', { name: 'Remove Item 1: Growth' }))
    // minItems 1: the last plan cannot be removed
    expect(plan(/^Item 1: Pro/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /^Remove Item/ })).not.toBeInTheDocument()

    // a cleared amount keeps its currency row (no value yet), and Remove deletes the key
    render(<SchemaForm schema={plansSchema} initialValue={{ plans: [{ code: 'x1', name: 'X', prices: { BDT: { amount_minor: 1 }, USD: { amount_minor: 2 } } }] }} />)
    const x = screen.getByRole('group', { name: /^Item 1: X/ })
    const usd = within(within(x).getByRole('group', { name: 'USD' })).getByLabelText('Amount minor*')
    await user.clear(usd)
    expect(within(x).getByRole('group', { name: 'USD' })).toBeInTheDocument()
    await user.click(within(x).getByRole('button', { name: 'Remove USD' }))
    expect(within(x).queryByRole('group', { name: 'USD' })).not.toBeInTheDocument()
    // minProperties 1: BDT stays
    expect(within(x).queryByRole('button', { name: 'Remove BDT' })).not.toBeInTheDocument()
  })

  // BUG-0455: items are addressed by position, so a removal above an item must not leave its server error on whichever
  // item moved into that position
  it('keeps a server error on its item when a plan is added after it', async () => {
    const user = userEvent.setup()
    const onSubmit = vi.fn()
    render(
      <SchemaForm
        schema={plansSchema}
        initialValue={plansValue}
        onSubmit={onSubmit}
        serverErrors={[{ field: 'plans.1.prices.BDT.amount_minor', message: 'minimum: got -5, want 0' }]}
      />,
    )
    await user.click(screen.getByRole('button', { name: 'Add item' }))
    expect(price(/^Item 2: Growth/, 'BDT')).toHaveAccessibleDescription(/^minimum: got -5, want 0/)
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    expect(onSubmit).not.toHaveBeenCalled()
  })

  it("drops a list item's server error once a removal shifts the items after it", async () => {
    const user = userEvent.setup()
    const pro = { code: 'pro', name: 'Pro', prices: { BDT: { amount_minor: 990000 } } }
    render(
      <SchemaForm
        schema={plansSchema}
        initialValue={{ plans: [...plansValue.plans, pro] }}
        serverErrors={[{ field: 'plans.1.prices.BDT.amount_minor', message: 'minimum: got -5, want 0' }]}
      />,
    )
    expect(price(/^Item 2: Growth/, 'BDT')).toHaveAttribute('aria-invalid', 'true')
    await user.click(screen.getByRole('button', { name: 'Remove Item 1: Free' }))
    // Pro is the second plan now: the error the server gave Growth must not land on it
    expect(price(/^Item 2: Pro/, 'BDT')).not.toHaveAttribute('aria-invalid', 'true')
    expect(price(/^Item 1: Growth/, 'BDT')).not.toHaveAttribute('aria-invalid', 'true')
    expect(screen.queryByText(/minimum: got -5, want 0/)).not.toBeInTheDocument()
  })

  // BUG-0455 (review): cleared was checked on the field an error was shown on, which moves with the value; removing the
  // currency or meter the server complained about re-folded its error onto the map, where nothing cleared it, and the
  // form could not be saved short of Reset
  it('drops the server error of a removed currency or meter instead of moving it onto the map', async () => {
    const user = userEvent.setup()
    const onSubmit = vi.fn()
    const growth = { ...plansValue.plans[1]!, prices: { BDT: { amount_minor: 150000 }, USD: { amount_minor: 1500 } }, entitlements: { limits: { orders: 500, seats: 3 } } }
    render(
      <SchemaForm
        schema={plansSchema}
        initialValue={{ plans: [plansValue.plans[0]!, growth] }}
        onSubmit={onSubmit}
        serverErrors={[
          { field: 'plans.1.prices.USD.amount_minor', message: 'minimum: got -5, want 0' },
          { field: 'plans.1.entitlements.limits.seats', message: 'unknown meter' },
        ]}
      />,
    )
    const g = plan(/^Item 2: Growth/)
    expect(price(/^Item 2: Growth/, 'USD')).toHaveAccessibleDescription(/^minimum: got -5, want 0/)
    expect(within(g).getByLabelText('seats')).toHaveAccessibleDescription(/^unknown meter/)

    await user.click(within(g).getByRole('button', { name: 'Remove USD' }))
    await user.click(within(g).getByRole('button', { name: 'Remove seats' }))
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    expect(screen.queryByText(/minimum: got -5, want 0|unknown meter/)).not.toBeInTheDocument()
    // the other entries are untouched, and nothing holds the save
    expect(price(/^Item 2: Growth/, 'BDT')).not.toHaveAttribute('aria-invalid', 'true')
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    expect(onSubmit).toHaveBeenCalledTimes(1)
    const { value } = onSubmit.mock.calls[0]![0] as { value: { plans: (typeof growth)[] } }
    expect(value.plans[1]!.prices).toEqual({ BDT: { amount_minor: 150000 } })
    expect(value.plans[1]!.entitlements).toEqual({ limits: { orders: 500 } })
  })

  // BUG-0455 (review): the JSON control set a whole map or list, which cleared its own server error; the structured
  // editors set one entry or field, so an error on the map or item itself could never be cleared
  it("clears a map's or an item's own server error once something inside it is set, and focuses the item on submit", async () => {
    const user = userEvent.setup()
    const onSubmit = vi.fn()
    const fxSchema: JSONSchema = {
      type: 'object',
      properties: {
        fx_rates: { type: 'object', title: 'FX rates', additionalProperties: { type: 'number', minimum: 0 } },
        plans: plansSchema.properties!.plans!,
      },
    }
    render(
      <SchemaForm
        schema={fxSchema}
        initialValue={{ fx_rates: { USD: 120 }, plans: plansValue.plans }}
        onSubmit={onSubmit}
        serverErrors={[
          { field: 'fx_rates', message: 'a rate for AUD is required' },
          { field: 'plans.1', message: 'plan code already used' },
        ]}
      />,
    )
    const fx = screen.getByRole('group', { name: /^FX rates/ })
    expect(fx).toHaveAccessibleDescription('a rate for AUD is required')
    expect(plan(/^Item 2: Growth/)).toHaveAccessibleDescription('plan code already used')

    // the map's error goes once a rate is added; the item's stays until the item is edited, and holds the save
    await user.type(within(fx).getByLabelText('Add to FX rates'), 'AUD{Enter}')
    await user.type(within(fx).getByLabelText('AUD'), '80')
    expect(screen.queryByText('a rate for AUD is required')).not.toBeInTheDocument()
    expect(within(fx).getByLabelText('USD')).not.toHaveAttribute('aria-invalid', 'true')
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    expect(onSubmit).not.toHaveBeenCalled()
    const code = within(plan(/^Item 2: Growth/)).getByLabelText('Code*')
    expect(code).toHaveFocus()

    await user.clear(code)
    await user.type(code, 'growth_v2')
    expect(screen.queryByText('plan code already used')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    expect(onSubmit).toHaveBeenCalledTimes(1)
    const { value } = onSubmit.mock.calls[0]![0] as { value: { fx_rates: Record<string, number>; plans: { code: string }[] } }
    expect(value.fx_rates).toEqual({ USD: 120, AUD: 80 })
    expect(value.plans[1]!.code).toBe('growth_v2')
  })

  it('a read-only list (ops: a global-only setting on a workspace) disables every field inside it', () => {
    const readOnly: JSONSchema = { ...plansSchema, properties: { plans: { ...plansSchema.properties!.plans!, readOnly: true } } }
    render(<SchemaForm schema={readOnly} initialValue={plansValue} />)
    expect(price(/^Item 2: Growth/, 'BDT')).toBeDisabled()
    expect(within(plan(/^Item 2: Growth/)).getByLabelText('Name*')).toBeDisabled()
    expect(within(plan(/^Item 2: Growth/)).getByLabelText('orders')).toBeDisabled()
    expect(screen.queryByRole('button', { name: /^Remove|^Add/ })).not.toBeInTheDocument()
    expect(screen.queryByLabelText('Add to Prices')).not.toBeInTheDocument()
  })
})
