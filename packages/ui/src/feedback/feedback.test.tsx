import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { FeedbackButton } from './FeedbackButton'
import { buildReport, feedbackSender, isUnavailableStatus, pageOf, reportMailto, reportText, screenshotProblem, toNotifyFeedback, type FeedbackOutcome, type FeedbackReport, type FeedbackTransport } from './feedback'

// jsdom has no <dialog> modality (see components/Dialog.test.tsx)
const proto = HTMLDialogElement.prototype as unknown as { showModal?: () => void; close?: () => void }
beforeEach(() => {
  proto.showModal = function (this: HTMLDialogElement) {
    this.setAttribute('open', '')
  }
  proto.close = function (this: HTMLDialogElement) {
    this.removeAttribute('open')
  }
})
afterEach(() => {
  delete proto.showModal
  delete proto.close
  window.history.replaceState(null, '', '/')
})

const env = { location: { pathname: '/orders/01a2' }, innerWidth: 375, innerHeight: 812, navigator: { userAgent: 'UA', language: 'bn-BD' } }

describe('a feedback report', () => {
  it('names the page by its path only: a query or fragment can hold a customer’s name or phone (A-09)', () => {
    expect(pageOf({ pathname: '/crm/contacts' })).toBe('/crm/contacts')
    const r = buildReport({ message: '  stuck on loading  ', severity: 'blocker', screenshot: null }, { app: 'console', build: '', workspaceId: 'w1' }, env)
    expect(r).toEqual({
      message: 'stuck on loading',
      severity: 'blocker',
      app: 'console',
      page: '/orders/01a2',
      build: 'dev',
      workspace_id: 'w1',
      viewport: '375x812',
      user_agent: 'UA',
      language: 'bn-BD',
      screenshot: null,
    })
  })

  it('reads as text for the group and as an email to the support mailbox', () => {
    const r = buildReport({ message: 'x'.repeat(3000), severity: 'idea', screenshot: { name: 'a.png', content_type: 'image/png', data_base64: 'AA==' } }, { app: 'ops', build: 'v0.7.0' }, env)
    const text = reportText(r)
    expect(text).toMatch(/^Owletly feedback \(Idea or question\)\n\nx+/)
    expect(text).toContain('App: ops · page /orders/01a2')
    expect(text).toContain('Build: v0.7.0')
    expect(text).toContain('Screenshot: a.png (attach it to this email)')
    const mail = reportMailto(r, 'support@owletly.com')
    expect(mail).toMatch(/^mailto:support@owletly\.com\?subject=Owletly%20feedback%3A%20Idea%20or%20question%20\(ops%20%2Forders%2F01a2\)&body=/)
    expect(decodeURIComponent(mail.slice(mail.indexOf('body=') + 5))).toContain('App: ops · page /orders/01a2') // the context survives a long message
    expect(mail.length).toBeLessThan(2600)
  })

  it('treats a missing endpoint as "not open yet" and refuses files that are not images', () => {
    expect([404, 405, 501].every(isUnavailableStatus)).toBe(true)
    expect([400, 401, 403, 413, 500, 503].some(isUnavailableStatus)).toBe(false)
    expect(screenshotProblem({ type: 'image/png', size: 1000 })).toBeNull()
    expect(screenshotProblem({ type: 'application/pdf', size: 1000 })).toMatch(/PNG, JPEG or WebP/)
    expect(screenshotProblem({ type: 'image/png', size: 20 * 1024 * 1024 })).toMatch(/too large/)
  })
})

describe('feedbackSender', () => {
  const report = buildReport({ message: 'm', severity: 'idea', screenshot: null }, { app: 'ops', build: 'b' }, env)
  const api = (post: FeedbackTransport['post'], putImage: FeedbackTransport['putImage'] = vi.fn(async () => undefined)) => ({ post, putImage })

  it('posts to the notify module in its own shape and reads the id as the reference', async () => {
    const post = vi.fn(async () => ({ id: 'fb_1', status: 'new', screenshot_upload: '/v1/notify/feedback/fb_1/screenshot' }))
    await expect(feedbackSender(api(post))(report)).resolves.toEqual({ delivered: true, reference: 'fb_1' })
    expect(post).toHaveBeenCalledWith('/v1/notify/feedback', {
      text: 'm\n\n(screen 375x812)',
      kind: 'idea',
      severity: 'low',
      page_url: '/orders/01a2',
      app: 'ops',
      app_version: 'b',
      locale: 'bn-BD',
    })
  })

  it('maps the tester’s three choices onto the notify module’s kinds and severities', () => {
    const of = (severity: FeedbackReport['severity']) => toNotifyFeedback({ ...report, severity })
    expect([of('blocker'), of('problem'), of('idea')].map((b) => [b.kind, b.severity])).toEqual([
      ['bug', 'blocker'],
      ['bug', 'normal'],
      ['idea', 'low'],
    ])
    // never the workspace, the query string or anything the module refuses (it decodes strictly)
    expect(Object.keys(of('problem')).sort()).toEqual(['app', 'app_version', 'kind', 'locale', 'page_url', 'severity', 'text'])
  })

  it('uploads the screenshot as raw bytes to the path the answer names; a failed upload keeps the report', async () => {
    const shot = buildReport({ message: 'm', severity: 'problem', screenshot: { name: 'a.png', content_type: 'image/png', data_base64: 'iVBORw==' } }, { app: 'console', build: 'b' }, env)
    const post = vi.fn(async () => ({ id: 'fb_2', screenshot_upload: '/v1/notify/feedback/fb_2/screenshot' }))
    const putImage = vi.fn(async (_path: string, _image: Blob) => undefined)
    await expect(feedbackSender(api(post, putImage))(shot)).resolves.toEqual({ delivered: true, reference: 'fb_2' })
    expect(putImage).toHaveBeenCalledTimes(1)
    const [path, blob] = putImage.mock.calls[0]!
    expect(path).toBe('/v1/notify/feedback/fb_2/screenshot')
    expect(blob.type).toBe('image/png')
    expect([...new Uint8Array(await blob.arrayBuffer())]).toEqual([0x89, 0x50, 0x4e, 0x47])
    const broken = vi.fn(async () => Promise.reject(Object.assign(new Error('x'), { status: 409 })))
    await expect(feedbackSender(api(post, broken))(shot)).resolves.toEqual({ delivered: true, reference: 'fb_2', screenshotFailed: true })
  })

  it('maps a missing endpoint to unavailable and other failures to failed with a sentence', async () => {
    const fail = (status: number) => feedbackSender(api(async () => Promise.reject(Object.assign(new Error('x'), { status }))))(report)
    await expect(fail(404)).resolves.toEqual({ delivered: false, reason: 'unavailable' })
    await expect(fail(0)).resolves.toEqual({ delivered: false, reason: 'failed', detail: 'Could not reach Owletly from this network.' })
    await expect(fail(413)).resolves.toMatchObject({ reason: 'failed', detail: expect.stringMatching(/too large/) })
    await expect(fail(503)).resolves.toMatchObject({ reason: 'failed', detail: 'Owletly is not answering right now.' })
    await expect(fail(400)).resolves.toEqual({ delivered: false, reason: 'failed', detail: undefined })
  })
})

