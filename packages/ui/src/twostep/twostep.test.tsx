import { describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QrCode } from './QrCode'
import { recoveryCodesText } from './RecoveryCodes'
import { TwoStepCodeForm, TwoStepSetup } from './TwoStep'
import { groupSecret, isTotpCode, normalizeTotp } from './codes'

describe('two-step codes', () => {
  it('accepts six digits with spaces or a dash, and groups a setup key for typing', () => {
    expect(isTotpCode('123 456')).toBe(true)
    expect(isTotpCode('123-456')).toBe(true)
    expect(isTotpCode('12345')).toBe(false)
    expect(isTotpCode('12345a')).toBe(false)
    expect(normalizeTotp(' 123 456 ')).toBe('123456')
    expect(groupSecret('JBSWY3DPEHPK3PXP')).toBe('JBSW Y3DP EHPK 3PXP')
    expect(recoveryCodesText(['aaaa-bbbb'], 'ops@owletly.com')).toMatch(/^Owletly two-step login recovery codes for ops@owletly\.com\n.*\n\naaaa-bbbb\n$/)
  })

  it('draws the QR code as inline SVG (no image URL, so every app policy allows it)', () => {
    const { container } = render(<QrCode value="otpauth://totp/Owletly:a%40b.c?secret=JBSWY3DPEHPK3PXP&issuer=Owletly" label="QR" />)
    const svg = screen.getByRole('img', { name: 'QR' })
    expect(svg.tagName.toLowerCase()).toBe('svg')
    expect(container.querySelector('path')!.getAttribute('d')!.length).toBeGreaterThan(500)
    expect(container.querySelector('img')).toBeNull()
  })
})

describe('<TwoStepCodeForm>', () => {
  it('sends a code from the app, or a recovery code instead', async () => {
    const onSubmit = vi.fn()
    render(<TwoStepCodeForm onSubmit={onSubmit} />)
    const verify = screen.getByRole('button', { name: 'Verify' })
    await userEvent.type(screen.getByRole('textbox', { name: /Code from your authenticator app/ }), '12 34')
    expect(verify).toBeDisabled()
    await userEvent.type(screen.getByRole('textbox', { name: /Code from your authenticator app/ }), '56')
    await userEvent.click(verify)
    expect(onSubmit).toHaveBeenLastCalledWith({ code: '123456' })
    await userEvent.click(screen.getByRole('button', { name: /Use a recovery code/ }))
    await userEvent.type(screen.getByRole('textbox', { name: /Recovery code/ }), ' k7qd-2m9x ')
    await userEvent.click(screen.getByRole('button', { name: 'Verify' }))
    expect(onSubmit).toHaveBeenLastCalledWith({ recovery_code: 'k7qd-2m9x' })
  })

  it('shows the last problem', () => {
    render(<TwoStepCodeForm onSubmit={() => undefined} error="That code did not work." />)
    expect(screen.getByRole('alert')).toHaveTextContent('That code did not work.')
  })
})

describe('<TwoStepSetup>', () => {
  const secret = { secret: 'JBSWY3DPEHPK3PXP', otpauth_url: 'otpauth://totp/Owletly:ops%40owletly.com?secret=JBSWY3DPEHPK3PXP&issuer=Owletly', issuer: 'Owletly', account: 'ops@owletly.com' }

  it('password → QR and key → first code → recovery codes, and continues only once they are stored', async () => {
    const start = vi.fn(async () => secret)
    const confirm = vi.fn(async () => ({ recovery_codes: ['aaaa-1111', 'bbbb-2222'] }))
    const onDone = vi.fn()
    render(<TwoStepSetup start={start} confirm={confirm} onDone={onDone} describeError={() => 'bad'} />)
    await userEvent.type(screen.getByLabelText(/Your password/), 'pw-123456')
    await userEvent.click(screen.getByRole('button', { name: 'Continue' }))
    expect(start).toHaveBeenCalledWith('pw-123456')
    expect(await screen.findByRole('img', { name: /QR code for Owletly/ })).toBeInTheDocument()
    expect(screen.getByText('JBSW Y3DP EHPK 3PXP')).toBeInTheDocument()
    await userEvent.type(screen.getByRole('textbox', { name: /6-digit code/ }), '654321')
    await userEvent.click(screen.getByRole('button', { name: 'Turn on two-step login' }))
    expect(confirm).toHaveBeenCalledWith('654321')
    expect(await screen.findByText('aaaa-1111')).toBeInTheDocument()
    const cont = screen.getByRole('button', { name: 'Continue' })
    expect(cont).toBeDisabled()
    await userEvent.click(screen.getByRole('checkbox', { name: /I stored these codes/ }))
    await userEvent.click(cont)
    expect(onDone).toHaveBeenCalledOnce()
  })

  it('starts once with a password the sign-in already checked, and shows a wrong code', async () => {
    const start = vi.fn(async () => secret)
    const confirm = vi.fn(async () => {
      throw new Error('invalid_code')
    })
    render(<TwoStepSetup password="pw" start={start} confirm={confirm} onDone={() => undefined} describeError={(e) => `Problem: ${(e as Error).message}`} />)
    await screen.findByRole('img', { name: /QR code/ })
    await waitFor(() => expect(start).toHaveBeenCalledTimes(1))
    await userEvent.type(screen.getByRole('textbox', { name: /6-digit code/ }), '000000')
    await userEvent.click(screen.getByRole('button', { name: 'Turn on two-step login' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Problem: invalid_code')
  })
})
