import { describe, expect, it } from 'vitest'
import { render, screen } from '@testing-library/react'
import { Field } from '../components/form'
import { TagInput } from './TagInput'

describe('<TagInput> states', () => {
  // BUG-0271: the focus cue was a faint accent ring (about 1.4:1); and since cn() does not merge classes, the invalid
  // `border-down` sat next to `border-line-strong`, which comes later in the CSS, so an invalid list never turned red.
  it('carries exactly one border colour per state, with a focus cue in the focus colour', () => {
    const { container, rerender } = render(<TagInput value={['a']} onChange={() => {}} />)
    const box = container.firstElementChild!
    expect(box).toHaveClass('border-line-strong', 'focus-within:border-focus')
    expect(box).not.toHaveClass('border-down')
    expect(box.className).not.toMatch(/ring-accent/)

    rerender(<TagInput value={['a']} onChange={() => {}} aria-invalid />)
    expect(box).toHaveClass('border-down', 'focus-within:ring-2', 'focus-within:ring-down')
    expect(box).not.toHaveClass('border-line-strong')
    expect(box).not.toHaveClass('focus-within:border-focus')
    expect(screen.getByRole('button', { name: 'Remove a' })).toHaveClass('focus-visible:ring-focus')
  })

  it('takes the invalid state from its Field', () => {
    const { container } = render(
      <Field label="Tags" error="Add at least one">
        <TagInput value={[]} onChange={() => {}} />
      </Field>,
    )
    expect(screen.getByRole('textbox')).toHaveAttribute('aria-invalid', 'true')
    expect(container.querySelector('.border-down')).not.toBeNull()
    expect(container.querySelector('.border-line-strong')).toBeNull()
  })
})