describe('<FeedbackButton>', () => {
  const setup = (outcome: FeedbackOutcome) => {
    const sent: FeedbackReport[] = []
    const send = vi.fn(async (r: FeedbackReport) => {
      sent.push(r)
      return outcome
    })
    render(<FeedbackButton app="console" build="v0.7.0" workspaceId="ws-1" send={send} />)
    return { send, sent }
  }

  it('sends what happened, how bad it is and the page path; thanks the tester', async () => {
    window.history.replaceState(null, '', '/crm/contacts?q=Rahim%20017#x')
    const { sent } = setup({ delivered: true, reference: 'FB-0042' })
    await userEvent.click(screen.getByRole('button', { name: /feedback/i }))
    const send = screen.getByRole('button', { name: 'Send' })
    expect(send).toBeDisabled()
    await userEvent.click(screen.getByRole('radio', { name: /Blocks my work/ }))
    await userEvent.type(screen.getByRole('textbox', { name: /What happened/ }), 'The invoice page is blank')
    await userEvent.click(send)
    await screen.findByText(/reached the Owletly team/)
    expect(screen.getByText('FB-0042')).toBeInTheDocument()
    expect(sent).toHaveLength(1)
    expect(sent[0]).toMatchObject({ message: 'The invoice page is blank', severity: 'blocker', app: 'console', page: '/crm/contacts', build: 'v0.7.0', workspace_id: 'ws-1', screenshot: null })
    expect(JSON.stringify(sent[0])).not.toMatch(/Rahim|017/)
  })

  it('offers email and copy when the server has no feedback inbox yet', async () => {
    setup({ delivered: false, reason: 'unavailable' })
    await userEvent.click(screen.getByRole('button', { name: /feedback/i }))
    await userEvent.type(screen.getByRole('textbox', { name: /What happened/ }), 'Idea: dark mode for invoices')
    await userEvent.click(screen.getByRole('button', { name: 'Send' }))
    await screen.findByRole('heading', { name: 'Send it by email instead' })
    const link = screen.getByRole('link', { name: /Email support@owletly\.com/ })
    expect(link.getAttribute('href')).toMatch(/^mailto:support@owletly\.com\?subject=/)
    expect(decodeURIComponent(link.getAttribute('href')!)).toContain('Idea: dark mode for invoices')
    expect(screen.getByRole('button', { name: 'Copy the report' })).toBeInTheDocument()
  })

  it('keeps the text after a failed send so the tester can go back and retry', async () => {
    setup({ delivered: false, reason: 'failed', detail: 'The Owletly API is not answering.' })
    await userEvent.click(screen.getByRole('button', { name: /feedback/i }))
    await userEvent.type(screen.getByRole('textbox', { name: /What happened/ }), 'Broken')
    await userEvent.click(screen.getByRole('button', { name: 'Send' }))
    await screen.findByRole('heading', { name: 'Could not send your report' })
    await userEvent.click(screen.getByRole('button', { name: 'Back' }))
    await waitFor(() => expect(screen.getByRole('textbox', { name: /What happened/ })).toHaveValue('Broken'))
  })

  it('attaches a pasted or picked screenshot, and refuses a file that is not an image', async () => {
    const { sent } = setup({ delivered: true })
    await userEvent.click(screen.getByRole('button', { name: /feedback/i }))
    await userEvent.type(screen.getByRole('textbox', { name: /What happened/ }), 'See the picture')
    const input = screen.getByLabelText('Screenshot file')
    await userEvent.upload(input, new File(['%PDF'], 'x.pdf', { type: 'application/pdf' }), { applyAccept: false })
    expect(await screen.findByRole('alert')).toHaveTextContent(/PNG, JPEG or WebP/)
    await userEvent.upload(input, new File([new Uint8Array([137, 80, 78, 71])], 'shot.png', { type: 'image/png' }))
    expect(await screen.findByRole('img', { name: 'Screenshot to send' })).toHaveAttribute('src', 'data:image/png;base64,iVBORw==')
    await userEvent.click(screen.getByRole('button', { name: 'Send' }))
    await screen.findByText(/reached the Owletly team/)
    expect(sent[0]!.screenshot).toEqual({ name: 'shot.png', content_type: 'image/png', data_base64: 'iVBORw==' })
  })
})
