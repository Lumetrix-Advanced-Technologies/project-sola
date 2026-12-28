import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import { ProblemError, type Problem } from '@owletly/sdk'
import { fieldError, fieldLabel, isNotFound, problemNotice, sentence } from './problem'

const problem = (p: Partial<Problem> = {}) => new ProblemError({ type: 'about:blank', title: 'Unprocessable', status: 422, code: 'validation_failed', ...p })
const invalid = problem({
  detail: 'some fields are invalid',
  errors: [
    { field: 'lines[0].qty', code: 'invalid', message: 'qty must be > 0' },
    { field: 'name', code: 'required', message: 'name is required' },
    { field: 'name', code: 'too_long', message: 'second message for name' },
  ],
})
const message = (e: unknown) => (e instanceof ProblemError ? 'Some fields need a fix.' : String(e))

describe('the problem kit', () => {
  it('words fields and server fragments as sentences', () => {
    expect(sentence('must be ≥ 0')).toBe('Must be ≥ 0')
    expect(sentence('')).toBe('')
    expect(sentence(undefined)).toBeUndefined()
    expect(fieldLabel('shipping_address.district')).toBe('Shipping address district')
    expect(fieldLabel('featured[0].code')).toBe('Featured 0 code')
  })

  it('finds a field error by its exact path first, then under a parent path, as a sentence', () => {
    expect(fieldError(invalid, 'name')).toBe('Name is required')
    expect(fieldError(invalid, 'nope', 'lines')).toBe('Qty must be > 0')
    expect(fieldError(invalid, 'lines', 'name')).toBe('Name is required')
    expect(fieldError(invalid, 'line')).toBeUndefined()
    expect(fieldError(new Error('boom'), 'name')).toBeUndefined()
  })

  it('knows a 404', () => {
    expect(isNotFound(problem({ status: 404, code: 'not_found' }))).toBe(true)
    expect(isNotFound(invalid)).toBe(false)
    expect(isNotFound(new Error('boom'))).toBe(false)
  })

  it('lists the field errors under their labels, then the status and code, and retries', () => {
    const Notice = problemNotice({ message })
    const retry = vi.fn()
    render(<Notice error={invalid} title="Could not save" onRetry={retry} />)
    expect(screen.getByRole('alert')).toHaveTextContent('Could not save')
    expect(screen.getByText('Some fields need a fix.')).toBeInTheDocument()
    expect(screen.getByText('Lines 0 qty')).toBeInTheDocument()
    expect(screen.getAllByRole('listitem').map((li) => li.textContent)).toEqual(['Lines 0 qty: qty must be > 0', 'Name: name is required', 'Name: second message for name'])
    // the detail is quoted only when no field errors say more
    expect(screen.getByText('HTTP 422, validation_failed')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(retry).toHaveBeenCalledOnce()
  })

  it('leaves out the fields shown on their inputs, and the whole box when every error is one of them', () => {
    const Notice = problemNotice({ message })
    const { rerender } = render(<Notice error={invalid} handledFields={['lines']} />)
    expect(screen.getAllByRole('listitem').map((li) => li.textContent)).toEqual(['Name: name is required', 'Name: second message for name'])
    rerender(<Notice error={invalid} handledFields={['lines', 'name']} />)
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('quotes the server detail when it says more than the sentence, never twice', () => {
    const Notice = problemNotice({ message: (e) => (e instanceof ProblemError ? sentence(e.detail ?? '') : '') })
    const { rerender } = render(<Notice error={problem({ status: 409, code: 'conflict', detail: 'already taken' })} />)
    expect(screen.getByText('HTTP 409, conflict')).toBeInTheDocument()
    const Words = problemNotice({ message: () => 'Someone else took it.' })
    rerender(<Words error={problem({ status: 409, code: 'conflict', detail: 'already taken' })} />)
    expect(screen.getByText('HTTP 409, conflict: already taken')).toBeInTheDocument()
    const Quiet = problemNotice({ message: () => 'Someone else took it.', detail: false })
    rerender(<Quiet error={problem({ status: 409, code: 'conflict', detail: 'already taken' })} />)
    expect(screen.getByText('HTTP 409, conflict')).toBeInTheDocument()
  })

  it('words each field its module’s way: no label, its own text, no list, or extra lines', () => {
    const Bare = problemNotice({ message, label: null, text: (e) => sentence(e.message) })
    const { rerender } = render(<Bare error={invalid} />)
    expect(screen.getAllByRole('listitem').map((li) => li.textContent)).toEqual(['Qty must be > 0', 'Name is required', 'Second message for name'])
    const None = problemNotice({ message, fields: false })
    rerender(<None error={invalid} />)
    expect(screen.queryByRole('listitem')).toBeNull()
    const Extra = problemNotice({ message, fields: false, extra: (p) => <p>extra for {p.code}</p> })
    rerender(<Extra error={invalid} compact />)
    expect(screen.getByText('extra for validation_failed')).toBeInTheDocument()
    // compact leaves out the status line
    expect(screen.queryByText(/HTTP 422/)).toBeNull()
  })

  it('says a network failure and any other error plainly', () => {
    const Notice = problemNotice({ message })
    const { rerender } = render(<Notice error={ProblemError.network('network_error', 'offline')} />)
    expect(screen.getByText('No response, network_error: offline')).toBeInTheDocument()
    rerender(<Notice error={new Error('boom')} />)
    expect(screen.getByRole('alert')).toHaveTextContent('Error: boom')
  })

  it('a cross-origin API that did not answer shows the SDK sentence instead of the module’s plain "check the connection" (WEB-10)', () => {
    const Notice = problemNotice({ message: (e) => (e instanceof ProblemError && e.isNetwork ? 'Could not reach Owletly. Check the connection.' : 'x') })
    const err = ProblemError.network('api_unreachable_cross_origin', 'Could not reach the server at api.example.com. Check your connection; if it works, this site may not be allowed to call that server.')
    render(<Notice error={err} />)
    expect(screen.getByRole('alert')).toHaveTextContent('Could not reach the server at api.example.com. Check your connection; if it works')
    expect(screen.getByRole('alert')).not.toHaveTextContent('Could not reach Owletly')
    expect(screen.getByText('No response, api_unreachable_cross_origin')).toBeInTheDocument()
  })
})
