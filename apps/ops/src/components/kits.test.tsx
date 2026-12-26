import { expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { TitledSection } from './QueryState'
import { UnsavedBar } from '../pages/pricing/ApprovalParts'

// ops' R3 kits (kb/architecture/compaction.md §16).
it('TitledSection is labelled by its title and keeps its anchor', () => {
  render(
    <TitledSection id="tax-h" anchor="tax" title="Tax" description="Per regime.">
      <p>rows</p>
    </TitledSection>,
  )
  const section = screen.getByRole('region', { name: 'Tax' })
  expect(section).toHaveAttribute('id', 'tax')
  expect(section).toHaveTextContent('Per regime.')
})

it('UnsavedBar counts the changes, says when they cannot be saved, and saves or discards', async () => {
  const onSave = vi.fn()
  const onDiscard = vi.fn()
  const props = { invalid: false, approved: true, noun: 'price', approvedNote: 'Saving makes it a proposal.', saveLabel: 'Save prices…', canWrite: true, onDiscard, onSave }
  const { rerender, container } = render(<UnsavedBar count={0} {...props} />)
  expect(container).toBeEmptyDOMElement()
  rerender(<UnsavedBar count={2} {...props} />)
  expect(screen.getByText(/2 prices changed, not saved\./)).toHaveTextContent('Saving makes it a proposal.')
  await userEvent.click(screen.getByRole('button', { name: 'Save prices…' }))
  await userEvent.click(screen.getByRole('button', { name: 'Discard' }))
  expect([onSave.mock.calls.length, onDiscard.mock.calls.length]).toEqual([1, 1])
  rerender(<UnsavedBar count={1} {...props} invalid />)
  expect(screen.getByText('Fix the marked prices to save.')).toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Save prices…' })).toBeDisabled()
})
