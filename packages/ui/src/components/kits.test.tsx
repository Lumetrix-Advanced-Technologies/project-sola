import { describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { FormDialog } from './Dialog'
import { SectionCard } from './Card'
import { TextField } from './form'

// The R3 page kits (kb/architecture/compaction.md §16): what each call site relied on before it moved onto them.
describe('<FormDialog>', () => {
  it.each([
    ['form', true, 1],
    ['detached', 'detached', 1],
    ['plain body', false, 0],
  ] as const)('%s: the button submits; Enter in a field submits %i times', async (_, form, onEnter) => {
    const user = userEvent.setup()
    const onSubmit = vi.fn()
    render(
      <FormDialog onClose={() => {}} title="Add" submitLabel="Save" onSubmit={onSubmit} form={form}>
        <TextField label="Name" />
      </FormDialog>,
    )
    await user.type(screen.getByLabelText('Name'), 'x{Enter}')
    expect(onSubmit).toHaveBeenCalledTimes(onEnter)
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(onSubmit).toHaveBeenCalledTimes(onEnter + 1)
  })

  it('locks Cancel while pending unless told not to; Cancel runs onCancel before onClose', async () => {
    const onClose = vi.fn()
    const onCancel = vi.fn()
    const { rerender } = render(<FormDialog onClose={onClose} title="Add" submitLabel="Save" pending onSubmit={() => {}} />)
    expect(screen.getByRole('button', { name: 'Cancel' })).toBeDisabled()
    rerender(<FormDialog onClose={onClose} onCancel={onCancel} lockCancel={false} cancelLabel="Keep it" title="Add" submitLabel="Save" pending onSubmit={() => {}} />)
    await userEvent.click(screen.getByRole('button', { name: 'Keep it' }))
    expect(onCancel).toHaveBeenCalledTimes(1)
    expect(onClose).not.toHaveBeenCalled()
  })
})

it('<TextField> is a Field around its Input: the label, the error and required reach the control; disabled is the control’s', () => {
  render(<TextField label="Code" error="Too short." required disabled fieldClassName="field" className="font-mono" defaultValue="A" />)
  const input = screen.getByLabelText(/Code/)
  expect(input).toBeRequired()
  expect(input).toBeDisabled()
  expect(screen.getByText('Code')).not.toHaveClass('opacity-60')
  expect(input).toHaveAttribute('aria-invalid', 'true')
  expect(input).toHaveClass('font-mono')
  expect(input.closest('.field')).not.toBeNull()
  expect(screen.getByRole('alert')).toHaveTextContent('Too short.')
})

it('<SectionCard> draws its header only when it has one', () => {
  const { rerender } = render(<SectionCard title="Stock" description="By warehouse" bodyClassName="body">rows</SectionCard>)
  expect(screen.getByRole('heading', { name: 'Stock' })).toBeInTheDocument()
  expect(screen.getByText('rows')).toHaveClass('body')
  rerender(<SectionCard>rows</SectionCard>)
  expect(screen.queryByRole('heading')).toBeNull()
})
