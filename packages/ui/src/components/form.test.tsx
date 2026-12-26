import { describe, expect, it } from 'vitest'
import { render, screen } from '@testing-library/react'
import { Input, Textarea } from './form'

const classes = (el: HTMLElement) => el.className.split(/\s+/)

describe('<Input> and <Textarea> widths', () => {
  it('fill their row by default', () => {
    render(<Input aria-label="plain" />)
    expect(classes(screen.getByRole('textbox', { name: 'plain' }))).toContain('w-full')
  })

  it("take the caller's width instead of their own w-full (BUG-1332: a w-16 quantity field filled the row)", () => {
    render(
      <>
        <Input aria-label="qty" className="w-16 text-right" />
        <Input aria-label="responsive" className="text-right sm:w-40" />
        <Input aria-label="arbitrary" className="w-[7ch]" />
        <Textarea aria-label="note" className="w-64" />
      </>,
    )
    for (const name of ['qty', 'responsive', 'arbitrary', 'note']) {
      const cls = classes(screen.getByRole('textbox', { name }))
      expect(cls, name).not.toContain('w-full')
      expect(cls, name).toContain('min-w-0')
    }
    expect(classes(screen.getByRole('textbox', { name: 'qty' }))).toContain('w-16')
  })

  it('keep w-full for a className that only mentions a width-like word', () => {
    render(<Input aria-label="other" className="max-w-xs tw-gap" />)
    expect(classes(screen.getByRole('textbox', { name: 'other' }))).toContain('w-full')
  })
})
